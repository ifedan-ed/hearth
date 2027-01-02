package htmlpage

import (
	"strings"
	"testing"
)

// TestCheck: a self-contained page passes; one relying on what the
// sandbox blocks (outside scripts, styles, pictures, the network,
// storage) is refused, naming what would not work.
func TestCheck(t *testing.T) {
	ok := `<style>body{font:16px system-ui}</style><div id=q></div><script>let s=0;document.getElementById('q').textContent='Q1'</script>` +
		`<img src="data:image/png;base64,AAAA"><a href="https://example.org">More</a>`
	if err := Check(ok); err != nil {
		t.Fatalf("a self-contained page refused: %v", err)
	}
	for html, want := range map[string]string{
		`<script src="https://cdn.example/chart.js"></script>`:   "<script src>",
		`<script src="app.js"></script>`:                         "<script src>",
		`<link rel=stylesheet href="https://fonts.example/css">`: "<link href>",
		`<img src="https://example.org/a.png">`:                  "picture",
		`<style>@import "x.css";</style>`:                        "@import",
		`<script>fetch('/api/v1/files')</script>`:                "network",
		`<script>localStorage.setItem('a',1)</script>`:           "storage",
		`<iframe src="/files"></iframe>`:                         "frame",
		``:                                                       "empty",
		strings.Repeat("x", MaxSize+1):                           "larger",
	} {
		err := Check(html)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.60q: %v, want %q", html, err, want)
		}
	}
}

// TestDocument: a fragment becomes a whole page with its title, encoding
// and phone viewport; a whole document gains only what it lacks.
func TestDocument(t *testing.T) {
	d := Document("A <quiz>", "<p>Hi</p>")
	for _, want := range []string{"<!doctype html>", `<meta charset="utf-8">`, `name="viewport"`, "<title>A &lt;quiz&gt;</title>", "<p>Hi</p>"} {
		if !strings.Contains(d, want) {
			t.Errorf("fragment's document lacks %q: %s", want, d)
		}
	}
	whole := `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>T</title></head><body>x</body></html>`
	d = Document("T", whole)
	if strings.Count(d, "charset") != 1 || strings.Count(d, "viewport") != 1 || !strings.HasPrefix(d, "<!DOCTYPE html><html lang=\"en\"><head><meta name=\"viewport\"") {
		t.Errorf("whole document: %s", d)
	}
	done := `<html><head><meta charset=utf-8><meta name="viewport" content="width=device-width"></head><body></body></html>`
	if Document("T", done) != done {
		t.Error("a complete document was changed")
	}
	nohead := `<html><body>x</body></html>`
	if d := Document("T", nohead); !strings.HasPrefix(d, `<html><head><meta charset="utf-8"><meta name="viewport"`) {
		t.Errorf("no head: %s", d)
	}
	if !Is("Quiz.HTML") || !Is("a.htm") || Is("a.md") {
		t.Error("Is")
	}
}

// TestPolicy: the policy that keeps a page from acting as the person:
// sandboxed without allow-same-origin (an opaque origin, no cookies),
// no network of any kind, never framed by another site.
func TestPolicy(t *testing.T) {
	for _, want := range []string{"sandbox allow-scripts", "connect-src 'none'", "form-action 'none'", "frame-ancestors 'self'", "img-src data: blob:;"} {
		if !strings.Contains(Policy, want) {
			t.Errorf("policy lacks %q", want)
		}
	}
	for _, never := range []string{"allow-same-origin", "allow-top-navigation", "allow-popups", "'self' 'unsafe", "connect-src 'self'"} {
		if strings.Contains(Policy, never) {
			t.Errorf("policy has %q", never)
		}
	}
}

// TestAlone: a title is text in the document around a page, whatever it
// holds: it adds nothing to the frame.
func TestAlone(t *testing.T) {
	doc := Alone(`A "quiz" sandbox="allow-same-origin"><b>`, "/api/v1/copilot/pages/k")
	if strings.Contains(doc, `sandbox="allow-same-origin"`) || strings.Contains(doc, "<b>") || strings.Count(doc, `sandbox="`) != 1 {
		t.Fatal(doc)
	}
}
