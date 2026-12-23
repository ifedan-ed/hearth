package linkfetch

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"hearth/internal/fault"
)

// PageTimeout bounds one page: people wait for it.
const PageTimeout = 40 * time.Second

// ErrNotPage: the address answered with something else than a web page.
var ErrNotPage = fault.Invalid("link_not_page", "That address is not a web page")

// ErrPageTooLong: a page longer than its caller takes.
var ErrPageTooLong = fault.Invalid("link_page_too_long", "That page is too long")

// WebPage is a page as the site sent it.
type WebPage struct {
	// URL is where it came from, after redirects.
	URL string
	// Type is its Content-Type, with the charset it names.
	Type string
	Body []byte
}

// Page fetches a web page a person named, to be read by Hearth itself
// (Notes' Save a web page), under the same rules as a file's link: the
// open internet only, every redirect judged, no cookies kept. max is the
// most it may be, unpacked.
func (f *Fetcher) Page(ctx context.Context, raw string, max int64) (WebPage, error) {
	u, err := f.Check(raw)
	if err != nil {
		return WebPage{}, err
	}
	sess, err := f.session()
	if err != nil {
		return WebPage{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, PageTimeout)
	defer cancel()
	slow := func(err error) error {
		if errors.Is(err, context.DeadlineExceeded) {
			return ErrSlow
		}
		return err
	}
	u.Fragment = ""
	res, err := sess.do(ctx, u.String(), nil)
	if err != nil {
		return WebPage{}, slow(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return WebPage{}, errStatus(res.StatusCode)
	}
	ct := res.Header.Get("Content-Type")
	if t, _, _ := mime.ParseMediaType(ct); t != "text/html" && t != "application/xhtml+xml" {
		return WebPage{}, ErrNotPage
	}
	var body io.Reader = res.Body
	if strings.EqualFold(strings.TrimSpace(res.Header.Get("Content-Encoding")), "gzip") {
		body = &gunzip{src: res.Body}
	}
	b, err := io.ReadAll(io.LimitReader(body, max+1))
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return WebPage{}, ErrSlow
	case err != nil:
		return WebPage{}, ErrBroken
	case int64(len(b)) > max:
		return WebPage{}, ErrPageTooLong
	}
	return WebPage{URL: res.Request.URL.String(), Type: ct, Body: b}, nil
}
