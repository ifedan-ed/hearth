package httpapi_test

import (
	"context"
	"testing"

	"hearth/internal/index"
)

// TestIndexSearchStates holds what a search answers in each state an
// admin can put the index in, and that it says which (Result.Contents,
// which the search page shows): search by meaning off leaves the words
// and the names; a backlog leaves what is ready, marked "indexing"; the
// index off finds nothing in contents and says "off", while a file's
// name is still found by Files' own search. No state is an error.
// (2026-12-06: an admin switched search by meaning off and took the
// blank page that followed for a search that no longer worked.)
func TestIndexSearchStates(t *testing.T) {
	e, _, meaning := indexEnv(t)
	ctx := context.Background()
	e.user("alice", false, "user")
	al := e.client()
	must(t, al.signin("alice", pw), 200)
	must(t, al.putBytes("/Docs/quillname ledger.txt", []byte("The tarnword budget for the boat house roof.")), 200)
	settle(t, e)

	// contents asks both finders, as the Copilot does; names asks Files.
	contents := func() resp { return search(t, al, "tarnword", "match=both") }
	names := func() int {
		return len(must(t, al.do("GET", "/api/v1/files/search?q=quillname&limit=8", nil), 200).body["items"].([]any))
	}
	expect := func(when string, r resp, hits int, state, meaningIs string) {
		t.Helper()
		if got := len(r.body["hits"].([]any)); got != hits {
			t.Errorf("%s: %d hits, want %d", when, got, hits)
		}
		if r.body["contents"] != state {
			t.Errorf("%s: contents %v, want %s", when, r.body["contents"], state)
		}
		if meaningIs != "" && r.body["meaning"] != meaningIs {
			t.Errorf("%s: meaning %v, want %s", when, r.body["meaning"], meaningIs)
		}
		if n := names(); n != 1 {
			t.Errorf("%s: %d files by name, want 1", when, n)
		}
	}
	set := func(change func(*index.Settings)) {
		t.Helper()
		s, err := e.app.Content.Settings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		change(&s)
		if _, err := e.app.Content.SetSettings(ctx, s); err != nil {
			t.Fatal(err)
		}
	}

	if meaning {
		expect("everything on", contents(), 1, index.ContentsOn, "on")
	}

	// Search by meaning off, the cutoff 0 (as on the live server that
	// day): the words find it, and it is no error.
	set(func(s *index.Settings) { s.EmbedModel, s.MinScore = "", 0 })
	expect("meaning off", contents(), 1, index.ContentsOn, "off")
	expect("meaning off, words asked", search(t, al, "tarnword"), 1, index.ContentsOn, "off")

	// A backlog: documents waiting in the lane (here not yet due, so the
	// runner leaves them). What is ready is found, and the answer says
	// the index is behind. Setting the settings reads the state afresh.
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO jobs (kind, key, payload, run_at, lane, priority)
		SELECT 'index.doc', 'file:backlog-' || g, '{"kind":"file","ref":"0"}', now() + interval '1 hour', 'index', -10
		FROM generate_series(1, 60) g`); err != nil {
		t.Fatal(err)
	}
	set(func(*index.Settings) {})
	expect("a backlog", contents(), 1, index.ContentsIndexing, "off")
	if _, err := e.app.Pool.Exec(ctx, `DELETE FROM jobs WHERE kind = 'index.doc' AND key LIKE 'file:backlog-%'`); err != nil {
		t.Fatal(err)
	}
	set(func(*index.Settings) {})
	expect("the backlog read", contents(), 1, index.ContentsOn, "off")

	// The index off: nothing in contents, said so; the name still found.
	set(func(s *index.Settings) { s.Enabled = false })
	expect("index off", contents(), 0, index.ContentsOff, "off")

	// And on again: the text is still there.
	set(func(s *index.Settings) { s.Enabled = true })
	settle(t, e)
	expect("index on again", contents(), 1, index.ContentsOn, "off")
}
