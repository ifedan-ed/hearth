package files

import "testing"

// TestTypeOf: the types Files gives by the extension, those the system
// tables lack among them (2026-11-28: Typst source came out as
// application/octet-stream, and the Copilot then found no text in it;
// 2026-12-07: settings files the same, so the viewer offered no Edit).
func TestTypeOf(t *testing.T) {
	for name, want := range map[string]string{
		"Document.typ": "text/x-typst", "Thesis.TYP": "text/x-typst", "notes.md": "text/markdown",
		"main.go": "text/x-go", "a.pdf": "application/pdf", "data.json": "application/json", "unknown.zzz9": "application/octet-stream",
		// Settings files (2026-12-07: an .ini offered only a download).
		"php.ini": "text/plain", "nginx.conf": "text/plain", "setup.cfg": "text/plain", "my.cnf": "text/plain",
		"app.properties": "text/plain", ".env": "text/plain", ".editorconfig": "text/plain", ".gitignore": "text/plain",
		".gitattributes": "text/plain", ".dockerignore": "text/plain", "Settings.INI": "text/plain",
	} {
		if got := TypeOf(name); got != want {
			t.Errorf("TypeOf(%q) = %q, want %q", name, got, want)
		}
	}
	if got := mimeOf("Folder.typ", true); got != "httpd/unix-directory" {
		t.Errorf("a folder named .typ is %q", got)
	}
}
