// Package zstdseek reads and writes the Zstandard seekable format
// (facebook/zstd contrib/seekable_format): the data is cut into independent
// zstd frames and a skippable frame at the end lists each frame's compressed
// and decompressed size. Any zstd decoder reads the file as an ordinary .zst
// (`zstd -d` skips the seek table), while Reader serves random reads by
// decompressing only the frames they touch.
//
// Seek table layout, all integers little-endian:
//
//	skippable frame header: magic 0x184D2A5E, u32 size of what follows
//	per frame:              u32 compressed size, u32 decompressed size
//	footer:                 u32 frame count, u8 descriptor (bit 7: checksums
//	                        present; this writer never sets it), u32 magic 0x8F92EAB1
//
// Integrity comes from each zstd frame's own content checksum, which the
// encoder always writes and the decoder verifies.
package zstdseek

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/klauspost/compress/zstd"
)

const (
	skippableMagic = 0x184D2A5E
	seekableMagic  = 0x8F92EAB1
	footerSize     = 9
	entrySize      = 8
	// maxFrameSize bounds one decompressed frame; the format allows up to
	// 1 GiB, a reader trusting a corrupt table must not allocate that.
	maxFrameSize = 16 << 20
)

// ErrFormat reports a file that is not a valid seekable zstd stream.
var ErrFormat = errors.New("zstdseek: not a seekable zstd stream")

// Writer compresses everything written to it into frames of FrameSize
// decompressed bytes. Close writes the last frame and the seek table; it does
// not close the underlying writer.
type Writer struct {
	w         io.Writer
	enc       *zstd.Encoder
	frameSize int
	buf       []byte
	sizes     [][2]uint32
	out       []byte
	closed    bool
}

// NewWriter returns a Writer producing frames of frameSize bytes.
func NewWriter(w io.Writer, frameSize int, level zstd.EncoderLevel) (*Writer, error) {
	if frameSize <= 0 || frameSize > maxFrameSize {
		return nil, fmt.Errorf("zstdseek: frame size %d out of range", frameSize)
	}
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(level), zstd.WithEncoderCRC(true), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	return &Writer{w: w, enc: enc, frameSize: frameSize, buf: make([]byte, 0, frameSize)}, nil
}

func (w *Writer) Write(p []byte) (int, error) {
	if w.closed {
		return 0, errors.New("zstdseek: write after close")
	}
	written := 0
	for len(p) > 0 {
		n := min(w.frameSize-len(w.buf), len(p))
		w.buf = append(w.buf, p[:n]...)
		p = p[n:]
		written += n
		if len(w.buf) == w.frameSize {
			if err := w.flushFrame(); err != nil {
				return written, err
			}
		}
	}
	return written, nil
}

func (w *Writer) flushFrame() error {
	if len(w.buf) == 0 {
		return nil
	}
	w.out = w.enc.EncodeAll(w.buf, w.out[:0])
	if _, err := w.w.Write(w.out); err != nil {
		return err
	}
	w.sizes = append(w.sizes, [2]uint32{uint32(len(w.out)), uint32(len(w.buf))})
	w.buf = w.buf[:0]
	return nil
}

// Close flushes the last frame and appends the seek table.
func (w *Writer) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	defer w.enc.Close()
	if err := w.flushFrame(); err != nil {
		return err
	}
	table := make([]byte, 8, 8+len(w.sizes)*entrySize+footerSize)
	binary.LittleEndian.PutUint32(table[0:], skippableMagic)
	binary.LittleEndian.PutUint32(table[4:], uint32(len(w.sizes)*entrySize+footerSize))
	for _, s := range w.sizes {
		table = binary.LittleEndian.AppendUint32(table, s[0])
		table = binary.LittleEndian.AppendUint32(table, s[1])
	}
	table = binary.LittleEndian.AppendUint32(table, uint32(len(w.sizes)))
	table = append(table, 0)
	table = binary.LittleEndian.AppendUint32(table, seekableMagic)
	_, err := w.w.Write(table)
	return err
}

type frame struct {
	cOff, dOff   int64
	cSize, dSize int64
}

// Reader serves random reads of the decompressed stream. It keeps up to
// cacheFrames decompressed frames (least recently used are dropped first).
// It is safe for concurrent use.
type Reader struct {
	r      io.ReaderAt
	frames []frame
	size   int64

	mu    sync.Mutex
	dec   *zstd.Decoder
	cache []cachedFrame // most recently used last
	limit int
	cbuf  []byte
	// decodes counts frame decompressions (cache misses).
	decodes int
}

type cachedFrame struct {
	index int
	data  []byte
}

