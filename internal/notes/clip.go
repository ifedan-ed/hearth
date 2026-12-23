package notes

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"golang.org/x/net/html/charset"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/netguard"
	"hearth/internal/notes/convert"
	"hearth/internal/notes/doc"
)

// The web clipper: a bookmarklet (Settings, Notes) sends the page's
// address, title and either the selection or the whole page's HTML to
// /notes/clip in a new Hearth tab, in the address's fragment (never to the
// server of the page clipped, and not limited by its policies). That tab
// posts it here with the person's own session. Pictures are fetched by
// Hearth and stored with the page, so the note keeps them and no picture
// is loaded from elsewhere when it is read.

// NoteClip is what the clipper sends.
type NoteClip struct {
	SectionID int64  `json:"sectionId" required:"true"`
	URL       string `json:"url" maxLength:"4096"`
	Title     string `json:"title,omitempty" maxLength:"500"`
	HTML      string `json:"html" maxLength:"4000000"`
	// Selection: HTML is what the person selected (kept whole); otherwise
	// it is the page, and its main text is picked out.
	Selection bool `json:"selection,omitempty"`
	// Shortened: the page was too long for the clipper to send whole, and
	// its end is left out; the note says so.
	Shortened bool `json:"shortened,omitempty"`
}

// NoteWebPage names a web page to save.
type NoteWebPage struct {
	SectionID int64  `json:"sectionId" required:"true"`
	URL       string `json:"url" required:"true" minLength:"1" maxLength:"4096"`
}

// ErrNoText: a page whose words are not in what its site sends.
var ErrNoText = fault.Invalid("page_no_text", "Hearth found no text on that page. It may ask for a sign-in, or be put together in the browser: open it there and use the web clipper")

// webPageMax is the most a saved page's HTML may be.
const webPageMax = 8 << 20

// NoteClip limits: pictures per clip and bytes per picture.
const (
	clipPictures   = 40
	clipPictureMax = 10 << 20
	// clipPictureTime is how long a clip waits for its pictures in all:
	// those not here by then are left out, and the text is kept.
	clipPictureTime = 60 * time.Second
)

// clipClient fetches clipped pictures: addresses on the open internet
// only (netguard.Internet; unless tests allow private ones), short
// timeouts, a few redirects.
func clipClient(allowPrivate bool) *http.Client {
	t := &http.Transport{DialContext: netguard.InternetDialer(10*time.Second, allowPrivate).DialContext, TLSHandshakeTimeout: 10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second, MaxIdleConns: 4}
	return &http.Client{Transport: t, Timeout: 30 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return http.ErrUseLastResponse
		}
		return nil
	}}
}

// SaveWebPage fetches a web page and saves its main text and pictures as
// a page of a section, as the clipper does with a page open in the
// browser. It answers the new page's id.
func (s *Service) SaveWebPage(ctx context.Context, u files.User, in NoteWebPage) (string, error) {
	// Refused before anything is fetched when it could not be kept.
	sec, _, err := s.visibleDir(ctx, u, in.SectionID, "section")
	if err != nil {
		return "", err
	}
	if !sec.Perm.Has(files.PermCreate) {
		return "", files.ErrForbidden
	}
	addr := strings.TrimSpace(in.URL)
	if !strings.Contains(addr, "://") {
		addr = "https://" + addr // As people write one: example.org/bread.
	}
	p, err := s.links.Page(ctx, addr, webPageMax)
	if err != nil {
		return "", err
	}
	// The charset is the header's, else the page's own <meta>.
	r, err := charset.NewReader(bytes.NewReader(p.Body), p.Type)
	if err != nil {
		return "", fault.Invalid("bad_clip", "The page could not be read")
	}
	body, err := io.ReadAll(r)
	if err != nil {
		return "", fault.Invalid("bad_clip", "The page could not be read")
	}
	return s.clip(ctx, u, NoteClip{SectionID: in.SectionID, URL: p.URL, HTML: string(body)}, true)
}

// ClipPage makes a page from a clip in a section and answers its id.
func (s *Service) ClipPage(ctx context.Context, u files.User, in NoteClip) (string, error) {
	return s.clip(ctx, u, in, false)
}

