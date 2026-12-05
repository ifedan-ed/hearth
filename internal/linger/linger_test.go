package linger

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"
)

// download serves size bytes at / and returns the server, its lingering
// listener (each close held at most 10 s) and its address.
func download(t *testing.T, size int) (*http.Server, *Listener, string) {
	t.Helper()
	return downloadHeld(t, size, 10*time.Second)
}

// downloadHeld is download with each close held at most max.
func downloadHeld(t *testing.T, size int, max time.Duration) (*http.Server, *Listener, string) {
	t.Helper()
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := Wrap(raw, max)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(size))
		chunk := make([]byte, 64<<10)
		for sent := 0; sent < size; sent += len(chunk) {
			if _, err := w.Write(chunk[:min(len(chunk), size-sent)]); err != nil {
				return
			}
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return srv, ln, raw.Addr().String()
}

// reader is a client that asks for / and reads the answer at about
// 8 MB/s through a small receive buffer, the way a phone or a proxy
// with a slow client reads, and closes its side at the end of the
// stream, as an HTTP client does. Each read holds mu, so taking mu
// stops the reader between reads (the data never stops before the
// end, so a read never holds it for long).
type reader struct {
	c      *net.TCPConn
	mu     sync.Mutex
	got    int64      // bytes read, under mu
	closed bool       // the reader has closed its side, under mu
	done   chan error // the read's last error
}

// get dials addr and starts reading slowly.
func get(t *testing.T, addr string) *reader {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	r := &reader{c: c.(*net.TCPConn), done: make(chan error, 1)}
	if err := r.c.SetReadBuffer(64 << 10); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(c, "GET / HTTP/1.1\r\nHost: test\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	go func() {
		buf := make([]byte, 32<<10)
		for {
			r.mu.Lock()
			n, err := c.Read(buf)
			r.got += int64(n)
			r.mu.Unlock()
			if err != nil {
				r.mu.Lock()
				_ = c.Close()
				r.closed = true
				r.mu.Unlock()
				r.done <- err
				return
			}
			time.Sleep(4 * time.Millisecond)
		}
	}()
	return r
}

// read returns the bytes read so far.
func (r *reader) read() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.got
}

// waitFor waits until r has read n bytes.
func (r *reader) waitFor(t *testing.T, n int64) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); r.read() < n; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("read %d bytes in 10 s, want %d", r.read(), n)
		}
	}
}

// TestWaitCutsAtItsDeadline: a peer that takes nothing holds the stop
// only until Wait's deadline, and is counted. The request is cut by the
// server's Close, as serve does when the grace runs out.
func TestWaitCutsAtItsDeadline(t *testing.T) {
	srv, ln, addr := download(t, 64<<20)
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := io.WriteString(c, "GET / HTTP/1.1\r\nHost: test\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond) // the handler blocks on the full buffers

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := srv.Shutdown(ctx); err == nil {
		t.Fatal("shutdown finished with a request blocked on its reader")
	}
	_ = srv.Close()
	start := time.Now()
	if cut := ln.Wait(start.Add(200 * time.Millisecond)); cut != 1 {
		t.Fatalf("Wait cut %d connections, want the one whose peer took nothing", cut)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("Wait took %v past a deadline of 200 ms", took)
	}
}

// TestConnKeepsWhatHTTPUses: the wrapped connection still offers
// ReadFrom (http.Server sends files with sendfile through it) and
// CloseWrite, and a second Close reports the connection closed.
func TestConnKeepsWhatHTTPUses(t *testing.T) {
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := Wrap(raw, time.Second)
	defer ln.Close()
	client, err := net.Dial("tcp", raw.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	c, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.(io.ReaderFrom); !ok {
		t.Error("the connection lost ReadFrom: downloads would be copied through the process")
	}
	if _, ok := c.(interface{ CloseWrite() error }); !ok {
		t.Error("the connection lost CloseWrite")
	}
	if err := c.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := c.Close(); err == nil {
		t.Error("a second Close reported no error")
	}
	// The peer sees the FIN, then closes; the socket is then let go.
	if n, err := client.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("the peer read %d, %v after Close; want end of stream", n, err)
	}
	_ = client.Close()
	if cut := ln.Wait(time.Now().Add(5 * time.Second)); cut != 0 {
		t.Fatalf("Wait cut %d, want 0 once the peer closed", cut)
	}
}

// TestWaitHoldsForAPeerStillOpen: a peer that has every byte but has not
// closed (a proxy whose own client is still reading what it holds)
// keeps the stop waiting, since a proxy that stops with the container
// would lose what it holds; its close ends the wait at once.
func TestWaitHoldsForAPeerStillOpen(t *testing.T) {
	srv, ln, addr := download(t, 1<<10)
	c, br := fetchKeepOpen(t, addr, 1<<10)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	waited := make(chan int, 1)
	go func() { waited <- ln.Wait(time.Now().Add(10 * time.Second)) }()
	select {
	case cut := <-waited:
		t.Fatalf("Wait returned (cut %d) while the peer was still open", cut)
	case <-time.After(300 * time.Millisecond):
	}
	// The peer sees the server's FIN, then closes.
	if n, err := br.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("the peer read %d, %v after the stop; want end of stream", n, err)
	}
	_ = c.Close()
	select {
	case cut := <-waited:
		if cut != 0 {
			t.Fatalf("Wait cut %d connections, want none", cut)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Wait still waiting 2 s after the peer closed")
	}
}

// fetchKeepOpen reads the whole answer of size bytes at / and leaves the
// connection open, as a proxy does while its own client still reads.
func fetchKeepOpen(t *testing.T, addr string, size int) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if _, err := io.WriteString(c, "GET / HTTP/1.1\r\nHost: test\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	if body, err := io.ReadAll(resp.Body); err != nil || len(body) != size {
		t.Fatalf("body: %d bytes, %v", len(body), err)
	}
	return c, br
}

// TestWaitCountsAConnectionAtItsBound: a peer still open when its
// connection's own bound runs out is let go then, before Wait's deadline,
// and Wait counts it as cut (serve logs the count).
func TestWaitCountsAConnectionAtItsBound(t *testing.T) {
	srv, ln, addr := downloadHeld(t, 1<<10, 200*time.Millisecond)
	fetchKeepOpen(t, addr, 1<<10)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	start := time.Now()
	if cut := ln.Wait(start.Add(10 * time.Second)); cut != 1 {
		t.Fatalf("Wait counted %d cut, want the one let go at its bound", cut)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("Wait took %v, past the connection's bound of 200 ms", took)
	}
}
