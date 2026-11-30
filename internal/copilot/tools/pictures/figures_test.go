package pictures

import (
	"strings"
	"testing"
)

// TestFigureDeclarationIsShort: draw_figure's description stays a few
// lines (it rides on every later turn of a chat that loaded figures), and
// every type's rules are in its guide instead, none of them naming the
// kinds left out (Mermaid, HTML).
func TestFigureDeclarationIsShort(t *testing.T) {
	if n := len(figureDescription); n > 600 {
		t.Fatalf("draw_figure's description is %d characters; at most 600", n)
	}
	if len(figureTypes) < 15 {
		t.Fatalf("only %d figure types", len(figureTypes))
	}
	for _, k := range figureTypes {
		g := guide(k)
		if !strings.Contains(g, "Example:") || !strings.Contains(g, "spec fields:") || !strings.Contains(g, "Rules for every figure:") {
			t.Errorf("%s: the guide lacks its fields, example or rules:\n%s", k, g)
		}
		low := strings.ToLower(g)
		if strings.Contains(low, "mermaid") || strings.Contains(low, "html") {
			t.Errorf("%s: the guide names a kind left out:\n%s", k, g)
		}
	}
	for _, k := range leftOut {
		if guide(k) != "" {
			t.Errorf("a guide for %s", k)
		}
	}
	low := strings.ToLower(figureDescription + figureParams)
	if strings.Contains(low, "mermaid") || strings.Contains(low, "html") {
		t.Fatal("the declaration names a kind left out")
	}
}
