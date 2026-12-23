package changes

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"hearth/internal/fault"
	"hearth/internal/files"
)

// TestNCross (R23, docs/sync-api.md 6.2): numbers never cross storages.
// Storage A at head 5000, B at 10; a folder with three files moved from A
// to B: the four entries carry B's 11 to 14 in some order, A has one
// marker, 5001; a reader of B at cursor 10 is given four upserts; a later
// edit of one takes 15; a folder delete conditional on B's cursor 14 is
// then 412 unchangedSince. Nothing was built for it: a move to another
// storage already numbers what it carries anew (moveRows).
func TestNCross(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	tf := w.teamFolder("Team", ada)
	home, team := fmt.Sprintf("home:%d", ada.ID), fmt.Sprintf("tf:%d", tf)
	w.mkdir(ada, "/dir")
	for i := range 3 {
		w.write(ada, fmt.Sprintf("/dir/%d.txt", i), "x")
	}
	reader := w.client(ada, fmt.Sprintf("team:%d", tf))
	for key, seq := range map[string]int64{home: 5000, team: 10} {
		if _, err := w.pool.Exec(w.ctx, "UPDATE fs_feed_heads SET seq = $2 WHERE storage_key = $1", key, seq); err != nil {
			t.Fatal(err)
		}
	}
	reader.list()
	if s := reader.seqOf(reader.cursor); s != 10 {
		t.Fatalf("the reader of B stands at %d", s)
	}

	moved := w.move(ada, "/dir", "/Team/dir")
	var seqs []int64
	rows, err := w.pool.Query(w.ctx, "SELECT change_seq FROM fs_entries WHERE storage_key = $1 AND (path = 'dir' OR path LIKE 'dir/%')", team)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var s int64
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		seqs = append(seqs, s)
	}
	rows.Close()
	slices.Sort(seqs)
	if !slices.Equal(seqs, []int64{11, 12, 13, 14}) {
		t.Fatalf("the moved entries' numbers in B: %v", seqs)
	}
	var markers []int64
	rows, err = w.pool.Query(w.ctx, "SELECT seq FROM fs_gone WHERE storage_key = $1 AND seq > 5000 ORDER BY seq", home)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var s int64
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		markers = append(markers, s)
	}
	rows.Close()
	if !slices.Equal(markers, []int64{5001}) {
		t.Fatalf("A's markers after the move: %v", markers)
	}

	p, err := w.feed.Changes(w.ctx, ada, reader.mount, reader.cursor, 0)
	if err != nil {
		t.Fatal(err)
	}
	ups := 0
	for _, ch := range p.Changes {
		if ch.Upsert != nil {
			ups++
		}
	}
	if ups != 4 || len(p.Changes) != 4 {
		t.Fatalf("the reader of B was given %d changes, %d upserts", len(p.Changes), ups)
	}
	reader.catchUp(0)
	at14 := reader.cursor
	if s := reader.seqOf(at14); s != 14 {
		t.Fatalf("caught up at %d", s)
	}
	if n := w.write(ada, "/Team/dir/0.txt", "edited"); w.entryRow(n.ID).ChangeSeq != 15 {
		t.Fatalf("the edit took %d", w.entryRow(n.ID).ChangeSeq)
	}
	dir := w.entryRow(moved.ID)
	seq, ok, err := w.feed.CursorSeq(w.ctx, ada, dir, at14)
	if err != nil || !ok || seq != 14 {
		t.Fatalf("cursor 14 for the delete: %d %v %v", seq, ok, err)
	}
	_, err = w.files.DeleteEntry(w.ctx, ada, "/Team/dir", files.DeleteOptions{Cond: files.Cond{UnchangedSince: &seq, UnchangedIn: dir.StorageKey}})
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Status != 412 {
		t.Fatalf("a folder delete unchanged since 14: %v", err)
	}
	if r, ok := fe.Details.(files.Refused); !ok || r.Failed != files.FailedUnchangedSince {
		t.Fatalf("details %#v", fe.Details)
	}
}
