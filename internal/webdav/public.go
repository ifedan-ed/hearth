package webdav

import (
	"context"
	"net/http"
	"net/netip"
	"strings"

	"hearth/internal/shares"
)

// Public WebDAV: a shared item read (and, where the share allows, written)
// over WebDAV without an account, as the sync apps and federated
// servers ask for it:
//
//	/public.php/webdav/...           Basic: the share's token as the user
//	                                 name, its password (or nothing);
//	                                 or Bearer, the token
//	/public.php/dav/files/<token>/...  the token in the address; a password
//	                                 as Basic's password, any user name
//
// The share is the whole tree, at "/". Which share and what it allows is
// internal/shares' (LinkOpener); everything else is this server's own.

// LinkOpener opens a share for WebDAV (internal/shares implements it).
type LinkOpener interface {
	// OpenDAV checks token and password (throttled) and returns the
	// opened share, whose User sees the shared item at "/".
	OpenDAV(ctx context.Context, ip netip.Addr, token, password string) (*shares.Link, error)
	// CountDownload counts one download against the link's limit and
	// refuses once it is reached.
	CountDownload(ctx context.Context, l *shares.Link) error
}

// visit is the link a public request came through: what a link limits
// beyond the rights of its files (methods.go, get).
type visit struct {
	links LinkOpener
	link  *shares.Link
}

// refused answers a GET the link does not allow over WebDAV at all.
func (v *visit) refused() error {
	if v != nil && v.link.StoredBytesRefused() {
		return shares.ErrNoDownload
	}
	return nil
}

// count counts a download that starts at a file's first byte: one in
// several ranges counts once, by its first. A link used up refuses it.
func (v *visit) count(ctx context.Context, offset int64) error {
	if v == nil || offset != 0 || !v.link.Counted() {
		return nil
	}
	return v.links.CountDownload(ctx, v.link)
}

// rangeOf is the part of the file asked for; through a link with a
// download limit always the whole of it (shares.Link.Limited).
func (v *visit) rangeOf(r *http.Request) string {
	if v != nil && v.link.Limited() {
		return ""
	}
	return r.Header.Get("Range")
}

// Public serves public WebDAV for shares opened by links.
func (h *Handler) Public(links LinkOpener) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("DAV", "1, 2, 3")
		if r.Method == http.MethodOptions {
			w.Header().Set("Allow", allowed)
			w.WriteHeader(http.StatusOK)
			return
		}
		p := r.URL.Path
		user, pass, hasBasic := r.BasicAuth()
		var token, base string
		switch {
		case p == "/public.php/webdav" || strings.HasPrefix(p, "/public.php/webdav/"):
			if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
				user, hasBasic = bearer, true
			}
			if !hasBasic {
				h.fail(w, r, errUnauthorized)
				return
			}
			token, base = user, "/public.php/webdav"
		case strings.HasPrefix(p, "/public.php/dav/files/"):
			rest := strings.TrimPrefix(p, "/public.php/dav/files/")
			token, _, _ = strings.Cut(rest, "/")
			base = "/public.php/dav/files/" + token
		default:
			h.fail(w, r, errNotHere)
			return
		}
		l, err := links.OpenDAV(r.Context(), h.client(r).IP, token, pass)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		u := l.User
		// The path inside the share, as route gives it for one's own tree.
		inner := strings.TrimPrefix(strings.TrimPrefix(p, base), "/")
		// A shared file is "/" itself; OpenCloud and ownCloud Infinite Scale
		// ask for it by its name.
		if !l.Root.IsDir && inner == l.Root.Name {
			inner = ""
		}
		h.serveFiles(&request{w: w, r: r, u: u, ctx: mountCtx(r), kind: "files", base: base, path: "/" + inner, visit: &visit{links: links, link: l}})
	})
}
