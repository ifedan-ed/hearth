package linkupload

import (
	"bytes"
	"errors"
	"io"
	"math/rand/v2"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

// TestReadAhead: the bytes come out whole and in order whatever the
// reads' sizes; the body's error comes after its last bytes; a body that
// stalls is never read past aheadSlots buffers; stop with a read waiting
// on the body lets the goroutine end once the body is closed.
func TestReadAhead(t *testing.T) {
	data := make([]byte, aheadChunk*3+12345)
	r := rand.New(rand.NewPCG(3, 4))
	for i := range data {
		data[i] = byte(r.IntN(256))
	}
	for _, step := range []int{1, 1000, 32 << 10, aheadChunk + 1} {
		a := readAhead(iotest.HalfReader(bytes.NewReader(data)))
		var got bytes.Buffer
		if _, err := io.CopyBuffer(&got, struct{ io.Reader }{a}, make([]byte, step)); err != nil {
			t.Fatal(err)
		}
		a.stop()
		if !bytes.Equal(got.Bytes(), data) {
			t.Fatalf("step %d: other bytes", step)
		}
	}

	boom := errors.New("cut")
	a := readAhead(io.MultiReader(bytes.NewReader(data[:5000]), iotest.ErrReader(boom)))
	got, err := io.ReadAll(a)
	if !errors.Is(err, boom) || !bytes.Equal(got, data[:5000]) {
		t.Fatalf("a failing body: %d bytes, %v", len(got), err)
	}

	// Nobody reads: the goroutine fills its buffers and waits.
	var pulled countReader
	pulled.r = bytes.NewReader(make([]byte, aheadChunk*(aheadSlots+4)))
	a = readAhead(&pulled)
	time.Sleep(100 * time.Millisecond)
	if n := pulled.n.Load(); n > aheadChunk*aheadSlots {
		t.Fatalf("read %d bytes ahead, more than its buffers", n)
	}
	a.stop()

	// A body that waits: stop, then the body's close ends the read.
	pr, pw := io.Pipe()
	a = readAhead(pr)
	a.stop()
	_ = pw.CloseWithError(io.ErrClosedPipe)
	select {
	case _, ok := <-a.full:
		if ok {
			t.Fatal("bytes after stop")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the read-ahead never ended")
	}
}

// countReader counts what is read from it.
type countReader struct {
	r io.Reader
	n atomic.Int64
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}
