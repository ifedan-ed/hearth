package webread

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

const article = `<!doctype html><html><head><title>Ignored</title><meta property="og:title" content="Kidney stones in children">
<script>var secret = "SCRIPT";</script><style>.x{}</style></head><body>
<header><nav><a href="/">Home</a> <a href="/a">About</a></nav></header>
<aside>Related: MENU-SIDE</aside>
<article><h1>Kidney stones</h1><p>Stones form when urine holds more minerals than it can dissolve.</p>
<h2>Treatment</h2><ul><li>Fluids</li><li>Pain relief</li></ul>` + "<p>" + "Long enough text for an article. " + `</p></article>
<form><input name="q"><button>Search</button></form>
<footer>Copyright FOOTER</footer></body></html>`

// TestMain: the article's text with its outline, and nothing of the
// navigation, side bar, scripts, form or footer.
func TestMainContent(t *testing.T) {
	title, text := Main([]byte(article))
	if title != "Kidney stones in children" {
		t.Fatalf("title %q", title)
	}
	for _, want := range []string{"# Kidney stones", "Stones form when urine", "## Treatment", "- Fluids"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	for _, leak := range []string{"SCRIPT", "MENU-SIDE", "FOOTER", "About", "Search"} {
		if strings.Contains(text, leak) {
			t.Fatalf("%q in:\n%s", leak, text)
		}
	}
}

// TestHiddenText: what a visitor does not see is not read, whether the
// attribute has a value or none.
func TestHiddenText(t *testing.T) {
	_, text := Main([]byte(`<body><p>Shown</p><div hidden>SECRET</div><div hidden="until-found">SECRET</div></body>`))
	if text != "Shown" {
		t.Fatalf("text %q", text)
	}
}

// TestEncodings: a page is read in the encoding it names, in its header
// or its <meta>; one that names none and is UTF-8 stays as it is; and what
// comes out is always valid UTF-8.
func TestEncodings(t *testing.T) {
	far := "<p>" + strings.Repeat("plain words ", 200) + "</p>" // past where an encoding is looked for
	for name, c := range map[string]struct{ contentType, body, title, want string }{
		"header":     {"text/html; charset=windows-1252", "<title>Caf\xe9</title><p>d\xe9j\xe0 vu</p>", "Café", "déjà vu"},
		"meta":       {"text/html", "<meta charset=iso-8859-2><title>\xa3\xf3d\xbc</title><p>\xb3\xf3d\xbc</p>", "Łódź", "łódź"},
		"none named": {"text/html", "<title>Cafe</title>" + far + "<p>déjà vu</p>", "Cafe", "déjà vu"},
		"not valid":  {"text/html; charset=utf-8", "<title>Caf\xe9 menu</title><p>soup</p>", "", "soup"},
		"plain text": {"text/plain; charset=windows-1252", "d\xe9j\xe0 vu", "", "déjà vu"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", c.contentType)
				_, _ = w.Write([]byte(c.body))
			}))
			defer srv.Close()
			p, err := New(nil, true).Read(context.Background(), srv.URL)
			if err != nil || c.title != "" && p.Title != c.title || !strings.Contains(p.Text, c.want) || !utf8.ValidString(p.Title+p.Text) {
				t.Fatalf("page %+v %v", p, err)
			}
		})
	}
}

// TestRead: a page, text and a PDF are read; the address after a
// redirect is kept; other kinds, oversized pages and other schemes are
// refused; and with private addresses not allowed, this machine's
// server is never reached, even through a redirect from a "public" one.
func TestRead(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/page", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(article))
	})
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/page", http.StatusFound) })
	mux.HandleFunc("/plain", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("just   text\n\n\n\nmore")) })
	mux.HandleFunc("/doc.pdf", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte("%PDF-1.7 fake"))
	})
	mux.HandleFunc("/zip", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write([]byte("PK"))
	})
	mux.HandleFunc("/big", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(strings.Repeat("x", MaxBytes+10)))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	pdf := func(_ context.Context, data []byte) (string, error) { return "PDF TEXT " + string(data[:5]), nil }
	r := New(pdf, true)
	ctx := context.Background()
	p, err := r.Read(ctx, srv.URL+"/moved#frag")
	if err != nil || p.Kind != "html" || p.URL != srv.URL+"/page" || p.Title != "Kidney stones in children" || !strings.Contains(p.Text, "Stones form") {
		t.Fatalf("page %+v %v", p, err)
	}
	if p, err := r.Read(ctx, srv.URL+"/plain"); err != nil || p.Text != "just text\n\nmore" {
		t.Fatalf("text %+v %v", p, err)
	}
	if p, err := r.Read(ctx, srv.URL+"/doc.pdf"); err != nil || p.Kind != "pdf" || p.Text != "PDF TEXT %PDF-" {
		t.Fatalf("pdf %+v %v", p, err)
	}
	if _, err := r.Read(ctx, srv.URL+"/zip"); !errors.Is(err, ErrKind) {
		t.Fatalf("zip: %v", err)
	}
	if _, err := r.Read(ctx, srv.URL+"/big"); !errors.Is(err, ErrTooBig) {
		t.Fatalf("big: %v", err)
	}
	for _, bad := range []string{"file:///etc/passwd", "ftp://example.com/x", "gopher://x"} {
		if _, err := r.Read(ctx, bad); !errors.Is(err, ErrScheme) {
			t.Fatalf("%s: %v", bad, err)
		}
	}
	strict := New(pdf, false)
	for _, local := range []string{srv.URL + "/page", "http://127.0.0.1:1/", "http://[::1]:1/", "http://169.254.169.254/latest/meta-data/", "http://100.100.100.100/"} {
		if _, err := strict.Read(ctx, local); !errors.Is(err, ErrPrivate) {
			t.Fatalf("%s was not refused as private: %v", local, err)
		}
	}
}
