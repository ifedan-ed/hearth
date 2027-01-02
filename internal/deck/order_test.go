package deck

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestPlace(t *testing.T) {
	list := []slot{{1, 1024}, {2, 2048}, {3, 3072}}
	cases := []struct {
		after    int64
		pos      float64
		ok, full bool
	}{
		{0, 0, true, false},
		{1, 1536, true, false},
		{3, 4096, true, false},
		{9, 0, false, false},
	}
	for _, c := range cases {
		pos, ok, full := place(list, c.after)
		if pos != c.pos || ok != c.ok || full != c.full {
			t.Errorf("after %d: %v %v %v", c.after, pos, ok, full)
		}
	}
	if pos, ok, _ := place(nil, 0); pos != step || !ok {
		t.Errorf("empty: %v", pos)
	}
	// A gap halved until it is too small asks for renumbering.
	a, b := 1024.0, 2048.0
	for i := 0; i < 200; i++ {
		pos, _, full := place([]slot{{1, a}, {2, b}}, 1)
		if full {
			if i < 30 {
				t.Fatalf("full after only %d halvings", i)
			}
			return
		}
		b = pos
	}
	t.Fatal("never full")
}

func TestMentionNames(t *testing.T) {
	got := mentionNames("Ask @bea and @Bea, (@carl.) mail a@b.c too")
	want := []string{"bea", "carl"}
	if !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
	// Inside Markdown's marks, and never out of an address.
	got = mentionNames("**@bea** [@carl](https://x.org/@dan) _@eve_ ~~@fay~~")
	if want := []string{"bea", "carl", "eve_", "eve", "fay"}; !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
}

// TestReadsDeckExport reads a real export (Deck 1.19.2,
// `occ deck:export admin`): boards and stacks as
// objects keyed by id, the owner as an object, times as Deck writes them.
func TestReadsDeckExport(t *testing.T) {
	raw, err := os.ReadFile("testdata/deck-export-1.19.json")
	if err != nil {
		t.Fatal(err)
	}
	var f DeckFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if f.Version != "1.19.2" || len(f.Boards) != 2 || f.Boards[1].Title != "Garden plan" {
		t.Fatalf("%+v", f)
	}
	g := f.Boards[1]
	if g.Owner.UID != "admin" || len(g.Stacks) != 3 || g.Stacks[0].Title != "To do" || len(g.ACL) != 1 || g.ACL[0].Participant.UID != "bea" {
		t.Fatalf("%+v", g)
	}
	c := g.Stacks[0].Cards[0]
	if c.Title != "Order seeds" || parseDeckTime(c.Duedate).Format("2006-01-02T15:04") != "2026-12-01T10:00" || len(c.Comments) != 1 || c.AssignedUsers[0].Participant.UID != "bea" {
		t.Fatalf("%+v", c)
	}
	// The older form: lists, and the owner as a bare id.
	var old DeckFile
	if err := json.Unmarshal([]byte(`{"version":"1.2","boards":[{"title":"B","owner":"ann","stacks":[{"title":"S","cards":[]}]}]}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.Boards[0].Owner.UID != "ann" || old.Boards[0].Stacks[0].Title != "S" {
		t.Fatalf("%+v", old)
	}
}

// TestFolderName: a board's files go into a folder Files takes, whatever
// the board is called.
func TestFolderName(t *testing.T) {
	for title, want := range map[string]string{"Plans": "Plans", "a/b\\c": "a-b-c", "..": "Board", ".": "Board",
		strings.Repeat("\u6f22", 100): strings.Repeat("\u6f22", 83)} {
		if got := folderName(title); got != want {
			t.Errorf("%q: %q", title, got)
		}
	}
}
