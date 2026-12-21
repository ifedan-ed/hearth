package appointments

import (
	"errors"
	"testing"

	"hearth/internal/db/store"
)

// Force the exact interleaving between reading a page and obtaining its
// owner's reservation lock without relying on a timing-sensitive sleep.
func TestBookingOfferAfterPageChange(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	page := e.page(ada, nil)
	reserve := func(o offer) error {
		return e.s.tx(e.ctx, func(q *store.Queries) error { return o.lock(e.ctx, q) })
	}
	load := func() offer {
		t.Helper()
		o, err := e.s.offerBySlug(e.ctx, page.Slug)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	before := load()
	if err := reserve(before); err != nil {
		t.Fatal(err)
	}
	in := PageInput{Slug: page.Slug, Title: page.Title, CalendarID: page.CalendarID, Active: true, Rules: page.Rules}
	in.Rules.Link = "https://meet.example.org/revised"
	if _, err := e.s.UpdatePage(e.ctx, ada, page.ID, in); err != nil {
		t.Fatal(err)
	}
	if err := reserve(before); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("reserved a superseded offer: %v", err)
	}
	revised := load()
	if err := reserve(revised); err != nil {
		t.Fatal(err)
	}
	in.Active = false
	if _, err := e.s.UpdatePage(e.ctx, ada, page.ID, in); err != nil {
		t.Fatal(err)
	}
	if err := reserve(revised); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("reserved a closed page: %v", err)
	}
	if err := e.s.DeletePage(e.ctx, ada, page.ID); err != nil {
		t.Fatal(err)
	}
	if err := reserve(revised); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("reserved a missing page: %v", err)
	}
}
