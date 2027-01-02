package preview

import (
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
	"sync"
	"syscall"
	"time"

	"hearth/internal/pdfpage"
)

// PDFs are read and drawn in processes of their own (pdfworker.go), as
// Adobe Reader and Chrome do, because nothing inside a process can stop
// PDFium in the middle of a page without making every call into it dearer
// (laid-out text three to four times), and a page can take hours or all the
// memory there is. Here is the server's side: a few processes, each with one
// PDF at a time, kept for the next PDF and ended when none comes; killed
// when the request for the PDF ends or takes the process past its memory.
//
// They run in the jail, as ffmpeg does (video.go, FFmpeg). Where it cannot
// start them (a kernel without Landlock, a Hearth not built static) they
// run without, unlike ffmpeg: PDFium is WebAssembly and reaches nothing
// of the machine by itself, and its memory bound is the process's own.
const (
	// pdfIdle is how long a process without work is kept.
	pdfIdle = 5 * time.Minute
	// pdfStart bounds a process's start.
	pdfStart = time.Minute
	// pdfCompile bounds compiling PDFium: a second or two, minutes on a
	// small machine that is busy.
	pdfCompile = 10 * time.Minute
	// maxAnswer bounds what one piece of work may send back, and maxAsk one
	// read of the file (Blocks reads no more than it keeps).
	maxAnswer = 256 << 20
	maxAsk    = pdfBlock * pdfBlocks
)

// pdfProcs are the PDF processes of a Generator.
type pdfProcs struct {
	how *pdfStarter
	// idleFor is pdfIdle; the tests' is shorter.
	idleFor time.Duration
	// slots bounds the PDFs at work, so callers queue here (cancellable).
	slots chan struct{}

	// ctx ends with the Generator, and every process with it; all waits for
	// them to be gone.
	ctx  context.Context
	stop context.CancelFunc
	all  sync.WaitGroup

	mu   sync.Mutex
	idle []*pdfProc
}

func newPDFProcs(workers int, jail string) *pdfProcs {
	p := &pdfProcs{how: starterFor(jail), idleFor: pdfIdle, slots: make(chan struct{}, workers)}
	p.ctx, p.stop = context.WithCancel(context.Background())
	return p
}

// close kills every process and waits until they are gone.
func (p *pdfProcs) close() error {
	p.mu.Lock()
	closed := p.ctx.Err() != nil
	p.stop()
	p.mu.Unlock()
	p.all.Wait()
	if closed {
		return nil
	}
	return p.how.release()
}

// do has a process do w on src, each page it reads handed to page (nil for
// work without pages). When ctx ends first the process is killed in the
// middle of what it does, and err is ctx's.
func (p *pdfProcs) do(ctx context.Context, src Source, w pdfWork, page func(pdfPage) pageReply) (a pdfAnswer, err error) {
	if err := p.how.get(ctx); err != nil {
		return a, err
	}
	w.Size, w.Handles = src.Size(), pdfpage.HandleBudget
	for {
		a, err = p.doOnce(ctx, src, w, page)
		if err != nil || a.Next == 0 {
			return a, err
		}
		// The slot was free in between, and the process's instance new.
		w.From, w.Figures = a.Next, a.Figures
	}
}

var errPDFClosed = errors.New("preview: closed")

// doOnce is do for one opening of the file.
func (p *pdfProcs) doOnce(ctx context.Context, src Source, w pdfWork, page func(pdfPage) pageReply) (a pdfAnswer, err error) {
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	case <-ctx.Done():
		return a, ctx.Err()
	}
	c, err := p.take(ctx)
	if err != nil {
		return a, err
	}
	whole := false
	stop := context.AfterFunc(ctx, c.kill)
	defer func() {
		if !stop() {
			// What came of it may be half a reading.
			err = ctx.Err()
		} else if whole {
			p.rest(c)
		} else {
			c.kill()
		}
	}()
	r, err := src.Open(ctx)
	if err != nil {
		whole = true
		return a, err
	}
	defer r.Close()
	if a, err = c.work(r, w, page); err != nil {
		return a, err
	}
	whole = true
	switch {
	case a.Unsupported:
		return a, ErrUnsupported
	case a.Err != "":
		return a, errors.New(a.Err)
	}
	return a, nil
}

// pdfProc is one PDF process.
type pdfProc struct {
	kill context.CancelFunc
	enc  *gob.Encoder
	dec  *gob.Decoder
	raw  io.Writer
	// left is how much more it may send.
	left *io.LimitedReader
	// done closes when the process is gone, with its end in err and what it
	// said last in stderr.
	done   chan struct{}
	err    error
	stderr head
	idle   *time.Timer
}

// head keeps the start of what is written to it.
type head struct{ b []byte }