// clip is both: fetched says Hearth read the page itself, and then a page
// with no text is refused (a clip is what the person saw).
func (s *Service) clip(ctx context.Context, u files.User, in NoteClip, fetched bool) (string, error) {
	sec, _, err := s.visibleDir(ctx, u, in.SectionID, "section")
	if err != nil {
		return "", err
	}
	if !sec.Perm.Has(files.PermCreate) {
		return "", files.ErrForbidden
	}
	var base *url.URL
	if in.URL != "" {
		if b, err := url.Parse(in.URL); err == nil && (b.Scheme == "http" || b.Scheme == "https") {
			base = b
		}
	}
	notebook := path.Dir(sec.Path)
	picCtx, cancel := context.WithTimeout(ctx, clipPictureTime)
	defer cancel()
	stored := 0
	pics := func(src string, svg []byte) string {
		if stored >= clipPictures || picCtx.Err() != nil {
			return ""
		}
		data, name, ok := s.fetchPicture(picCtx, src, svg)
		if !ok {
			return ""
		}
		stored++
		r, err := s.storeBytes(ctx, u, notebook, name, data)
		if err != nil {
			s.log.WarnContext(ctx, "notes: clipped picture not stored", "err", err)
			return ""
		}
		// Relative to a page in a section of this notebook.
		return r.Src
	}
	res, err := convert.HTML(strings.NewReader(in.HTML), convert.Options{Base: base, Pictures: pics, Article: !in.Selection})
	if err != nil {
		return "", fault.Invalid("bad_clip", "The clip could not be read")
	}
	if fetched && strings.TrimSpace(doc.PlainText(res.Doc)) == "" {
		return "", ErrNoText
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = res.Title
	}
	if title == "" && base != nil {
		title = base.Host
	}
	d := res.Doc
	if base != nil {
		when := " on " + time.Now().Format("2 January 2006")
		if in.Shortened {
			when += ", without its end: the page was too long for the clipper"
		}
		src := &doc.Node{Type: "paragraph", Content: []*doc.Node{
			{Type: "text", Text: "Clipped from "},
			{Type: "text", Text: base.Host + base.EscapedPath(), Marks: []doc.Mark{{Type: "link", Attrs: map[string]any{"href": base.String()}}}},
			{Type: "text", Text: when},
		}}
		d.Content = append([]*doc.Node{src}, d.Content...)
	}
	id, _, err := s.writeNewPage(ctx, u, sec.Path, title, doc.Meta{Extra: sourceLine(in.URL)}, d, time.Time{})
	return id, err
}

// sourceLine keeps a clip's address in the front matter, as Joplin does.
func sourceLine(u string) []string {
	if u == "" || strings.ContainsAny(u, "\n\r") {
		return nil
	}
	return []string{"source: " + u}
}

// fetchPicture gets a clipped picture: a data: address, an inline
// drawing, or an http(s) address fetched by Hearth.
func (s *Service) fetchPicture(ctx context.Context, src string, svg []byte) ([]byte, string, bool) {
	if svg != nil {
		return svg, "drawing.svg", len(svg) <= clipPictureMax
	}
	if rest, ok := strings.CutPrefix(src, "data:"); ok {
		meta, data, ok := strings.Cut(rest, ",")
		if !ok || !strings.HasSuffix(meta, ";base64") {
			return nil, "", false
		}
		b, err := base64.StdEncoding.DecodeString(data)
		if err != nil || len(b) > clipPictureMax {
			return nil, "", false
		}
		return b, "picture" + extFor(strings.TrimSuffix(meta, ";base64")), true
	}
	u, err := url.Parse(src)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, "", false
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", false
	}
	req.Header.Set("User-Agent", "Hearth-Notes-Clipper")
	res, err := s.web.Do(req)
	if err != nil {
		return nil, "", false
	}
	defer res.Body.Close()
	ct, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(ct, "image/") {
		return nil, "", false
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, clipPictureMax+1))
	if err != nil || len(b) > clipPictureMax {
		return nil, "", false
	}
	name := path.Base(u.Path)
	if name == "" || name == "/" || name == "." || !strings.Contains(name, ".") {
		name = "picture" + extFor(ct)
	}
	return b, name, true
}

// extFor is a file extension for a picture's media type.
func extFor(ct string) string {
	switch ct {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/svg+xml":
		return ".svg"
	case "image/avif":
		return ".avif"
	}
	return fmt.Sprintf(".%s", strings.TrimPrefix(strings.SplitN(ct, "+", 2)[0], "image/"))
}
