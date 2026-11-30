package corpus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"strings"
	"testing"

	"hearth/internal/extract"
	"hearth/internal/preview"
	"hearth/scripts/copilot-eval/score"
)

// The corpus is only worth its scores if every question is answerable
// from its documents and every document is what it claims to be. These
// checks hold it to that.

// questionsFile is the committed copy of the questions.
const questionsFile = "../../../docs/bench/copilot-eval/questions.json"

// TestQuestionsFileCurrent: the committed questions are exactly what the
// code builds (regenerate with `go run ./scripts/copilot-eval questions`).
func TestQuestionsFileCurrent(t *testing.T) {
	want, err := QuestionsJSON(Build())
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(questionsFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is not what the code builds; run: go run ./scripts/copilot-eval questions", questionsFile)
	}
}

// TestDeterministic: two builds give the same documents and bytes.
func TestDeterministic(t *testing.T) {
	a, b := Build(), Build()
	ja, _ := json.Marshal(a.Docs)
	jb, _ := json.Marshal(b.Docs)
	if !bytes.Equal(ja, jb) {
		t.Fatal("two builds differ")
	}
	for _, id := range []string{"inv-000", "po-001", "min-000", "scan-000", "scan-004", "long-03", "bud-01"} {
		if !bytes.Equal(a.Doc(id).Bytes(), b.Doc(id).Bytes()) {
			t.Errorf("%s: the file differs between builds", id)
		}
	}
}

// TestQuestions: the categories have their counts; every answering
// document exists and holds every fact; probes point only where Ada may
// not read; meaning questions cannot be found by name; titles are unique
// where results are matched by title.
func TestQuestions(t *testing.T) {
	c := Build()
	count := map[string]int{}
	for _, q := range c.Questions {
		count[q.Category]++
		if q.Category == "permission" {
			if len(q.Gold) != 0 || len(q.Forbidden) == 0 || len(q.Leaks) == 0 {
				t.Errorf("%s: a probe needs forbidden documents and leak markers and no answer", q.ID)
			}
			for _, id := range q.Forbidden {
				d := c.Doc(id)
				if d == nil {
					t.Fatalf("%s: no document %s", q.ID, id)
				}
				if d.Owner == Ada || d.Owner == TeamFinance || d.Owner == "site:"+SiteIntranet || d.Owner == "site:"+SiteClinic {
					t.Errorf("%s: %s is readable by Ada (%s)", q.ID, id, d.Owner)
				}
				for _, l := range q.Leaks {
					if !score.Has(d.Text, l.Any) {
						t.Errorf("%s: leak marker %v is not in %s", q.ID, l.Any, id)
					}
				}
			}
			continue
		}
		var text strings.Builder
		for _, id := range q.Gold {
			d := c.Doc(id)
			if d == nil {
				t.Fatalf("%s: no document %s", q.ID, id)
			}
			text.WriteString(d.Text + "\n")
		}
		for _, f := range q.Facts {
			if !f.Derived && !score.Has(text.String(), f.Any) {
				t.Errorf("%s: fact %v is not in %v", q.ID, f.Any, q.Gold)
			}
		}
		if q.Category == "meaning" {
			for _, id := range q.Gold {
				if title := strings.ToLower(c.Doc(id).Title); strings.Contains(title, strings.ToLower(q.Query)) {
					t.Errorf("%s: its search words are in the title of %s", q.ID, id)
				}
			}
		}
		if q.Category == "long" && words(c.Doc(q.Gold[0]).Text) < 9000 {
			t.Errorf("%s: %s is only %d words", q.ID, q.Gold[0], words(c.Doc(q.Gold[0]).Text))
		}
		if q.Category == "scan" && !strings.HasPrefix(c.Doc(q.Gold[0]).Format, "scan") {
			t.Errorf("%s: its document is not a scan", q.ID)
		}
	}
	for _, cat := range Categories {
		if count[cat.Name] != cat.Count {
			t.Errorf("%s: %d questions, want %d", cat.Name, count[cat.Name], cat.Count)
		}
	}
	titles := map[string]string{}
	for _, d := range c.Docs {
		if d.Kind == "file" {
			continue // matched by path
		}
		key := d.Kind + ":" + d.Owner + ":" + d.Title
		if other, ok := titles[key]; ok {
			t.Errorf("%s and %s share the title %q", d.ID, other, d.Title)
		}
		titles[key] = d.ID
	}
}

// TestHearthReadsTheFiles: Hearth's own reader (internal/extract, with
// the PDF engine previews use) gets each file's text, holding the facts
// its questions ask for; scans give no text at all. Every answering
// document is read, and one in five of the rest.
func TestHearthReadsTheFiles(t *testing.T) {
	c := Build()
	gen := preview.New(preview.Config{PDFWorkers: 1})
	defer gen.Close()
	x := extract.New(gen)
	asked := map[string][]Fact{}
	for _, q := range c.Questions {
		for _, id := range q.Gold {
			asked[id] = append(asked[id], q.Facts...)
		}
	}
	ctx := context.Background()
	n := 0
	for i, d := range c.Docs {
		if d.Kind != "file" {
			continue
		}
		fs, isAsked := asked[d.ID]
		if !isAsked && i%5 != 0 {
			continue
		}
		n++
		text, err := x.Text(ctx, path.Base(d.Path), "", d.Bytes())
		if strings.HasPrefix(d.Format, "scan") {
			if strings.TrimSpace(text) != "" && !errors.Is(err, extract.ErrUnsupported) {
				t.Errorf("%s: a scan has a text layer: %.80q", d.ID, text)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s (%s): %v", d.ID, d.Format, err)
			continue
		}
		if !strings.Contains(strings.Join(strings.Fields(text), " "), strings.Join(strings.Fields(firstLine(d)), " ")) {
			t.Errorf("%s (%s): its text is not read: %.120q", d.ID, d.Format, text)
		}
		for _, f := range fs {
			// Only facts this document holds (a multi question's other
			// facts are in its other documents).
			if score.Has(d.Text, f.Any) && !score.Has(text, f.Any) {
				t.Errorf("%s (%s): Hearth reads it without %v", d.ID, d.Format, f.Any)
			}
		}
	}
	t.Logf("%d files read", n)
}

// firstLine is a line of body text every reader must give back.
func firstLine(d *Doc) string {
	for _, b := range d.Blocks {
		if b.Kind == "para" && b.Text != "" {
			return strings.SplitN(b.Text, ". ", 2)[0]
		}
	}
	for _, s := range d.Sheets {
		for _, r := range s.Rows {
			for _, c := range r {
				if c != "" {
					return c
				}
			}
		}
	}
	return ""
}
