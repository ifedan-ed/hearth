package httpapi_test

import (
	"context"
	"reflect"
	"testing"
)

// Personal ranking through the API (docs/plans/one-index.md, step d):
// what is counted where, that it changes only the order of a person's
// own results, and the two switches (a person's Clear, the admins'
// "Personal ranking").

// signalRows are one person's rows as "kind ref", in order.
func signalRows(t *testing.T, e *env, user string) []string {
	t.Helper()
	// Counts are written every few seconds; a test writes them now.
	e.app.Signals.Flush(context.Background())
	rows, err := e.app.Pool.Query(context.Background(), `SELECT kind || ' ' || ref FROM signals WHERE user_id = $1 ORDER BY 1`, e.idOf(user))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func TestPersonalRanking(t *testing.T) {
	e, _, _ := indexEnv(t)
	ctx := context.Background()
	e.user("root", true, "user")
	e.user("alice", false, "user")
	bobU := e.user("bob", false, "user")
	al, bo, ad := e.client(), e.client(), e.client()
	must(t, al.signin("alice", pw), 200)
	must(t, bo.signin("bob", pw), 200)
	must(t, ad.signin("root", pw), 200)

	// Two files of one name with the same words: namesakes.
	text := []byte("Budget for the workshop: lathes, drills and timber, with the totals by quarter.")
	must(t, al.putBytes("/Old/Budget.txt", text), 200)
	must(t, al.putBytes("/New/Budget.txt", text), 200)
	settle(t, e)
	// Making a file is not counted (an upload is not yet work on it).
	if got := signalRows(t, e, "alice"); len(got) != 0 {
		t.Fatalf("counted on upload: %v", got)
	}
	before := hitPaths(search(t, al, "budget"))
	if len(before) != 2 {
		t.Fatalf("namesakes: %v", before)
	}
	second := before[1]

	// Alice shares the one ranked second with Bob: it is the one she
	// works with, and it ranks first now. Nothing about the file itself
	// changed (no new date, no new words).
	must(t, al.do("POST", "/api/v1/shares", map[string]any{"path": second, "type": "user", "withId": bobU.ID, "permissions": 1}), 201)
	id := e.entryID(t, "alice", second)
	if got := signalRows(t, e, "alice"); !reflect.DeepEqual(got, []string{"file " + id, "person bob"}) {
		t.Fatalf("alice's signals after sharing: %v", got)
	}
	// Bob learns only that he works with Alice.
	if got := signalRows(t, e, "bob"); !reflect.DeepEqual(got, []string{"person alice"}) {
		t.Fatalf("bob's signals: %v", got)
	}
	after := hitPaths(search(t, al, "budget"))
	if len(after) != 2 || after[0] != second || after[1] != before[0] {
		t.Fatalf("after sharing: %v (before %v)", after, before)
	}

	// Saving over a file is an edit.
	must(t, al.putBytes(before[0], append(text, " Revised."...)), 200)
	if got := signalRows(t, e, "alice"); len(got) != 3 {
		t.Fatalf("after an edit: %v", got)
	}
	settle(t, e)

	// Alice clears hers: gone, Bob's untouched, and nobody's route lists any.
	must(t, al.do("DELETE", "/api/v1/me/index/signals", nil), 204)
	if got := signalRows(t, e, "alice"); len(got) != 0 {
		t.Fatalf("after Clear: %v", got)
	}
	if got := signalRows(t, e, "bob"); len(got) != 1 {
		t.Fatalf("bob after alice's Clear: %v", got)
	}
	if r := al.do("GET", "/api/v1/me/index/signals", nil); r.status != 405 && r.status != 404 {
		t.Fatalf("a route lists signals: %d", r.status)
	}

	// The admins switch personal ranking off: everything recorded goes,
	// and nothing is recorded from then on.
	st := must(t, ad.do("GET", "/api/v1/admin/index", nil), 200).body["settings"].(map[string]any)
	if st["signals"] != true {
		t.Fatalf("personal ranking is not on by default: %v", st)
	}
	st["signals"] = false
	must(t, ad.do("PUT", "/api/v1/admin/index", st), 200)
	var n int
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM signals`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows after switching off: %d %v", n, err)
	}
	must(t, al.putBytes(second, append(text, " Again."...)), 200)
	if got := signalRows(t, e, "alice"); len(got) != 0 {
		t.Fatalf("recorded while off: %v", got)
	}
}

// Opening a Notes page counts as opening its file.
func TestOpeningIsCounted(t *testing.T) {
	w := newNotesWorld(t)
	_, sec := w.notebook(t, w.dan, "Work")
	p := w.page(t, w.dan, sec, "Standup")
	if got := signalRows(t, w.e, "dan"); len(got) != 0 {
		t.Fatalf("counted before any open: %v", got)
	}
	must(t, w.dan.do("GET", "/api/v1/notes/pages/"+p["id"].(string), nil), 200)
	fileID := num(t, p, "fileId")
	if got := signalRows(t, w.e, "dan"); !reflect.DeepEqual(got, []string{"file " + itoa(fileID)}) {
		t.Fatalf("after opening: %v (file %d)", got, fileID)
	}
	// A page Eve may not open counts nothing for her.
	if r := w.eve.do("GET", "/api/v1/notes/pages/"+p["id"].(string), nil); r.status == 200 {
		t.Fatal("eve opened dan's page")
	}
	if got := signalRows(t, w.e, "eve"); len(got) != 0 {
		t.Fatalf("eve: %v", got)
	}
}

// entryID is the id of a file in a person's home, as the index's ref.
func (e *env) entryID(t *testing.T, user, path string) string {
	t.Helper()
	var id int64
	if err := e.app.Pool.QueryRow(context.Background(), `SELECT id FROM fs_entries WHERE storage_key = 'home:' || $1::bigint AND path = ltrim($2, '/')`,
		e.idOf(user), path).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return itoa(id)
}
