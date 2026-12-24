package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/lookback"
)

// A copy made for looking back (docs/look-back.md) serves two things: the
// web app's pages, and this API to an administrator's browser. What may be
// asked of it is said here, by naming what is allowed, so a route added
// later is refused in a copy until it is named.

// lookBackPosts are the only requests of the API that are not a plain
// read: signing in and out, confirming it is still them, and what reads
// although it is a POST.
var lookBackPosts = map[string]bool{
	"POST " + Prefix + "/auth/signin":                 true,
	"POST " + Prefix + "/auth/signin/totp":            true,
	"POST " + Prefix + "/auth/signin/backup-code":     true,
	"POST " + Prefix + "/auth/signin/passkey/begin":   true,
	"POST " + Prefix + "/auth/signin/passkey/finish":  true,
	"POST " + Prefix + "/auth/passkey/begin":          true,
	"POST " + Prefix + "/auth/passkey/finish":         true,
	"POST " + Prefix + "/auth/signout":                true,
	"POST " + Prefix + "/auth/confirm":                true,
	"POST " + Prefix + "/auth/confirm/passkey/begin":  true,
	"POST " + Prefix + "/auth/confirm/passkey/finish": true,
	// Checking the audit log's chain, and opening a book.
	"POST " + Prefix + "/admin/audit/verify": true,
	"POST " + Prefix + "/reader/{id}/open":   true,
}

// lookBackSignedOut are the operations a copy answers to someone not
// signed in: signing in, and what the sign-in page is drawn with.
var lookBackSignedOut = map[string]bool{
	"signin": true, "passkey-begin": true, "passkey-finish": true, "signout": true,
	"theming-image": true, "theming-css": true,
	// Fonts, which the preview of a Typst document asks for as anyone.
	"typst-fonts": true, "typst-shared-font": true,
}

// LookBackServes reports whether a copy answers a request that the mux
// matched to pattern ("GET /api/v1/files/list", "/"). Every other mount
// (WebDAV, public links, booking pages, SCIM, whatever comes next) is
// refused.
func LookBackServes(method, pattern string) bool {
	if lookBackPosts[pattern] {
		return true
	}
	if method != http.MethodGet && method != http.MethodHead {
		return false
	}
	_, path, ok := strings.Cut(pattern, " ")
	if !ok {
		path = pattern
	}
	switch {
	case path == "/", path == "/healthz", path == "/readyz":
		return true
	case strings.HasPrefix(path, SCIMPath):
		return false
	}
	return strings.HasPrefix(path, Prefix+"/")
}

// LookBackRefuse answers what a copy does not do.
func LookBackRefuse(w http.ResponseWriter) {
	e := lookback.ErrRefused
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(e.Status)
	_ = json.NewEncoder(w).Encode(&apiError{Status: e.Status, Code: e.Code, Message: e.Message})
}

// lookBackAccess is a copy's rule before an operation's own: a browser
// (never an app, an app password, a device or an engine), and signed out
// only what signing in needs. That the person is an administrator is
// asked once they are known (accessMiddleware).
func lookBackAccess(ctx huma.Context, a Access) error {
	switch a.level {
	case levelPublic:
		if lookBackSignedOut[ctx.Operation().OperationID] {
			return nil
		}
	case levelPending, levelUser, levelAdmin:
		if ctx.Header("Authorization") == "" {
			return nil
		}
	}
	return lookback.ErrRefused
}
