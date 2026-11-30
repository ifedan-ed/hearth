package figures

import (
	"errors"
	"strings"
	"testing"
)

// A figure is drawn in a host's colours, untitled, with its size; a
// mistake is refused with the type's fields so the model can correct it;
// a type left out is refused by name.
func TestDraw(t *testing.T) {
	p := Palette{Background: "#0f1b33", Text: "#f1f5f9", Accent: "#7db3ff"}
	d, err := Draw([]byte(`{"type":"line_chart","title":"Visits","alt":"Visits rose.","spec":{"x_axis":{"label":"Month"},"series":[{"label":"Visits","points":[[1,3],[2,5],[3,8]]}]}}`), p)
	if err != nil {
		t.Fatal(err)
	}
	if d.Width <= 0 || d.Height <= 0 || !strings.HasPrefix(d.SVG, "<svg") || d.Alt != "Visits rose." {
		t.Fatalf("drawn %v x %v, alt %q, %.60s", d.Width, d.Height, d.Alt, d.SVG)
	}
	if strings.Contains(d.SVG, ">Visits</text>") && strings.Count(d.SVG, ">Visits<") > 1 {
		t.Error("the title is drawn")
	}
	if !strings.Contains(strings.ToLower(d.SVG), "#0f1b33") {
		t.Error("not drawn on the host's background")
	}
	_, err = Draw([]byte(`{"type":"line_chart","title":"Visits","alt":"x","spec":{}}`), p)
	var r *Refusal
	if !errors.As(err, &r) || !strings.Contains(r.Message, "Expected for line_chart") {
		t.Errorf("a mistake: %v", err)
	}
	if _, err := Draw([]byte(`{"type":"mermaid","title":"x","alt":"x","spec":{}}`), p); err == nil || !strings.Contains(err.Error(), "not drawn here") {
		t.Errorf("mermaid: %v", err)
	}
}
