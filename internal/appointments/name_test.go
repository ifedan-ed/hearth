package appointments

import (
	"net/http"
	"strings"
	"testing"
)

// A name with a double quote or a line break in it books like any other:
// neither can stand in an invitation's name, so it is written without.
func TestBookingNameWithQuotes(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, nil)
	for at, name := range map[string]string{
		"2026-11-30 09:00": `Samuel "Sam" Okafor`,
		"2026-11-30 10:00": "Sam\r\nATTENDEE:mailto:someone@hearth.test",
	} {
		f := renderedRevision(t, e, slotPath(p, lagos(t, at)), "pageRevision")
		f.Set("name", name)
		f.Set("email", "sam@hearth.test")
		f.Set("q0", "Hello")
		if w := bookingForm(e, slotPath(p, lagos(t, at)), f); w.Code != http.StatusSeeOther {
			t.Errorf("booking as %q: %d", name, w.Code)
		}
	}
	bs, err := e.s.Bookings(e.ctx, ada)
	if err != nil || len(bs) != 2 {
		t.Fatalf("bookings: %d %v", len(bs), err)
	}
	for _, b := range bs {
		if strings.ContainsAny(b.Name, "\r\n") {
			t.Errorf("the name kept a line break: %q", b.Name)
		}
	}
}
