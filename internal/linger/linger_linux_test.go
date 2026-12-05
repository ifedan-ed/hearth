package linger

import (
	"context"
	"io"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// received is what r's application has read plus what its kernel holds
// for it unread (SIOCINQ): everything that would survive the server's
// process ending now. r is paused while it is counted.
func (r *reader) received(t *testing.T) int64 {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return r.got
	}
	rc, err := r.c.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var inq int
	var ierr error
	if err := rc.Control(func(fd uintptr) { inq, ierr = unix.IoctlGetInt(int(fd), unix.SIOCINQ) }); err != nil || ierr != nil {
		t.Fatalf("SIOCINQ: %v %v", err, ierr)
	}
	return r.got + int64(inq)
}

// TestSlowReaderGetsEveryByteAcrossShutdown is the fault this package
// is for: a download read slowly while the server stops. When the stop
// (Shutdown, then Wait) returns the process may end and, in a container,
// its network with it, so by then every byte must be on the reader's
// side. Without the lingering close Shutdown returns as soon as the
// handler has written its last chunk into the kernel, with megabytes
// still queued on the server's side.
func TestSlowReaderGetsEveryByteAcrossShutdown(t *testing.T) {
	const size = 8 << 20
	srv, ln, addr := download(t, size)
	r := get(t, addr)
	r.waitFor(t, 1<<20)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if cut := ln.Wait(time.Now().Add(10 * time.Second)); cut != 0 {
		t.Fatalf("Wait cut %d connections, want none", cut)
	}
	// The process would end here.
	atStop := r.received(t)

	if err := <-r.done; err != io.EOF {
		t.Fatalf("the download ended with %v, want a clean end of stream", err)
	}
	total := r.read()
	if total < size {
		t.Fatalf("read %d bytes in all, fewer than the body's %d", total, size)
	}
	if atStop != total {
		t.Fatalf("the stop returned with %d of %d bytes on the reader's side: %d were still queued on the server's",
			atStop, total, total-atStop)
	}
}
