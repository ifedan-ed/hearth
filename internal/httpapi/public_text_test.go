package httpapi_test

import (
	"strings"
	"testing"
)

// What a stranger types on a public page may hold bytes the database
// cannot: it is kept without them, never refused with a server error.
func TestPublicTextWithOddBytes(t *testing.T) {
	e, _ := callsEnv(t)
	_, _, _, meet, booker := bookedMeeting(t, e, false)
	anon := e.client()
	if g := must(t, anon.do("POST", meet+"/guest", map[string]any{"name": "Ga\x00il"}), 200); g.body["name"] != "Gail" {
		t.Fatalf("a meeting's guest: %s", g.raw)
	}
	_, token, _ := makeForm(t, booker, "Club", oneQuestion(map[string]any{"id": "why", "kind": "long", "title": "Why?"}), map[string]any{"state": "open", "audience": "anyone"})
	status, _, page := anon.formPost(t, token, map[string][]string{"q.why": {"Be\x00cause\xff\r\nof the sea"}}, nil)
	if status != 303 {
		t.Fatalf("a form's answer: %d %s", status, page)
	}
	var kept string
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT data::text FROM tbl_rows ORDER BY id DESC LIMIT 1`).Scan(&kept); err != nil || !strings.Contains(kept, `Because\nof the sea`) {
		t.Fatalf("kept %s, %v", kept, err)
	}
}
