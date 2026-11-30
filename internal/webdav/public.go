package webdav

import (
	"context"
	"net/http"
	"net/netip"
	"strings"

	"hearth/internal/files"
)

// Public WebDAV: a shared item read (and, where the share allows, written)
// over WebDAV without an account, as Nextcloud serves it to its own apps
// and to federated servers:
//
//	/public.php/webdav/...           Basic: the share's token as the user
//	                                 name, its password (or nothing)
//	/public.php/dav/files/<token>/...  the token in the address; a password
//	                                 as Basic's password, any user name
//
// The share is the whole tree, at "/". Which share and what it allows is
// internal/shares' (LinkOpener); everything else is this server's own.

// LinkOpener opens a share for WebDAV (internal/shares implements it).
type LinkOpener interface {
	// OpenDAV checks token and password (throttled) and returns the user
	// who sees the shared item at "/".
	OpenDAV(ctx context.Context, ip netip.Addr, token, password string) (files.User, error)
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
		u, err := links.OpenDAV(r.Context(), h.client(r).IP, token, pass)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		// The path inside the share, as route gives it for one's own tree.
		inner := strings.TrimPrefix(strings.TrimPrefix(p, base), "/")
		h.serveFiles(&request{w: w, r: r, u: u, ctx: r.Context(), kind: "files", base: base, path: "/" + inner})
	})
}
