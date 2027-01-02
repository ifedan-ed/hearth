// Package webread fetches web pages for the Copilot and turns them into
// text a model reads (docs/copilot-v2.md, C2, "Web"): an HTML page's
// main content (its article, or its body without navigation, headers,
// footers, side bars, forms and scripts), a PDF's text, or plain text.
//
// Pages are named by a model, which a page or a mail it read can steer,
// so every fetch is held to the open internet: each connection's address
// is checked as it is dialled (netguard.InternetDialer: private,
// loopback, link-local, the private network's shared space and the rest are
// refused, a redirect's target and a DNS name that changes its answer
// included). No cookies are kept or sent, at most five redirects are
// followed, only http and https, at most 2 MB a page in 20 seconds.
package webread

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/net/html/charset"

	"hearth/internal/netguard"
)

// Limits of one fetch.
const (
	MaxBytes  = 2 << 20
	Timeout   = 20 * time.Second
	redirects = 5
)

// PDF reads a PDF's text (internal/extract, through the PDF engine).
type PDF func(ctx context.Context, data []byte) (string, error)

// Reader fetches pages.
type Reader struct {
	client *http.Client
	pdf    PDF
}

// Page is one page read.
type Page struct {
	// URL is where it was read (after redirects).
	URL   string
	Title string
	Text  string
	// Kind is "html", "pdf" or "text".
	Kind string
}

// Refusals a model is told.
var (
	ErrScheme  = errors.New("only http and https pages are read")
	ErrPrivate = errors.New("that address is not on the open internet")
	ErrKind    = errors.New("that is not a page, a PDF or text")
	ErrTooBig  = fmt.Errorf("the page is larger than %d MB", MaxBytes>>20)
)

// New is a reader; allowPrivate lets tests on one machine read local
// servers (never set on a deployment).
func New(pdf PDF, allowPrivate bool) *Reader {
	tr := &http.Transport{
		DialContext:           netguard.InternetDialer(5*time.Second, allowPrivate).DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       30 * time.Second,
		// No proxy: a proxy would make the dialled address the proxy's.
	}
	return &Reader{pdf: pdf, client: &http.Client{
		Transport: tr,
		Timeout:   Timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= redirects {
				return fmt.Errorf("more than %d redirects", redirects)
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return ErrScheme
			}
			return nil
		},
	}}
}

// Read fetches one page and returns its text.
func (r *Reader) Read(ctx context.Context, raw string) (Page, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return Page{}, fmt.Errorf("not an address: %q", raw)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return Page{}, ErrScheme
	}
	if u.Host == "" {
		return Page{}, fmt.Errorf("not an address: %q", raw)
	}
	if u.User != nil {
		return Page{}, errors.New("addresses with a user name or password are not read")
	}
	u.Fragment = ""
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Page{}, err
	}
	req.Header.Set("User-Agent", "Hearth-Copilot/1 (+reads a page a person asked about)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/pdf,text/plain;q=0.9,*/*;q=0.1")
	res, err := r.client.Do(req)
	if err != nil {
		if errors.Is(err, netguard.ErrPrivate) {
			return Page{}, ErrPrivate
		}
		if errors.Is(err, ErrScheme) {
			return Page{}, ErrScheme
		}
		return Page{}, fmt.Errorf("could not fetch it: %s", short(err))
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		return Page{}, fmt.Errorf("the site answered %d %s", res.StatusCode, http.StatusText(res.StatusCode))
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, MaxBytes+1))
	if err != nil {
		return Page{}, fmt.Errorf("could not read it: %s", short(err))
	}
	if len(body) > MaxBytes {
		return Page{}, ErrTooBig
	}
	p := Page{URL: res.Request.URL.String()}
	contentType := res.Header.Get("Content-Type")
	ct, _, _ := mime.ParseMediaType(contentType)
	switch {
	case ct == "application/pdf" || ct == "" && bytes.HasPrefix(body, []byte("%PDF-")):
		if r.pdf == nil {
			return Page{}, ErrKind
		}
		text, err := r.pdf(ctx, body)
		if err != nil {
			return Page{}, fmt.Errorf("the PDF could not be read: %s", short(err))
		}
		p.Kind, p.Text = "pdf", tidy(text)
	case ct == "text/html" || ct == "application/xhtml+xml" || ct == "" && looksHTML(body):
		p.Kind = "html"
		p.Title, p.Text = Main(toUTF8(body, contentType))
	case strings.HasPrefix(ct, "text/") || ct == "application/json":
		p.Kind, p.Text = "text", tidy(string(toUTF8(body, contentType)))
	default:
		return Page{}, ErrKind
	}
	if p.Title == "" {
		p.Title = strings.ToValidUTF8(u.Host+u.Path, "")
	}
	return p, nil
}

