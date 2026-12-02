package files

import (
	"strings"
	"testing"

	"hearth/internal/copilot/tool"
)

// TestAnyTextKindIsWritten: every kind of text file is written (the
// owner's report of 2026-12-02: an HTML quiz refused with "the path must
// name a .md or .txt file"), and only containers and media are refused,
// each naming the tool that makes it.
func TestAnyTextKindIsWritten(t *testing.T) {
	for _, name := range []string{"quiz.html", "Page.HTM", "style.css", "app.js", "main.py", "lib.rs", "data.csv", "data.json",
		"paper.tex", "doc.typ", "notes.md", "plain.txt", "Makefile", "Dockerfile", ".env.example", "drawing.svg", "config.yaml", "notebook.ipynb"} {
		if err := textKind(name); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
	}
	for _, name := range []string{"report.docx", "sheet.xlsx", "deck.pptx", "paper.pdf", "photo.jpg", "photo.PNG", "song.mp3",
		"clip.mp4", "files.zip", "font.woff2", "tool.exe", "book.epub"} {
		err := textKind(name)
		msg, ok := tool.Refusal(err)
		if !ok || !strings.Contains(msg, "write_document") {
			t.Errorf("%s: %v, want a refusal that names the tools to use", name, err)
		}
	}
}

// TestTextIsChecked: what is written must be text, of at most 2 MB, and
// an SVG is cleaned as every SVG Hearth writes is.
func TestTextIsChecked(t *testing.T) {
	if _, _, err := asText("a.txt", "bad \xff byte"); err == nil {
		t.Error("invalid UTF-8 written")
	}
	if _, _, err := asText("a.txt", "a\x00b"); err == nil {
		t.Error("a NUL written")
	}
	if _, _, err := asText("a.txt", strings.Repeat("x", maxText+1)); err == nil {
		t.Error("more than 2 MB written")
	}
	html := "<!doctype html><script>alert(1)</script><p>Quiz</p>"
	if got, _, err := asText("quiz.html", html); err != nil || got != html {
		t.Errorf("an HTML page changed or refused: %q %v", got, err)
	}
	got, rep, err := asText("d.svg", `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script><circle r="4"/></svg>`)
	if err != nil || strings.Contains(got, "script") || !strings.Contains(got, "circle") || !rep.Changed() {
		t.Errorf("SVG not cleaned: %q %v %v", got, rep, err)
	}
}
