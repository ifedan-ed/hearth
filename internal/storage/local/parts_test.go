package local

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/storage"
)

// TestParts: bytes staged in parts, written in any order and at the same
// time, are published as the whole they make; a part never writes outside
// its range, and a reader that gives fewer or more bytes than the part
// says is refused.
func TestParts(t *testing.T) {
	ctx := context.Background()
	b := newBackend(t).(*Backend)
	// Larger than the copy buffer, so a part is several writes.
	want := make([]byte, 3*partBuffer+1234)
	rand.Read(want)
	st, ok, err := b.StageParts(ctx, "whole.bin", int64(len(want)))
	if err != nil || !ok || st.Size != int64(len(want)) {
		t.Fatalf("stage: %+v %v %v", st, ok, err)
	}
	if list, _ := b.List(ctx, ""); len(list) != 0 {
		t.Fatalf("staged bytes show in the listing: %v", list)
	}
	const parts = 7
	each := int64(len(want)) / parts
	var wg sync.WaitGroup
	errs := make(chan error, parts+1)
	for i := parts; i >= 0; i-- {
		off := int64(i) * each
		n := min(each, int64(len(want))-off)
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- b.WritePart(ctx, st.Ref, off, bytes.NewReader(want[off:off+n]), n)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	// Outside the staged bytes, or not the length said: refused, and the
	// bytes beside the part are untouched.
	if err := b.WritePart(ctx, st.Ref, int64(len(want))-2, strings.NewReader("abc"), 3); !errors.Is(err, storage.ErrInvalidRange) {
		t.Fatalf("a part past the end: %v", err)
	}
	if err := b.WritePart(ctx, st.Ref, -1, strings.NewReader("abc"), 3); !errors.Is(err, storage.ErrInvalidRange) {
		t.Fatalf("a part before the start: %v", err)
	}
	if err := b.WritePart(ctx, st.Ref, 10, strings.NewReader("ab"), 3); err == nil {
		t.Fatal("a short part was taken")
	}
	if err := b.WritePart(ctx, st.Ref, 10, bytes.NewReader(want[10:14]), 3); err == nil {
		t.Fatal("a long part was taken")
	}
	// The short part above wrote two bytes inside its own range: written
	// again whole, as a sender does after a failure.
	if err := b.WritePart(ctx, st.Ref, 10, bytes.NewReader(want[10:13]), 3); err != nil {
		t.Fatal(err)
	}
	if err := b.WritePart(ctx, storage.StagingDir+"/0000000000000000", 0, strings.NewReader("a"), 1); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("a part of staged bytes that are gone: %v", err)
	}

	if _, err := b.Publish(ctx, st.Ref, "whole.bin", time.Time{}); err != nil {
		t.Fatal(err)
	}
	r, err := b.Read(ctx, "whole.bin", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if !bytes.Equal(got, want) {
		t.Fatal("the published file is not the parts put together")
	}
}

// TestPartsSealed: what keeps bytes put together from parts from changing
// after they were read for their hash. SealParts waits for a part that is
// still being written, refuses to seal what its caller finds incomplete,
// and once it has sealed no part is taken: not by reference, not through
// a descriptor opened before the seal, not after the bytes were published
// and given their write bits back. Seen failing before the change: there
// was no seal, and a part held open wrote into the published file.
func TestPartsSealed(t *testing.T) {
	ctx := context.Background()
	b := newBackend(t).(*Backend)
	st, _, err := b.StageParts(ctx, "f.bin", 10)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := b.PartsHeld(ctx, st.Ref); err != nil || n != 0 {
		t.Fatalf("an empty staged file holds %d bytes (%v)", n, err)
	}
	// A part cut short holds the room of what it wrote.
	if err := b.WritePart(ctx, st.Ref, 0, strings.NewReader("abc"), 5); err == nil {
		t.Fatal("a short part was taken")
	}
	if n, err := b.PartsHeld(ctx, st.Ref); err != nil || n < 3 || n > 10 {
		t.Fatalf("after a part cut short %d bytes are held (%v)", n, err)
	}
	if err := b.WritePart(ctx, st.Ref, 0, strings.NewReader("AAAAA"), 5); err != nil {
		t.Fatal(err)
	}

	// A part under way: its first byte is in, the rest is not.
	pr, pw := io.Pipe()
	late := make(chan error, 1)
	go func() { late <- b.WritePart(ctx, st.Ref, 5, pr, 5) }()
	if _, err := pw.Write([]byte("B")); err != nil {
		t.Fatal(err)
	}
	// A descriptor a writer opened before the seal, not yet used.
	old, err := b.root.OpenFile(st.Ref, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()

	asked := 0
	whole := func() error { asked++; return nil }
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	err = b.SealParts(short, st.Ref, whole)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) || asked != 0 {
		t.Fatalf("a seal beside a part under way: %v (asked %d)", err, asked)
	}
	sealed := make(chan error, 1)
	go func() { sealed <- b.SealParts(ctx, st.Ref, whole) }()
	select {
	case err := <-sealed:
		t.Fatalf("the seal did not wait for the part under way: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	pw.Write([]byte("BBBB"))
	pw.Close()
	if err := <-late; err != nil {
		t.Fatalf("the part under way: %v", err)
	}
	// Not whole, says the caller: nothing is sealed.
	if err := <-sealed; err != nil || asked != 1 {
		t.Fatalf("the seal after the part: %v (asked %d)", err, asked)
	}

	// Sealed: no part by reference, none through the old descriptor.
	if err := b.WritePart(ctx, st.Ref, 0, strings.NewReader("EVIL!"), 5); !errors.Is(err, storage.ErrSealed) {
		t.Fatalf("a part after the seal: %v", err)
	}
	if err := b.writePart(old, st.Ref, st.Ref, 0, strings.NewReader("EVIL!"), 5); !errors.Is(err, storage.ErrSealed) {
		t.Fatalf("a part through a descriptor older than the seal: %v", err)
	}
	// Sealing again asks again and is no error.
	if err := b.SealParts(ctx, st.Ref, whole); err != nil || asked != 2 {
		t.Fatalf("a second seal: %v (asked %d)", err, asked)
	}

	// Published, the file is writable as every file of the tree, and the
	// old descriptor still cannot write it: it no longer has its staged
	// name.
	if _, err := b.Publish(ctx, st.Ref, "f.bin", time.Time{}); err != nil {
		t.Fatal(err)
	}
	fi, err := b.root.Lstat("f.bin")
	if err != nil || fi.Mode().Perm() != fileMode {
		t.Fatalf("the published file's mode: %v %v", fi.Mode(), err)
	}
	if err := b.writePart(old, st.Ref, st.Ref, 0, strings.NewReader("EVIL!"), 5); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("a part through a descriptor older than the publish: %v", err)
	}
	if err := b.WritePart(ctx, st.Ref, 0, strings.NewReader("EVIL!"), 5); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("a part after the publish: %v", err)
	}
	if _, err := b.PartsHeld(ctx, st.Ref); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("held by staged bytes that are gone: %v", err)
	}
	r, err := b.Read(ctx, "f.bin", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if string(got) != "AAAAABBBBB" {
		t.Fatalf("the published file is %q", got)
	}

	// A seal its caller refuses leaves the bytes open for more parts.
	st, _, err = b.StageParts(ctx, "g.bin", 4)
	if err != nil {
		t.Fatal(err)
	}
	missing := errors.New("a part is missing")
	if err := b.SealParts(ctx, st.Ref, func() error { return missing }); err != missing {
		t.Fatalf("a refused seal: %v", err)
	}
	if err := b.WritePart(ctx, st.Ref, 0, strings.NewReader("abcd"), 4); err != nil {
		t.Fatalf("a part after a refused seal: %v", err)
	}
	if err := b.SealParts(ctx, storage.StagingDir+"/0000000000000000", whole); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("a seal of staged bytes that are gone: %v", err)
	}
}
