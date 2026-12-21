package httpapi

import (
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"
)

// The OpenAPI document's ways of signing a request (components'
// securitySchemes) and each operation's list of them, derived from its
// Access: the rule accessMiddleware enforces is the rule the document
// states, so the two cannot disagree. docs/api.md explains each for
// people writing clients.

// The security schemes' names in the document.
const (
	schemeSession       = "session"
	schemeAppSession    = "appSession"
	schemeAppPassword   = "appPassword"
	schemeSyncToken     = "syncToken"
	schemeWOPI          = "wopiToken"
	schemeEngine        = "engineKey"
	schemeSCIM          = "scimToken"
	schemeConsoleGate   = "mailConsoleGate"
	schemePlugNmeetAuth = "plugnmeetAuthorization"
	schemePlugNmeetHash = "plugnmeetHashToken"
)

// securitySchemes describes every way a request proves who sends it.
// cookie is the session cookie's name on this server (CookieName).
func securitySchemes(cookie string) map[string]*huma.SecurityScheme {
	return map[string]*huma.SecurityScheme{
		schemeSession: {Type: "apiKey", In: "cookie", Name: cookie,
			Description: "A browser's session cookie, set by the sign-in steps (POST /auth/signin and the second factor). " +
				"Every request other than GET, HEAD and OPTIONS also sends X-CSRF-Token with the csrf value from the " +
				"sign-in answer or GET /auth/me; a request whose Origin is another site is refused."},
		schemeAppSession: {Type: "http", Scheme: "bearer",
			Description: "A native app's session: the sign-in steps sent with X-Hearth-Client: app answer with a token " +
				"instead of a cookie, sent back as Authorization: Bearer <token>. No CSRF token. It lasts until signed " +
				"out or unused for APP_SESSION_IDLE_DAYS."},
		schemeAppPassword: {Type: "http", Scheme: "basic",
			Description: "An app password (Settings > App passwords, POST /me/app-passwords) with the username, as HTTP " +
				"Basic. Only a password of the scope Files and DAV (dav) opens the API, and only the operations that " +
				"list this scheme: never security settings or administration."},
		schemeSyncToken: {Type: "http", Scheme: "bearer", BearerFormat: "hsd_<43 base64url characters>",
			Description: "A sync device's token (docs/sync-api.md), as Authorization: Bearer. It opens the sync API and " +
				"the few operations that list it."},
		schemeWOPI: {Type: "apiKey", In: "query", Name: "access_token",
			Description: "The WOPI access token Hearth gave an office engine for one person and one file, with the " +
				"engine's proof headers (X-WOPI-Proof)."},
		schemeEngine: {Type: "http", Scheme: "bearer",
			Description: "The office engine's key (OFFICE_ENGINE_KEY), for the engine's server only."},
		schemeSCIM: {Type: "http", Scheme: "bearer",
			Description: "A directory's SCIM token (Administration > Sign-in > Provisioning)."},
		schemePlugNmeetAuth: {Type: "apiKey", In: "header", Name: "Authorization",
			Description: "The raw plugNmeet JWT signing the bytes of this webhook request."},
		schemePlugNmeetHash: {Type: "apiKey", In: "header", Name: "Hash-Token",
			Description: "The same plugNmeet JWT when the proxy keeps only this header. Both must match if present."},
		schemeConsoleGate: {Type: "apiKey", In: "cookie", Name: "hearth-console",
			Description: "The mail console's gate cookie (__Host-hearth-console on https), asked by the reverse proxy's " +
				"forward_auth only."},
	}
}

// securityFor is the security requirement an Access stands for: each
// entry is one way that suffices. An empty, non-nil list says that the
// operation needs no credentials (public operations, and those whose
// secret is a token in their path: a signer's link, a webhook).
func securityFor(a Access) []map[string][]string {
	either := func(names ...string) []map[string][]string {
		out := make([]map[string][]string, len(names))
		for i, n := range names {
			out[i] = map[string][]string{n: {}}
		}
		return out
	}
	switch {
	case a.ticketDoor, a.providerPost:
		return either()
	}
	switch a.level {
	case levelPublic, levelSignLink, levelSyncOpen:
		return either()
	case levelPending, levelSetup:
		return either(schemeSession, schemeAppSession)
	case levelWOPI:
		return either(schemeWOPI)
	case levelEngine:
		return either(schemeEngine)
	case levelPlugNmeet:
		return either(schemePlugNmeetAuth, schemePlugNmeetHash)
	case levelMailConsoleGate:
		return either(schemeConsoleGate)
	case levelSync:
		if a.register {
			return either(schemeAppSession, schemeAppPassword)
		}
		return either(schemeSyncToken, schemeAppSession, schemeAppPassword)
	}
	// levelUser and levelAdmin: resolve and accessMiddleware.
	if a.app {
		return either(schemeAppSession)
	}
	if a.cookieOnly {
		return either(schemeSession)
	}
	names := []string{schemeSession, schemeAppSession}
	if !a.browser {
		names = append(names, schemeAppPassword)
	}
	if a.syncScope || a.syncDesktopRelease {
		names = append(names, schemeSyncToken)
	}
	return either(names...)
}

// withBytes states what a streamed operation answers with on success:
// the media types of its body (ranges such as image/* where the stored
// file decides), as Huma cannot read them from a StreamResponse. It
// fills every 2xx answer the operation lists that carries a body, or its
// default status when it lists none. TestEveryRouteDocumented fails on a
// 200 or 206 answer without a media type.
func withBytes(desc string, types []string, o huma.Operation) huma.Operation {
	content := map[string]*huma.MediaType{}
	for _, t := range types {
		content[t] = &huma.MediaType{Schema: &huma.Schema{Type: huma.TypeString, Format: "binary"}}
	}
	if o.Responses == nil {
		o.Responses = map[string]*huma.Response{}
	}
	status := http.StatusOK
	if o.DefaultStatus != 0 {
		status = o.DefaultStatus
	}
	if o.Responses[strconv.Itoa(status)] == nil {
		o.Responses[strconv.Itoa(status)] = &huma.Response{}
	}
	for code, r := range o.Responses {
		if code[0] != '2' || code == "204" {
			continue
		}
		r.Content = content
		if r.Description == "" {
			r.Description = desc
		}
	}
	return o
}