// toUTF8 is a page's bytes as valid UTF-8, read in the encoding its
// Content-Type, its byte order mark or its <meta> names. Windows-1252 is
// what a browser takes when nothing is named, so a page that is valid
// UTF-8 as it stands is left alone then.
func toUTF8(body []byte, contentType string) []byte {
	enc, name, _ := charset.DetermineEncoding(body, contentType)
	if name != "windows-1252" || !utf8.Valid(body) {
		if out, err := enc.NewDecoder().Bytes(body); err == nil {
			body = out
		}
	}
	return bytes.ToValidUTF8(body, nil)
}

// short is an error without the address repeated (the model has it).
func short(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "it took too long"
	}
	return err.Error()
}

func looksHTML(b []byte) bool {
	head := strings.ToLower(string(b[:min(len(b), 512)]))
	return strings.Contains(head, "<html") || strings.Contains(head, "<!doctype html")
}

// skipped are elements whose text is never the page's content.
var skipped = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Template: true, atom.Svg: true, atom.Nav: true,
	atom.Header: true, atom.Footer: true, atom.Aside: true, atom.Form: true, atom.Button: true, atom.Select: true,
	atom.Iframe: true, atom.Object: true, atom.Head: true, atom.Dialog: true,
}

// blocks start a new line.
var blocks = map[atom.Atom]bool{
	atom.P: true, atom.Div: true, atom.Br: true, atom.Li: true, atom.Tr: true, atom.H1: true, atom.H2: true, atom.H3: true,
	atom.H4: true, atom.H5: true, atom.H6: true, atom.Section: true, atom.Article: true, atom.Table: true, atom.Pre: true,
	atom.Blockquote: true, atom.Dt: true, atom.Dd: true, atom.Figcaption: true, atom.Ul: true, atom.Ol: true,
}

// Main is an HTML page's title and main text: the longest <article>, or
// <main>, when it holds a fair share of the page's text; otherwise the
// body less navigation, headers, footers, side bars, forms and scripts.
// Headings keep a "#" mark so the model sees the page's outline.
func Main(body []byte) (title, text string) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return "", ""
	}
	var bodyNode, mainNode *html.Node
	var articles []*html.Node
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.DataAtom {
			case atom.Title:
				if title == "" && n.FirstChild != nil {
					title = strings.Join(strings.Fields(n.FirstChild.Data), " ")
				}
			case atom.Meta:
				if attr(n, "property") == "og:title" && attr(n, "content") != "" {
					title = strings.Join(strings.Fields(attr(n, "content")), " ")
				}
			case atom.Body:
				bodyNode = n
			case atom.Main:
				if mainNode == nil {
					mainNode = n
				}
			case atom.Article:
				articles = append(articles, n)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if bodyNode == nil {
		bodyNode = doc
	}
	all := textOf(bodyNode)
	best := ""
	for _, a := range articles {
		if t := textOf(a); len(t) > len(best) {
			best = t
		}
	}
	if best == "" && mainNode != nil {
		best = textOf(mainNode)
	}
	// An article that is a small part of the page is a teaser among
	// others; the page as a whole is then the content.
	if len(best) >= 500 || len(all) > 0 && len(best)*3 >= len(all) {
		return title, best
	}
	return title, all
}

// textOf is the visible text under n, skipped elements left out.
func textOf(n *html.Node) string {
	var b strings.Builder
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		switch n.Type {
		case html.TextNode:
			b.WriteString(n.Data)
			return
		case html.ElementNode:
			if skipped[n.DataAtom] || has(n, "hidden") || attr(n, "aria-hidden") == "true" {
				return
			}
			if blocks[n.DataAtom] {
				b.WriteByte('\n')
			}
			switch n.DataAtom {
			case atom.H1:
				b.WriteString("# ")
			case atom.H2:
				b.WriteString("## ")
			case atom.H3:
				b.WriteString("### ")
			case atom.Td, atom.Th:
				b.WriteByte('\t')
			case atom.Li:
				b.WriteString("- ")
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if n.Type == html.ElementNode && blocks[n.DataAtom] {
			b.WriteByte('\n')
		}
	}
	walk(n)
	return tidy(b.String())
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// has says whether the attribute is there, whatever its value ("hidden"
// has none).
func has(n *html.Node, key string) bool {
	return slices.ContainsFunc(n.Attr, func(a html.Attribute) bool { return a.Key == key })
}

// tidy collapses spaces within lines and runs of empty lines.
func tidy(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var out []string
	empty := false
	for _, l := range lines {
		l = strings.Join(strings.Fields(l), " ")
		if l == "" {
			if !empty && len(out) > 0 {
				out = append(out, "")
			}
			empty = true
			continue
		}
		empty = false
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
