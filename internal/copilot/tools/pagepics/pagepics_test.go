package pagepics

import (
	"testing"

	filesvc "hearth/internal/files"
	"hearth/internal/preview"
)

// TestShow: each page's pictures are named under it with their captions,
// and referenced by file, page and number; nothing prepared shows
// nothing.
func TestShow(t *testing.T) {
	p := &Prepared{file: filesvc.Node{ID: 7}, figs: map[int][]preview.PageFigure{
		1: {{Caption: "Figure 1 The delta."}, {}},
		3: {{Caption: "Fig. 3 Rain."}},
	}}
	lines, refs := p.Show(1)
	if lines != "(Picture 1 on page 1, captioned Figure 1 The delta.: shown after these results)\n(Picture 2 on page 1: shown after these results)" {
		t.Fatalf("lines %q", lines)
	}
	if l, r := p.Show(2); l != "" || len(r) != 0 {
		t.Fatal("a page without pictures named some")
	}
	if len(refs) != 2 || refs[1].File != 7 || refs[1].Page != 1 || refs[1].N != 2 {
		t.Fatalf("refs %+v", refs)
	}
	var none *Prepared
	if l, r := none.Show(1); l != "" || len(r) != 0 || none.Missing() != nil {
		t.Fatal("nothing prepared, something shown")
	}
}
