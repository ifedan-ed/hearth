package linkfetch

import (
	"bytes"
	"context"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/net/html/charset"
)

// A link's preview: what a page says of itself in its head, and its one
// small picture, for the card Talk shows over the composer. Stricter than
// a download, because nobody pressed anything but the keys of an address:
// https on its own port only, at the first address and at every redirect;
// three redirects; little of the page and a small picture; a few seconds
// for all of it. The rules are the phone apps' (their core/crates/talk
// preview.rs), so a card is the same whoever sends it.
const (
	previewTime      = 8 * time.Second
	previewRedirects = 3
	// previewPage is the most of a page read: its head is near the start,
	// and a longer page is read no further, never refused.
	previewPage = 512 << 10
	// PreviewPicture is the largest picture taken; a larger one is left
	// out and the card goes without.
	PreviewPicture = 1 << 20
	previewTitle   = 200
	previewText    = 300
)

// Preview is a page in a few words.
type Preview struct {
	Title, Text, Site string
	// Picture is the page's own, Mime its type as its bytes say (PNG,
	// JPEG, GIF or WebP); nil when it has none that could be taken.
	Picture []byte
	Mime    string
}

// PreviewOf reads the page at raw. A page with nothing to show (no title
// and no description) is ErrNotPage; no error here carries the address.
func (f *Fetcher) PreviewOf(ctx context.Context, raw string) (Preview, error) {
	ctx, cancel := context.WithTimeout(ctx, previewTime)
	defer cancel()
	u, err := f.Check(raw)
	if err != nil {
		return Preview{}, err
	}
	at, ct, body, err := f.little(ctx, u, previewPage)
	if err != nil {
		return Preview{}, err
	}
	if t, _, _ := mime.ParseMediaType(ct); t != "text/html" && t != "application/xhtml+xml" {
		return Preview{}, ErrNotPage
	}
	p, picture := readHead(body, ct, at)
	if p.Title == "" && p.Text == "" {
		return Preview{}, ErrNotPage
	}
	if p.Site == "" {
		p.Site = at.Hostname()
	}
	if picture != nil {
		// The card goes without a picture that cannot be had.
		if _, _, b, err := f.little(ctx, picture, PreviewPicture+1); err == nil && len(b) <= PreviewPicture {
			switch t := http.DetectContentType(b); t {
			case "image/png", "image/jpeg", "image/gif", "image/webp":
				p.Picture, p.Mime = b, t
			}
		}
	}
	return p, nil
}

// strict judges an address of a preview beyond checkURL: https on its
// standard port. (Tests on one machine have neither; see New.)
func (f *Fetcher) strict(u *url.URL) error {
	if f.lax {
		return nil
	}
	if !strings.EqualFold(u.Scheme, "https") || u.Port() != "" && u.Port() != "443" {
		return ErrScheme
	}
	return nil
}

// little reads at most max bytes of what is at u, in a session of its own:
// no cookie of the page goes with the request for its picture.
func (f *Fetcher) little(ctx context.Context, u *url.URL, max int64) (at *url.URL, ct string, body []byte, err error) {
	if err := f.checkURL(u); err != nil {
		return nil, "", nil, err
	}
	if err := f.strict(u); err != nil {
		return nil, "", nil, err
	}
	sess, err := f.session()
	if err != nil {
		return nil, "", nil, err
	}
	follow := sess.client.CheckRedirect
	sess.client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > previewRedirects {
			return ErrRedirects
		}
		if err := f.strict(req.URL); err != nil {
			return err
		}
		return follow(req, via)
	}
	clean := *u
	clean.Fragment = ""
	res, err := sess.do(ctx, clean.String(), nil)
	if err != nil {
		return nil, "", nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, "", nil, errStatus(res.StatusCode)
	}
	var r io.Reader = res.Body
	if strings.EqualFold(strings.TrimSpace(res.Header.Get("Content-Encoding")), "gzip") {
		r = &gunzip{src: res.Body}
	}
	b, err := io.ReadAll(io.LimitReader(r, max))
	if err != nil {
		return nil, "", nil, ErrBroken
	}
	return res.Request.URL, res.Header.Get("Content-Type"), b, nil
}

// readHead reads a page's head: Open Graph's properties first, else its
// title and description; the picture's address made absolute.
func readHead(body []byte, ct string, at *url.URL) (Preview, *url.URL) {
	r, err := charset.NewReader(bytes.NewReader(body), ct)
	if err != nil {
		return Preview{}, nil
	}
	var p Preview
	var title, text string
	var picture *url.URL
	first := func(to *string, v string, max int) {
		if *to == "" {
			*to = clip(v, max)
		}
	}
	z := html.NewTokenizer(r)
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		tok := z.Token()
		if tok.DataAtom == atom.Body && tt == html.StartTagToken || tok.DataAtom == atom.Head && tt == html.EndTagToken {
			break
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		switch tok.DataAtom {
		case atom.Title:
			if z.Next() == html.TextToken {
				first(&title, z.Token().Data, previewTitle)
			}
		case atom.Meta:
			var key, content string
			for _, a := range tok.Attr {
				switch a.Key {
				case "property":
					key = strings.ToLower(a.Val)
				case "name":
					if key == "" {
						key = strings.ToLower(a.Val)
					}
				case "content":
					content = a.Val
				}
			}
			switch key {
			case "og:title":
				first(&p.Title, content, previewTitle)
			case "og:description":
				first(&p.Text, content, previewText)
			case "og:site_name":
				first(&p.Site, content, previewTitle)
			case "description":
				first(&text, content, previewText)
			case "og:image", "og:image:secure_url":
				if u, err := at.Parse(strings.TrimSpace(content)); picture == nil && content != "" && err == nil {
					picture = u
				}
			}
		}
	}
	first(&p.Title, title, previewTitle)
	first(&p.Text, text, previewText)
	return p, picture
}

// clip is s on one line, at most max characters.
func clip(s string, max int) string {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max-1]) + "…"
}
