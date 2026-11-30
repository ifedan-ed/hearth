package office

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
)

// The engine's edit page in the open's answer (docs/office-speed-capacity.md,
// section 8).
//
// An editor kept ready (web/src/screens/office/standby.ts) gets the
// engine's WOPI page by posting the open's form to the engine and running
// what comes back in place. From a person's computer that was one more
// round trip after Hearth's own answer, plus the engine's time to ask
// Hearth for the file's information and lock it (0.23 to 0.25 s in all,
// measured from 100 ms away). Asked for it (OpenRequest.Page), Hearth posts
// that form to the engine's internal address itself, a few milliseconds
// away, and sends the page with the session; the kept editor runs it as it
// would have run its own fetch's (hearth-office's hearth-standby.js, the
// open message's page). The engine's page is the same: Hearth forwards the
// engine's public address as the host, so every address in it, and the
// one the engine keeps with the document, is the one browsers use.
//
// The page locks the file for editing, as an open does, so the web app
// asks for it only when the document is opening (the click), never ahead
// of it on a button going down.

// pageLimit bounds the page read (a few KB: the editor's settings, the
// file's information and a short script).
const pageLimit = 1 << 20

// editPage posts sess's open form to the engine's internal address and
// returns the page it answers with.
func (s *Service) editPage(ctx context.Context, set OfficeSettings, sess OfficeSession) (string, error) {
	u, err := url.Parse(sess.Action)
	if err != nil {
		return "", err
	}
	pub, err := url.Parse(set.HearthOffice.URL)
	if err != nil {
		return "", err
	}
	in, err := url.Parse(set.HearthOffice.InternalURL)
	if err != nil || in.Host == "" {
		return "", fmt.Errorf("office: no internal address for the engine")
	}
	// The action is the public address (discovery's actionURL); only the
	// path under the engine's public root is kept.
	u.Scheme, u.Host = in.Scheme, in.Host
	u.Path = strings.TrimRight(in.Path, "/") + strings.TrimPrefix(u.Path, strings.TrimRight(pub.Path, "/"))
	form := url.Values{}
	for k, v := range sess.Fields {
		form.Set(k, v)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Forwarded-Proto", pub.Scheme)
	req.Header.Set("X-Forwarded-Host", pub.Host)
	if p := strings.TrimRight(pub.Path, "/"); p != "" {
		req.Header.Set("X-Forwarded-Prefix", p)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return "", unreachable(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("office: the engine's edit page: %d", resp.StatusCode)
	}
	if mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mt != "text/html" {
		return "", fmt.Errorf("office: the engine's edit page is %q, not a page", mt)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, pageLimit+1))
	if err != nil {
		return "", err
	}
	if len(b) > pageLimit {
		return "", fmt.Errorf("office: the engine's edit page is over %d bytes", pageLimit)
	}
	return string(b), nil
}
