package watermark

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"hearth/internal/pdfengine"
)

// TestText: the line names who and the minute in UTC, and a long name is
// cut so the whole line fits what the picture engine draws.
func TestText(t *testing.T) {
	at := time.Date(2026, 11, 29, 22, 47, 31, 0, time.FixedZone("WAT", 3600))
	if got := (Mark{Who: "  Ada   Ọlọ́run (ada@x.org) ", At: at}).Text(); got != "Ada Ọlọ́run (ada@x.org) · 2026-11-29 21:47 UTC" {
		t.Fatalf("text: %q", got)
	}
	long := Mark{Who: strings.Repeat("é", 400), At: at}.Text()
	if utf8.RuneCountInString(long) != maxText || !strings.HasSuffix(long, " · 2026-11-29 21:47 UTC") {
		t.Fatalf("long: %d %q", utf8.RuneCountInString(long), long[len(long)-30:])
	}
	if got := (Mark{At: at}).Text(); got != "2026-11-29 21:47 UTC" {
		t.Fatalf("nobody: %q", got)
	}
	if LinkWho(7, false, "x@y.org") != "Public link 7" || LinkWho(7, true, "x@y.org") != "x@y.org" {
		t.Fatal("link names")
	}
}

// TestFewReadAtOnce: however many copies are asked for together, only
// maxDrawn of them read their file; the rest wait first.
func TestFewReadAtOnce(t *testing.T) {
	s := New(&pdfengine.Engine{}, nil)
	opened, release := make(chan struct{}, 3*maxDrawn), make(chan struct{})
	gone := errors.New("gone")
	var wg sync.WaitGroup
	for i := range 3 * maxDrawn {
		wg.Go(func() {
			_, err := s.Apply(context.Background(), Key{FileID: int64(i)}, KindPDF, "application/pdf", Mark{}, func() (io.ReadCloser, error) {
				opened <- struct{}{}
				<-release
				return nil, gone
			})
			if !errors.Is(err, gone) {
				t.Errorf("err %v", err)
			}
		})
	}
	for range maxDrawn {
		<-opened
	}
	select {
	case <-opened:
		t.Error("more files were read than are drawn at once")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	wg.Wait()
}

// TestKindOf: PDFs and the pictures the engine reads are marked; the rest
// is not.
func TestKindOf(t *testing.T) {
	for mime, want := range map[string]string{"application/pdf": KindPDF, "image/jpeg": KindPicture, "IMAGE/PNG; q=1": KindPicture,
		"image/heic": KindPicture, "image/svg+xml": KindNone, "text/plain": KindNone, "video/mp4": KindNone} {
		if got := KindOf(mime); got != want {
			t.Errorf("%s: %q, want %q", mime, got, want)
		}
	}
}

// TestCache: the least recently used copy goes first, the bytes stay
// within the bound, and a copy larger than an entry may be is not kept.
func TestCache(t *testing.T) {
	c := newCache(10)
	c.put("a", Copy{Data: make([]byte, 4)})
	c.put("b", Copy{Data: make([]byte, 4)})
	c.get("a")
	c.put("c", Copy{Data: make([]byte, 4)})
	if _, ok := c.get("b"); ok {
		t.Fatal("the least recent copy was kept")
	}
	if _, ok := c.get("a"); !ok || c.size != 8 {
		t.Fatalf("kept: size %d", c.size)
	}
	c.put("huge", Copy{Data: make([]byte, maxEntry+1)})
	if _, ok := c.get("huge"); ok {
		t.Fatal("an oversized copy was kept")
	}
}
