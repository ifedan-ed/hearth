package files

import "testing"

// TestNoText: only a PDF with no text is called a scan; any other file
// with none is empty (2026-11-28: a new, empty Word document was called
// "a scan or a picture without a text layer").
func TestNoText(t *testing.T) {
	for name, want := range map[string]string{
		"Document.docx": "(the file is empty: it has no text)",
		"Notes.typ":     "(the file is empty: it has no text)",
		"Scan.PDF":      "(no text: the pages are scans or pictures without a text layer)",
	} {
		if got := noText(name); got != want {
			t.Errorf("noText(%q) = %q, want %q", name, got, want)
		}
	}
}
