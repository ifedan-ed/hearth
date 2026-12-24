package forms

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/db/store"
)

// TestNumberKeypad: a phone's number keypad has no minus, so a question
// that takes negative numbers asks for the whole keyboard.
func TestNumberKeypad(t *testing.T) {
	below, zero := -5.0, 0.0
	for _, c := range []struct {
		min  *float64
		mode string
	}{{nil, "decimal"}, {&zero, "decimal"}, {&below, ""}} {
		if got := questionOf(&Question{ID: "n", Kind: KindNumber, Min: c.min}, Value{}, false, "").Mode; got != c.mode {
			t.Errorf("least %v: keyboard %q, want %q", c.min, got, c.mode)
		}
	}
}

// TestClosedPageSaysWhen: a form not open yet gives its opening as an
// instant the page's script shows in the visitor's own time, and in UTC
// without the script; one past its end says only that it is closed.
func TestClosedPageSaysWhen(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	at := now.Add(26 * time.Hour)
	draw := func(f store.Form) string {
		var b strings.Builder
		if err := fillTmpl.ExecuteTemplate(&b, "message", closedView(f, now, false)); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	if page := draw(store.Form{State: StateOpen, OpensAt: &at}); !strings.Contains(page, `This form opens on <time datetime="2027-01-03T14:00:00Z">3 January 2027 at 14:00 UTC</time>.`) {
		t.Errorf("a form not open yet: %s", page)
	}
	past := now.Add(-time.Hour)
	if page := draw(store.Form{State: StateOpen, ClosesAt: &past}); !strings.Contains(page, "This form is not taking answers.") || strings.Contains(page, "<time") {
		t.Errorf("a form past its end: %s", page)
	}
}
