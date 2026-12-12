// Package logarchive serves compressed log archives to SQLite. An archive is
// an ordinary SQLite database compressed in the zstd seekable format
// (internal/zstdseek) and named logs-YYYY-MM-DD_YYYY-MM-DD.sqlite.zst after the
// inclusive UTC days it holds. FS exposes a directory of such files to
// modernc's read-only VFS (modernc.org/sqlite/vfs), decompressing frames on
// demand, so SQLite queries an archive without unpacking it.
package logarchive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/klauspost/compress/zstd"
	"modernc.org/sqlite/vfs"

	"rubymud/go/internal/zstdseek"
)

const (
	// Suffix ends every archive file name.
	Suffix = ".sqlite.zst"
	// FrameSize is the decompressed size of one zstd frame: a random 4 KiB
	// page read decompresses at most this much.
	// 256 KiB frames compress a real log month 6.5x at level 11 (128 KiB:
	// 6.3x, 64 KiB: 6.0x).
	FrameSize = 256 << 10
	// cacheFrames bounds the decompressed frames one open file keeps (3 MiB).
	cacheFrames = 12
	dateLayout  = "2006-01-02"
)

var namePattern = regexp.MustCompile(`^logs-(\d{4}-\d{2}-\d{2})_(\d{4}-\d{2}-\d{2})\.sqlite\.zst$`)

// Name is the file name of an archive holding the UTC days from through last,
// both inclusive.
func Name(first, last time.Time) string {
	return "logs-" + first.UTC().Format(dateLayout) + "_" + last.UTC().Format(dateLayout) + Suffix
}

// ParseName returns the window an archive name claims: from is the first
// day's UTC midnight, to the UTC midnight after the last day (exclusive).
func ParseName(name string) (from, to time.Time, ok bool) {
	m := namePattern.FindStringSubmatch(name)
	if m == nil {
		return time.Time{}, time.Time{}, false
	}
	first, err1 := time.Parse(dateLayout, m[1])
	last, err2 := time.Parse(dateLayout, m[2])
	if err1 != nil || err2 != nil || last.Before(first) {
		return time.Time{}, time.Time{}, false
	}
	return first, last.AddDate(0, 0, 1), true
}

// File is one archive found in a directory.
type File struct {
	Name     string
	From, To time.Time // from the name: [From, To)
	Size     int64
	ModTime  time.Time
}

// List returns the archives in dir ordered by window start. A missing
// directory is no archives; names that do not parse are ignored.
func List(dir string) ([]File, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var files []File
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		from, to, ok := ParseName(e.Name())
		if !ok {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue // removed while listing
		}
		files = append(files, File{Name: e.Name(), From: from, To: to, Size: info.Size(), ModTime: info.ModTime()})
	}
	sort.Slice(files, func(i, j int) bool {
		if !files[i].From.Equal(files[j].From) {
			return files[i].From.Before(files[j].From)
		}
		return files[i].Name < files[j].Name
	})
	return files, nil
}

// Compress writes src (a plain SQLite file) to dst in the seekable format at
// zstd level (1-22, as the zstd CLI counts).
// It stops with ctx's error when ctx ends.
func Compress(ctx context.Context, dst io.Writer, src io.Reader, level int) error {
	return CompressFrames(ctx, dst, src, level, FrameSize)
}

// CompressFrames is Compress with an explicit frame size.
func CompressFrames(ctx context.Context, dst io.Writer, src io.Reader, level, frameSize int) error {
	w, err := zstdseek.NewWriter(dst, frameSize, zstd.EncoderLevelFromZstd(level))
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, ctxReader{ctx, src}); err != nil {
		return err
	}
	return w.Close()
}

// ctxReader fails its next read once ctx has ended.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// FS is a read-only fs.FS over the archives of one directory: Open returns
// the decompressed SQLite image of an archive. Only archive names are served,
// so SQLite's probes for -journal and -wal files find nothing.
type FS struct {
	dir string
}

// NewFS serves the archives in dir.
func NewFS(dir string) *FS { return &FS{dir: dir} }

func (f *FS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) || filepath.Base(name) != name {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if _, _, ok := ParseName(name); !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	file, err := openShared(filepath.Join(f.dir, name))
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	reader, err := zstdseek.NewReader(file, info.Size(), cacheFrames)
	if err != nil {
		file.Close()
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	return &archiveFile{file: file, reader: reader, info: fileInfo{name: name, size: reader.Size(), mod: info.ModTime()}}, nil
}

// archiveFile is what the VFS reads: it calls Seek then Read for every page.
type archiveFile struct {
	file   *os.File
	reader *zstdseek.Reader
	info   fileInfo
	pos    int64
}

func (f *archiveFile) Stat() (fs.FileInfo, error) { return f.info, nil }

func (f *archiveFile) Read(p []byte) (int, error) {
	n, err := f.reader.ReadAt(p, f.pos)
	f.pos += int64(n)
	if err == io.EOF && n > 0 {
		err = nil
	}
	return n, err
}

func (f *archiveFile) ReadAt(p []byte, off int64) (int, error) { return f.reader.ReadAt(p, off) }

func (f *archiveFile) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += f.pos
	case io.SeekEnd:
		offset += f.info.size
	default:
		return 0, fmt.Errorf("logarchive: bad whence %d", whence)
	}
	if offset < 0 {
		return 0, fmt.Errorf("logarchive: negative position")
	}
	f.pos = offset
	return offset, nil
}

func (f *archiveFile) Close() error {
	f.reader.Close()
	return f.file.Close()
}

type fileInfo struct {
	name string
	size int64
	mod  time.Time
}

func (i fileInfo) Name() string       { return i.name }
func (i fileInfo) Size() int64        { return i.size }
func (i fileInfo) Mode() fs.FileMode  { return 0o444 }
func (i fileInfo) ModTime() time.Time { return i.mod }
func (i fileInfo) IsDir() bool        { return false }
func (i fileInfo) Sys() any           { return nil }

// VFS is a registered SQLite VFS serving one archive directory.
type VFS struct {
	Name string
	fs   *vfs.FS
}

// RegisterVFS registers a read-only SQLite VFS over dir's archives. Open an
// archive with DSN(name); Close unregisters it (after every connection using
// it is closed).
func RegisterVFS(dir string) (*VFS, error) {
	name, handle, err := vfs.New(NewFS(dir))
	if err != nil {
		return nil, err
	}
	return &VFS{Name: name, fs: handle}, nil
}

// DSN opens archive file name read-only through this VFS. immutable=1 tells
// SQLite the file cannot change, so it takes no locks and looks for no
// journal. The VFS cannot create temporary files (modernc's xOpen fails a
// nameless open with SQLITE_IOERR), so sorts and temporary b-trees must stay
// in memory: temp_store=MEMORY. Callers keep their sorts small.
func (v *VFS) DSN(name string) string {
	return "file:" + name + "?vfs=" + v.Name + "&mode=ro&immutable=1&_pragma=temp_store(2)"
}

func (v *VFS) Close() error { return v.fs.Close() }
