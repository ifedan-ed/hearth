package doc_test

import (
	"testing"

	"hearth/internal/notes/doc"
	"hearth/scripts/notes-gen/gen"
)

// BenchmarkSave5000 is the source-preserving save of a 5,000-block page
// with one paragraph changed (B6: under 40 ms), for profiles.
func BenchmarkSave5000(b *testing.B) {
	p := gen.Generate(gen.Spec{Seed: 1, LongBlocks: []int{5000}}).Notebooks[0].Sections[0].Pages[0]
	f := doc.Read(p.Content)
	var edits []*doc.Node
	for i := range 20 {
		d := viaJSON(b, f.Doc)
		for _, c := range d.Content {
			if c.Type == "paragraph" {
				c.Content = []*doc.Node{{Type: "text", Text: "edit " + string(rune('a'+i))}}
				break
			}
		}
		edits = append(edits, d)
	}
	i := 0
	for b.Loop() {
		i++
		f.Save(edits[i%20], doc.SaveOptions{})
	}
}
