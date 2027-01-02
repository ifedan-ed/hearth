package files

import (
	"errors"
	"io"
	"sync"
)

// Watching a large body beside its write. A write's bytes go to the store
// and, in the same order, to its watchers: the content hash (SHA-256, kept
// for sync) and the virus scan's watch (scanwrite.go). Done in turn on one
// goroutine, the hash alone costs about as long as writing the bytes to
// disk (1 GB: about 0.8 s of hashing beside 1.8 s of writing and flushing,
// measured on the server in docs/performance.md, "Uploads from a link"),
// so a large body is read, then hashed, then written, one chunk after the
// other. beside hands each chunk to the watchers on a goroutine of their
// own, so the hashing of one chunk overlaps the write of the next.
//
// The watchers still see every byte once, in order, from one goroutine
// (they are not safe for concurrent use and need not be). Memory is
// bounded: at most besideSlots chunks wait at a time, each in a buffer
// from a shared pool, and Read waits for a free one when the watchers are
// behind. A small body is not worth a goroutine: watch picks the plain
// tee below besideFrom.

const (
	// besideFrom is the smallest announced size watched beside (a body of
	// unknown size is too: a link's, a stream's).
	besideFrom = 4 << 20
	// besideSlots chunks may wait for the watchers; besideChunk is a
	// buffer's size (io.Copy reads 32 KB at a time: a larger read is cut).
	besideSlots = 16
	besideChunk = 64 << 10
)

// besidePool keeps the chunks' buffers between writes.
var besidePool = sync.Pool{New: func() any { b := make([]byte, besideChunk); return &b }}

// watched is a body whose bytes also reach its watchers. wait must be
// called once the body has been read (or abandoned) and before the
// watchers' results are used: it returns when they have seen every byte
// read.
type watched interface {
	io.Reader
	wait()
}

// watch is r with its bytes passed to w: beside the reading for a large
// or unknown size, in the reading for a small one.
func watch(r io.Reader, w io.Writer, size int64) watched {
	if size >= 0 && size < besideFrom {
		return &inline{Reader: io.TeeReader(r, w)}
	}
	b := &beside{r: r, w: w, work: make(chan *[]byte, besideSlots), slots: make(chan struct{}, besideSlots), done: make(chan struct{})}
	go b.run()
	return b
}

// inline is the plain tee: nothing to wait for.
type inline struct{ io.Reader }

func (inline) wait() {}

// beside passes the bytes to w on its own goroutine (run).
type beside struct {
	r io.Reader
	w io.Writer
	// work carries the chunks read, in order; slots bounds how many are
	// out at once; done closes when run has seen work end.
	work  chan *[]byte
	slots chan struct{}
	done  chan struct{}
	// mu keeps Read and the end of work apart; ended: wait was called.
	mu    sync.Mutex
	ended bool
}

// errEnded answers a Read after wait.
var errEnded = errors.New("files: the body is not read any more")

// Read reads from the body and queues a copy of what came for the
// watchers before handing it on. A store that failed early may leave a
// reader of its own behind (an HTTP transport sending the body): what that
// one still reads after wait goes nowhere.
func (b *beside) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ended {
		return 0, errEnded
	}
	for off := 0; off < n; {
		b.slots <- struct{}{}
		buf := besidePool.Get().(*[]byte)
		k := copy(*buf, p[off:n])
		*buf = (*buf)[:k]
		b.work <- buf
		off += k
	}
	return n, err
}

// run feeds the watchers until work ends, giving each buffer back.
func (b *beside) run() {
	defer close(b.done)
	for buf := range b.work {
		_, _ = b.w.Write(*buf)
		*buf = (*buf)[:cap(*buf)]
		besidePool.Put(buf)
		<-b.slots
	}
}

// wait ends the queue and waits until the watchers have every chunk.
// Safe to call more than once.
func (b *beside) wait() {
	b.mu.Lock()
	if !b.ended {
		b.ended = true
		close(b.work)
	}
	b.mu.Unlock()
	<-b.done
}