// NewReader parses the seek table at the end of r (compressedSize bytes long).
func NewReader(r io.ReaderAt, compressedSize int64, cacheFrames int) (*Reader, error) {
	if compressedSize < footerSize+8 {
		return nil, ErrFormat
	}
	footer := make([]byte, footerSize)
	if _, err := r.ReadAt(footer, compressedSize-footerSize); err != nil {
		return nil, fmt.Errorf("zstdseek: read footer: %w", err)
	}
	if binary.LittleEndian.Uint32(footer[5:]) != seekableMagic {
		return nil, ErrFormat
	}
	if footer[4]&0x7c != 0 {
		return nil, fmt.Errorf("%w: reserved descriptor bits set", ErrFormat)
	}
	count := int64(binary.LittleEndian.Uint32(footer[0:]))
	size := int64(entrySize)
	if footer[4]&0x80 != 0 {
		size += 4 // per-frame checksums: present, not needed (frames carry their own)
	}
	tableLen := count*size + footerSize
	if tableLen+8 > compressedSize {
		return nil, fmt.Errorf("%w: seek table larger than the file", ErrFormat)
	}
	tableStart := compressedSize - tableLen - 8
	table := make([]byte, tableLen+8)
	if _, err := r.ReadAt(table, tableStart); err != nil {
		return nil, fmt.Errorf("zstdseek: read seek table: %w", err)
	}
	if binary.LittleEndian.Uint32(table[0:]) != skippableMagic || int64(binary.LittleEndian.Uint32(table[4:])) != tableLen {
		return nil, fmt.Errorf("%w: bad seek table header", ErrFormat)
	}
	frames := make([]frame, count)
	var cOff, dOff int64
	for i := range frames {
		e := table[8+int64(i)*size:]
		c := int64(binary.LittleEndian.Uint32(e[0:]))
		d := int64(binary.LittleEndian.Uint32(e[4:]))
		if c == 0 || d > maxFrameSize {
			return nil, fmt.Errorf("%w: frame %d has sizes %d/%d", ErrFormat, i, c, d)
		}
		frames[i] = frame{cOff: cOff, dOff: dOff, cSize: c, dSize: d}
		cOff += c
		dOff += d
	}
	if cOff != tableStart {
		return nil, fmt.Errorf("%w: frames cover %d bytes, data is %d", ErrFormat, cOff, tableStart)
	}
	dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(maxFrameSize*2))
	if err != nil {
		return nil, err
	}
	if cacheFrames < 1 {
		cacheFrames = 1
	}
	return &Reader{r: r, frames: frames, size: dOff, dec: dec, limit: cacheFrames}, nil
}

// Size is the decompressed length.
func (r *Reader) Size() int64 { return r.size }

// Frames is the number of frames in the stream.
func (r *Reader) Frames() int { return len(r.frames) }

// Close releases the decoder.
func (r *Reader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.dec != nil {
		r.dec.Close()
		r.dec = nil
	}
	r.cache = nil
	return nil
}

// ReadAt implements io.ReaderAt over the decompressed stream.
func (r *Reader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("zstdseek: negative offset")
	}
	n := 0
	for n < len(p) {
		pos := off + int64(n)
		if pos >= r.size {
			return n, io.EOF
		}
		i := r.frameAt(pos)
		copied, err := r.copyFrame(i, p[n:], pos-r.frames[i].dOff)
		if err != nil {
			return n, err
		}
		n += copied
	}
	return n, nil
}

// copyFrame copies frame i from offset within into p. The copy happens under
// the lock because an evicted frame's buffer is reused.
func (r *Reader) copyFrame(i int, p []byte, within int64) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	data, err := r.frame(i)
	if err != nil {
		return 0, err
	}
	return copy(p, data[within:]), nil
}

func (r *Reader) frameAt(pos int64) int {
	lo, hi := 0, len(r.frames)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if r.frames[mid].dOff <= pos {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

// frame returns decompressed frame i; r.mu must be held.
func (r *Reader) frame(i int) ([]byte, error) {
	if r.dec == nil {
		return nil, errors.New("zstdseek: reader closed")
	}
	for k := len(r.cache) - 1; k >= 0; k-- {
		if r.cache[k].index == i {
			hit := r.cache[k]
			copy(r.cache[k:], r.cache[k+1:])
			r.cache[len(r.cache)-1] = hit
			return hit.data, nil
		}
	}
	f := r.frames[i]
	if int64(cap(r.cbuf)) < f.cSize {
		r.cbuf = make([]byte, f.cSize)
	}
	compressed := r.cbuf[:f.cSize]
	if _, err := r.r.ReadAt(compressed, f.cOff); err != nil && !(errors.Is(err, io.EOF)) {
		return nil, fmt.Errorf("zstdseek: read frame %d: %w", i, err)
	}
	var dst []byte
	if len(r.cache) >= r.limit {
		dst = r.cache[0].data[:0] // reuse the evicted frame's buffer
		r.cache = r.cache[1:]
	}
	r.decodes++
	data, err := r.dec.DecodeAll(compressed, dst)
	if err != nil {
		return nil, fmt.Errorf("zstdseek: frame %d: %w", i, err)
	}
	if int64(len(data)) != f.dSize {
		return nil, fmt.Errorf("%w: frame %d decompressed to %d bytes, table says %d", ErrFormat, i, len(data), f.dSize)
	}
	r.cache = append(r.cache, cachedFrame{index: i, data: data})
	return data, nil
}
