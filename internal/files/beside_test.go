package files

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"math/rand/v2"
	"testing"
	"testing/iotest"
	"time"
)

// TestWatchBeside: a large body read in reads of every size (one byte,
// odd sizes, larger than a chunk) reaches the watchers whole and in order,
// and the reader's own bytes are untouched; an error from the body comes
// through after the bytes before it, and those are watched too; wait may
// be called twice; a small body is watched inline (no goroutine).
func TestWatchBeside(t *testing.T) {
	data := make([]byte, besideFrom+besideChunk*3+17)
	r := rand.New(rand.NewPCG(1, 2))
	for i := range data {
		data[i] = byte(r.IntN(256))
	}
	want := sha256.Sum256(data)
	for _, size := range []int64{-1, int64(len(data))} {
		for _, step := range []int{1, 7, 4096, besideChunk, besideChunk*2 + 5, 1 << 20} {
			h, seen := sha256.New(), &bytes.Buffer{}
			body := watch(bytes.NewReader(data), io.MultiWriter(h, seen), size)
			if _, ok := body.(*beside); !ok {
				t.Fatalf("size %d: not watched beside", size)
			}
			var got bytes.Buffer
			buf := make([]byte, step)
			if _, err := io.CopyBuffer(&got, struct{ io.Reader }{body}, buf); err != nil {
				t.Fatal(err)
			}
			body.wait()
			body.wait()
			if !bytes.Equal(got.Bytes(), data) {
				t.Fatalf("step %d: the bytes read changed", step)
			}
			if [32]byte(h.Sum(nil)) != want || !bytes.Equal(seen.Bytes(), data) {
				t.Fatalf("step %d: the watchers saw other bytes", step)
			}
		}
	}

	// A body that fails half way: the bytes before the failure are
	// watched, the failure is the reader's.
	boom := errors.New("cut")
	seen := &bytes.Buffer{}
	body := watch(io.MultiReader(bytes.NewReader(data[:100000]), iotest.ErrReader(boom)), seen, -1)
	if _, err := io.Copy(io.Discard, body); !errors.Is(err, boom) {
		t.Fatalf("the body's error: %v", err)
	}
	body.wait()
	if !bytes.Equal(seen.Bytes(), data[:100000]) {
		t.Fatal("the bytes before the failure were not watched")
	}

	// Small: the plain tee.
	small := &bytes.Buffer{}
	b := watch(bytes.NewReader(data[:10]), small, 10)
	if _, ok := b.(*inline); !ok {
		t.Fatal("a small body was watched beside")
	}
	_, _ = io.Copy(io.Discard, b)
	b.wait()
	if small.Len() != 10 {
		t.Fatal("the small body was not watched")
	}
}

// TestWatchBesideIsBounded: watchers that are slow hold the reader back
// once besideSlots chunks wait, so a fast body never piles up in memory.
func TestWatchBesideIsBounded(t *testing.T) {
	gate := make(chan struct{})
	w := writerFunc(func(p []byte) (int, error) { <-gate; return len(p), nil })
	body := watch(bytes.NewReader(make([]byte, besideChunk*(besideSlots+8))), w, -1)
	read := make(chan int64, 1)
	go func() {
		n, _ := io.CopyBuffer(io.Discard, struct{ io.Reader }{body}, make([]byte, besideChunk))
		read <- n
	}()
	// The watcher takes one chunk and blocks; the queue fills to its
	// slots and the reader waits there. Let it all go and every byte is
	// read.
	b := body.(*beside)
	deadline := time.Now().Add(5 * time.Second)
	for len(b.slots) < besideSlots {
		if time.Now().After(deadline) {
			t.Fatal("the queue never filled")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case <-read:
		t.Fatal("the reader ran ahead of its watchers")
	case <-time.After(50 * time.Millisecond):
	}
	if len(b.slots) > besideSlots {
		t.Fatal("more chunks out than slots")
	}
	close(gate)
	if n := <-read; n != besideChunk*(besideSlots+8) {
		t.Fatalf("read %d", n)
	}
	body.wait()
}

// TestWatchBesideReadLate: a store that answered early may leave its
// transport waiting in Read; the bytes that come after wait are refused,
// and nothing panics.
func TestWatchBesideReadLate(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	seen := &bytes.Buffer{}
	body := watch(pr, seen, -1)
	late := make(chan error, 1)
	go func() {
		_, err := body.Read(make([]byte, 10))
		late <- err
	}()
	body.wait()
	if _, err := pw.Write([]byte("late")); err != nil {
		t.Fatal(err)
	}
	if err := <-late; err == nil || seen.Len() != 0 {
		t.Fatalf("a read after the end: %v, watched %q", err, seen)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