func (h *head) Write(p []byte) (int, error) {
	h.b = append(h.b, p[:min(len(p), 300-len(h.b))]...)
	return len(p), nil
}

// take is a process without work: one kept, else a new one.
func (p *pdfProcs) take(ctx context.Context) (*pdfProc, error) {
	for {
		p.mu.Lock()
		n := len(p.idle)
		if n == 0 {
			p.mu.Unlock()
			return p.start(ctx)
		}
		c := p.idle[n-1]
		p.idle = p.idle[:n-1]
		p.mu.Unlock()
		c.idle.Stop()
		select {
		case <-c.done: // it died meanwhile
		default:
			return c, nil
		}
	}
}

// rest keeps a process for the next PDF, for a while.
func (p *pdfProcs) rest(c *pdfProc) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.idle = append(p.idle, c)
	c.idle = time.AfterFunc(p.idleFor, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if i := slices.Index(p.idle, c); i >= 0 {
			p.idle = slices.Delete(p.idle, i, i+1)
			c.kill()
		}
	})
}

// start starts a process and waits until PDFium is ready in it.
func (p *pdfProcs) start(ctx context.Context) (*pdfProc, error) {
	p.mu.Lock()
	if p.ctx.Err() != nil {
		p.mu.Unlock()
		return nil, errPDFClosed
	}
	p.all.Add(1)
	p.mu.Unlock()
	c := &pdfProc{done: make(chan struct{})}
	var life context.Context
	life, c.kill = context.WithCancel(p.ctx)
	cmd := p.how.command(life)
	// A server that is killed takes its PDF processes with it. The kernel
	// means the thread that started them, so that one waits for them.
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
	cmd.Stderr = &c.stderr
	in, err := cmd.StdinPipe()
	out, outErr := cmd.StdoutPipe()
	if err = errors.Join(err, outErr); err != nil {
		p.all.Done()
		c.kill()
		return nil, fmt.Errorf("preview: pdf process: %w", err)
	}
	started := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer p.all.Done()
		defer close(c.done)
		defer c.kill()
		if c.err = cmd.Start(); c.err != nil {
			started <- c.err
			return
		}
		started <- nil
		c.err = cmd.Wait()
	}()
	if err := <-started; err != nil {
		return nil, fmt.Errorf("preview: pdf process: %w", err)
	}
	c.left = &io.LimitedReader{R: out, N: maxAnswer}
	c.raw, c.enc, c.dec = in, gob.NewEncoder(in), gob.NewDecoder(c.left)
	hangs := time.AfterFunc(pdfStart, c.kill)
	stop := context.AfterFunc(ctx, c.kill)
	err = c.dec.Decode(&pdfAnswer{})
	hangs.Stop()
	if !stop() {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, c.died("did not start")
	}
	return c, nil
}

// died ends a process that broke off and says what is known of it.
func (c *pdfProc) died(how string) error {
	c.kill()
	<-c.done
	return fmt.Errorf("preview: the PDF process %s: %v %s", how, c.err, c.stderr.b)
}

// work has the process do w, reading the file from r. An error is the
// process's end, not the work's (pdfAnswer.Err).
func (c *pdfProc) work(r io.ReadSeeker, w pdfWork, page func(pdfPage) pageReply) (pdfAnswer, error) {
	c.left.N = maxAnswer
	if err := c.enc.Encode(w); err != nil {
		return pdfAnswer{}, c.died("ended")
	}
	for {
		var a pdfAnswer
		if err := c.dec.Decode(&a); err != nil {
			if c.left.N <= 0 {
				return pdfAnswer{}, c.died(fmt.Sprintf("gave more than %d MB", maxAnswer>>20))
			}
			return pdfAnswer{}, c.died("ended")
		}
		var err error
		switch {
		case a.Ask != 0:
			if a.Ask < 0 || a.Ask > maxAsk || a.Off < 0 || a.Off > w.Size-int64(a.Ask) {
				return pdfAnswer{}, c.died("asked for what is not in the file")
			}
			err = c.give(r, a.Off, a.Ask)
		case a.Page != nil && page != nil:
			err = c.enc.Encode(page(*a.Page))
		default:
			return a, nil
		}
		if err != nil {
			return pdfAnswer{}, c.died("ended")
		}
	}
}

// give sends n bytes of the file, from off on.
func (c *pdfProc) give(r io.ReadSeeker, off int64, n int) error {
	b := make([]byte, n)
	_, err := r.Seek(off, io.SeekStart)
	if err == nil {
		_, err = io.ReadFull(r, b)
	}
	if err != nil {
		return c.enc.Encode(pdfBytes{})
	}
	if err := c.enc.Encode(pdfBytes{OK: true}); err != nil {
		return err
	}
	_, err = c.raw.Write(b)
	return err
}
