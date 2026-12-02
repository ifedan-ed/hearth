package pages

import (
	"context"
	"strings"
	"testing"

	"hearth/internal/copilot/tool"
	"hearth/internal/fault"
)

// memPages is tool.Pages in memory, for one chat.
type memPages struct{ kept []tool.Page }

func (m *memPages) Keep(_ context.Context, p tool.Page) (tool.Page, error) {
	p.ID, p.Key = int64(len(m.kept)+1), "key"+strings.Repeat("x", 10)
	m.kept = append(m.kept, p)
	return tool.Page{ID: p.ID, Key: p.Key, Title: p.Title, From: p.From}, nil
}

func (m *memPages) Delivered(context.Context, int64, int64, string) error { return nil }

func (m *memPages) Get(_ context.Context, id int64) (tool.Page, error) {
	if id < 1 || int(id) > len(m.kept) {
		return tool.Page{}, fault.New(404, "not_found", "no such page")
	}
	return m.kept[id-1], nil
}

func run(t *testing.T, tl *tool.Tool, pages tool.Pages, args tool.Args) (tool.Result, error) {
	t.Helper()
	return tl.Run(context.Background(), &tool.Call{Args: args, Pages: pages})
}

// TestMakeAndEditPage: a page is kept whole (a fragment made a document),
// shown by its key, and an edit is a new page beside the old; a page
// relying on the network is refused with the reason.
func TestMakeAndEditPage(t *testing.T) {
	ps := &memPages{}
	r, err := run(t, module{}.makePage(), ps, tool.Args{"title": "Capitals quiz", "html": "<p id=q>Paris?</p><script>q.onclick=()=>alert('Yes')</script>"})
	if err != nil {
		t.Fatal(err)
	}
	v := r.View.(View)
	// No Files here: the page stays in the chat, and says so.
	if v.ID != 1 || v.Title != "Capitals quiz" || v.File != 0 || !strings.Contains(r.Text, "edit_page with page 1") || !strings.Contains(r.Text, "stays in this chat") {
		t.Errorf("made: %+v %q", v, r.Text)
	}
	if doc := ps.kept[0].HTML; !strings.HasPrefix(doc, "<!doctype html>") || !strings.Contains(doc, "<title>Capitals quiz</title>") {
		t.Errorf("kept %q", doc)
	}

	r, err = run(t, module{}.editPage(), ps, tool.Args{"page": float64(1), "edits": []any{map[string]any{"find": "Paris?", "replace": "Rome?"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(ps.kept) != 2 || !strings.Contains(ps.kept[1].HTML, "Rome?") || !strings.Contains(ps.kept[0].HTML, "Paris?") || ps.kept[1].From != 1 {
		t.Errorf("edit: %+v", ps.kept)
	}
	if !strings.Contains(r.Text, "Changed page 1 into page 2") {
		t.Errorf("edit said %q", r.Text)
	}
	if _, err := run(t, module{}.editPage(), ps, tool.Args{"page": float64(2), "edits": []any{map[string]any{"find": "Rome?", "replace": "Rome?"}}}); err == nil {
		t.Error("an edit changing nothing was kept")
	}
	if _, err := run(t, module{}.editPage(), ps, tool.Args{"page": float64(9), "html": "<p>x</p>"}); err == nil {
		t.Error("another chat's page edited")
	}

	_, err = run(t, module{}.makePage(), ps, tool.Args{"title": "Chart", "html": `<script src="https://cdn.example/chart.js"></script>`})
	if msg, ok := tool.Refusal(err); !ok || !strings.Contains(msg, "inline") {
		t.Errorf("an outside script: %v", err)
	}
	if _, err := run(t, module{}.makePage(), nil, tool.Args{"title": "T", "html": "<p>x</p>"}); err == nil {
		t.Error("a page made with no chat")
	}
	if len(ps.kept) != 2 {
		t.Errorf("refused pages kept: %d", len(ps.kept))
	}
}
