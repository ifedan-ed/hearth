package extract

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

// pagedFake is a PDFStream over pages in memory; each EachPage call is
// one opening of the file, counted, and a page takes slow to read.
type pagedFake struct {
	pages []string
	slow  time.Duration
	opens int
}

func (f *pagedFake) EachPage(ctx context.Context, _ Source, from, to int, fn func(int, string) bool) (int, error) {
	f.opens++
	for p := from; p <= min(to, len(f.pages)); p++ {
		time.Sleep(f.slow)
		if !fn(p, f.pages[p-1]) {
			break
		}
	}
	return len(f.pages), nil
}

func (f *pagedFake) PageAlone(context.Context, Source, int) ([]byte, int, error) {
	return nil, len(f.pages), nil
}

type nowhere struct{}

func (nowhere) Open(context.Context) (io.ReadSeekCloser, error) { return nil, errors.New("not opened") }
func (nowhere) Size() int64                                     { return 0 }

// TestReadPDF: pages come as Read gives them (a page line before each
// page with words, none for a one-page file); a long read is cut into
// rounds of about a second, with Between run between them; MaxChars
// stops the reading early; MaxPages bounds it.
func TestReadPDF(t *testing.T) {
	ctx := context.Background()
	f := &pagedFake{pages: []string{"first  \r\n\r\n\r\nwords", "", "third"}}
	d, err := New(nil).WithStream(f).ReadPDF(ctx, nowhere{}, StreamOptions{})
	if err != nil || d.Pages != 3 || d.Text != "--- Page 1 ---\nfirst\n\nwords\n\n--- Page 3 ---\nthird" {
		t.Fatalf("%d pages %q %v", d.Pages, d.Text, err)
	}
	one := &pagedFake{pages: []string{"alone"}}
	if d, _ := New(nil).WithStream(one).ReadPDF(ctx, nowhere{}, StreamOptions{}); d.Text != "alone" || d.Pages != 1 {
		t.Fatalf("one page: %+v", d)
	}

	// Rounds: 30 pages of 100 ms are three openings or so, Between
	// between each.
	slow := &pagedFake{pages: make([]string, 30), slow: 100 * time.Millisecond}
	for i := range slow.pages {
		slow.pages[i] = "page words"
	}
	between := 0
	d, err = New(nil).WithStream(slow).ReadPDF(ctx, nowhere{}, StreamOptions{Between: func(context.Context) error { between++; return nil }})
	if err != nil || strings.Count(d.Text, "page words") != 30 {
		t.Fatalf("rounds: %q %v", d.Text, err)
	}
	if slow.opens < 3 || between != slow.opens-1 {
		t.Fatalf("%d openings, Between ran %d times", slow.opens, between)
	}
	// Between's error ends the reading with it.
	stop := errors.New("stopped")
	slow.opens = 0
	if _, err := New(nil).WithStream(slow).ReadPDF(ctx, nowhere{}, StreamOptions{Between: func(context.Context) error { return stop }}); !errors.Is(err, stop) || slow.opens != 1 {
		t.Fatalf("Between's error: %v after %d openings", err, slow.opens)
	}

	many := &pagedFake{pages: make([]string, 50)}
	for i := range many.pages {
		many.pages[i] = strings.Repeat("x", 100)
	}
	if d, _ := New(nil).WithStream(many).ReadPDF(ctx, nowhere{}, StreamOptions{MaxChars: 500}); strings.Count(d.Text, "--- Page") != 5 || d.Pages != 50 {
		t.Fatalf("MaxChars: %d pages read of %d", strings.Count(d.Text, "--- Page"), d.Pages)
	}
	if d, _ := New(nil).WithPages(10).WithStream(many).ReadPDF(ctx, nowhere{}, StreamOptions{}); strings.Count(d.Text, "--- Page") != 10 || d.Pages != 10 {
		t.Fatalf("MaxPages: %d pages read, %d counted", strings.Count(d.Text, "--- Page"), d.Pages)
	}
	if New(fakePDF{}).Streams("a.pdf", "") || !New(fakePDF{}).WithStream(many).Streams("a.pdf", "") || New(fakePDF{}).WithStream(many).Streams("a.docx", "") {
		t.Fatal("Streams")
	}
}
