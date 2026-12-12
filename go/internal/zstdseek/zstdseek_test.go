package zstdseek

import (
	"bytes"
	"errors"
	"io"
	"math/rand"
	"sync"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func sample(n int) []byte {
	rng := rand.New(rand.NewSource(7))
	words := []string{"lantern ", "copper ", "meadow ", "quiet ", "ridge ", "\x1b[1;33m", "\n"}
	var b bytes.Buffer
	for b.Len() < n {
		b.WriteString(words[rng.Intn(len(words))])
	}
	return b.Bytes()[:n]
}

func compress(t *testing.T, data []byte, frameSize int) []byte {
	t.Helper()
	var out bytes.Buffer
	w, err := NewWriter(&out, frameSize, zstd.SpeedDefault)
	if err != nil {
		t.Fatal(err)
	}
	// Uneven writes cross frame boundaries.
	for rest := data; len(rest) > 0; {
		n := min(len(rest), 1000+len(rest)%777)
		if _, err := w.Write(rest[:n]); err != nil {
			t.Fatal(err)
		}
		rest = rest[n:]
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestRandomAccessMatchesTheInput(t *testing.T) {
	data := sample(300_000)
	z := compress(t, data, 4096)
	r, err := NewReader(bytes.NewReader(z), int64(len(z)), 4)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.Size() != int64(len(data)) || r.Frames() != (len(data)+4095)/4096 {
		t.Fatalf("size=%d frames=%d", r.Size(), r.Frames())
	}
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 500; i++ {
		off := rng.Int63n(int64(len(data)))
		n := rng.Intn(20000) + 1
		buf := make([]byte, n)
		got, err := r.ReadAt(buf, off)
		want := data[off:min(int64(len(data)), off+int64(n))]
		if got != len(want) || !bytes.Equal(buf[:got], want) {
			t.Fatalf("ReadAt(%d, %d) = %d bytes, mismatch", n, off, got)
		}
		if got < n && !errors.Is(err, io.EOF) {
			t.Fatalf("short read without EOF: %v", err)
		}
		if got == n && err != nil {
			t.Fatalf("full read with error: %v", err)
		}
	}
}

func TestAStandardDecoderReadsTheWholeFile(t *testing.T) {
	data := sample(50_000)
	z := compress(t, data, 8192)
	dec, err := zstd.NewReader(bytes.NewReader(z))
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	got, err := io.ReadAll(dec)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatal("standard decoder output differs from the input")
	}
}

func TestTheFrameCacheBoundsDecompressions(t *testing.T) {
	data := sample(64 * 1024)
	z := compress(t, data, 4096) // 16 frames
	r, err := NewReader(bytes.NewReader(z), int64(len(z)), 2)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 100)
	// Many reads within two frames decompress each once.
	for i := 0; i < 50; i++ {
		r.ReadAt(buf, 10)
		r.ReadAt(buf, 5000)
	}
	if r.decodes != 2 {
		t.Fatalf("decodes = %d, want 2", r.decodes)
	}
	// A third frame evicts the least recently used one (frame 0).
	r.ReadAt(buf, 9000)
	r.ReadAt(buf, 5000)
	if r.decodes != 3 {
		t.Fatalf("decodes = %d, want 3 (frame 1 still cached)", r.decodes)
	}
	r.ReadAt(buf, 10)
	if r.decodes != 4 {
		t.Fatalf("decodes = %d, want 4 (frame 0 was evicted)", r.decodes)
	}
	if len(r.cache) != 2 {
		t.Fatalf("cache holds %d frames, limit 2", len(r.cache))
	}
}

func TestConcurrentReadsAgree(t *testing.T) {
	data := sample(200_000)
	z := compress(t, data, 4096)
	r, err := NewReader(bytes.NewReader(z), int64(len(z)), 3)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(seed))
			buf := make([]byte, 5000)
			for i := 0; i < 200; i++ {
				off := rng.Int63n(int64(len(data) - len(buf)))
				if _, err := r.ReadAt(buf, off); err != nil || !bytes.Equal(buf, data[off:off+int64(len(buf))]) {
					t.Errorf("concurrent read at %d: %v", off, err)
					return
				}
			}
		}(int64(g))
	}
	wg.Wait()
}

func TestCorruptInputIsRejected(t *testing.T) {
	data := sample(40_000)
	z := compress(t, data, 4096)

	plain := zstdEncode(t, data)
	if _, err := NewReader(bytes.NewReader(plain), int64(len(plain)), 1); !errors.Is(err, ErrFormat) {
		t.Fatalf("plain zstd without seek table: %v", err)
	}
	if _, err := NewReader(bytes.NewReader(z[:len(z)-3]), int64(len(z)-3), 1); err == nil {
		t.Fatal("truncated file accepted")
	}
	if _, err := NewReader(bytes.NewReader(nil), 0, 1); !errors.Is(err, ErrFormat) {
		t.Fatalf("empty file: %v", err)
	}

	flipped := append([]byte(nil), z...)
	flipped[len(flipped)/3] ^= 0xff
	r, err := NewReader(bytes.NewReader(flipped), int64(len(flipped)), 1)
	if err != nil {
		t.Fatalf("table still intact, open should work: %v", err)
	}
	buf := make([]byte, len(data))
	if _, err := r.ReadAt(buf, 0); err == nil {
		t.Fatal("a corrupt frame decoded without error")
	}
}

func zstdEncode(t *testing.T, data []byte) []byte {
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	return enc.EncodeAll(data, nil)
}
