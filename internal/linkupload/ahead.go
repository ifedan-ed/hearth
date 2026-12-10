package linkupload

import (
	"errors"
	"io"
	"sync"
)

// Reading the link ahead of the write. Without it a download takes turns:
// a read from the network, then the write of those bytes to the store
// (and their hash), then the next read, so the time is the sum of both. A
// goroutine reads the body into a few large buffers while the file is
// being written from the ones already full, so the network and the disk
// work at once (docs/performance.md, "Uploads from a link"). Memory is
// aheadSlots buffers of aheadChunk per download, whatever its size.

const (
	aheadSlots = 4
	aheadChunk = 1 << 20
)

// ahead is a body read ahead by its own goroutine (fill). stop must be
// called when the writer is done with it; it lets the goroutine end once
// its read returns (the caller closes the body, which ends a read that
// waits on the network).
type ahead struct {
	full, free chan []byte
	stopped    chan struct{}
	once       sync.Once
	// err is the body's error, set before full is closed.
	err error
	// cur is what is left of the buffer being handed out, home that
	// buffer whole (given back on the next turn).
	cur, home []byte
}

func readAhead(r io.Reader) *ahead {
	a := &ahead{full: make(chan []byte, aheadSlots), free: make(chan []byte, aheadSlots), stopped: make(chan struct{})}
	for range aheadSlots {
		a.free <- make([]byte, aheadChunk)
	}
	go a.fill(r)
	return a
}

// fill reads the body into free buffers until it ends or the writer
// stops; a buffer goes out whole or with the body's last bytes.
func (a *ahead) fill(r io.Reader) {
	defer close(a.full)
	for {
		var buf []byte
		select {
		case buf = <-a.free:
		case <-a.stopped:
			return
		}
		n, err := io.ReadFull(r, buf)
		if n > 0 {
			select {
			case a.full <- buf[:n]:
			case <-a.stopped:
				return
			}
		}
		if err != nil {
			if errors.Is(err, io.ErrUnexpectedEOF) {
				err = io.EOF
			}
			a.err = err
			return
		}
	}
}

// Read hands out the bytes read ahead, in order; the body's error once
// they are all out.
func (a *ahead) Read(p []byte) (int, error) {
	if len(a.cur) == 0 {
		if a.home != nil {
			a.free <- a.home[:cap(a.home)]
			a.home = nil
		}
		buf, ok := <-a.full
		if !ok {
			return 0, a.err
		}
		a.cur, a.home = buf, buf
	}
	n := copy(p, a.cur)
	a.cur = a.cur[n:]
	return n, nil
}

// stop lets fill end. Safe to call more than once.
func (a *ahead) stop() { a.once.Do(func() { close(a.stopped) }) }
