package httpapi

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strings"

	"hearth/internal/audit"
	"hearth/internal/auth"
	"hearth/internal/interviews"
	"hearth/internal/ocm"
	"hearth/internal/pim"
	"hearth/internal/talk"
)

// ClientIP is the address a request came from: the connection's, or, when
// that is a trusted proxy (TRUSTED_PROXIES, Caddy), the last address in
// X-Forwarded-For that is not itself a trusted proxy. Taken from the right,
// because a client can write anything at the left of that header.
func ClientIP(r *http.Request, trusted []netip.Prefix) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	addr = addr.Unmap()
	if !isTrusted(addr, trusted) {
		return addr
	}
	// Every line of the header: a proxy may add its own below the client's.
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		a = a.Unmap()
		if !isTrusted(a, trusted) {
			return a
		}
		addr = a
	}
	return addr
}

func isTrusted(a netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// AppClientHeader marks a request from Hearth's phone app.
const AppClientHeader = "X-Hearth-Client"

// KnownHeader carries the phone app's known-device token (internal/auth
// known.go); a browser's comes in its cookie (knownCookie).
const KnownHeader = "X-Hearth-Known"

// Client puts the caller's address and browser into the request's context
// for throttling (auth.Client) and the audit log (audit.Origin).
func (s *Server) Client(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := ClientIP(r, s.cfg.TrustedProxies)
		ua := r.UserAgent()
		// The phone app says so on its sign-in requests, which then make an
		// app session (internal/auth/session); exactly "app", nothing else.
		app := r.Header.Get(AppClientHeader) == "app"
		known := r.Header.Get(KnownHeader)
		if !app {
			known = ""
			if c, err := r.Cookie(s.cookieName + knownSuffix); err == nil {
				known = c.Value
			}
		}
		ctx := context.WithValue(r.Context(), clientKey{}, auth.Client{IP: ip, UserAgent: ua, App: app, Known: known})
		ipText := ""
		if ip.IsValid() {
			ipText = ip.String()
		}
		ctx = audit.WithOrigin(ctx, audit.Origin{IP: ipText, UserAgent: ua})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// callsKey is where a request's context has the function that adds
// addresses to the policy of its answer (allowCalls).
type callsKey struct{}

// allowCalls lets the page being answered reach the servers that carry the
// calls of its person's chats with other servers (Boot.CallServers), and
// nobody else's page. Whatever is not a plain wss://name[:port] is left
// out here again.
func allowCalls(ctx context.Context, addresses []string) {
	if add, ok := ctx.Value(callsKey{}).(func(string)); ok {
		for _, a := range addresses {
			if a = ocm.CallsAddress(a); a != "" {
				// As for our own LiveKit: the socket, and the https form its
				// client checks a refused connection with.
				add(" " + a + " https://" + strings.TrimPrefix(a, "wss://"))
			}
		}
	}
}

// SecurityHeaders are sent with every response. The policy allows scripts
// and styles from Hearth itself only (no inline script, no eval); the
// page's first-screen data is a JSON block, not a script. Trusted Types
// are required for every script sink and no policy may be created, so no
// string can ever become HTML or script through innerHTML and the like:
// file names, previews and notes are text, always. WebAssembly may be
// compiled ('wasm-unsafe-eval', which allows no eval of strings): the
// end-to-end encryption core runs as WebAssembly in a worker
// (web/src/crypt).
func (s *Server) SecurityHeaders(next http.Handler) http.Handler {
	// Spaces' embed blocks may frame the hosts an admin allows
	// (SPACES_EMBED_HOSTS), and nothing else. The office engine's origin
	// joins frame-src and form-action (the editor is a frame on its own
	// origin, opened by posting a form into it) and the microphone list
	// (Dictate inside the editor); it comes from the Office settings, so
	// the policy is built per origin.
	embeds := ""
	for _, h := range s.cfg.Spaces.EmbedHosts {
		embeds += " https://" + h + " https://*." + h
	}
	// Talk's GIFs and stickers come from GIPHY, which has the browser
	// search and load it directly (decisions.md, "Talk: GIFs, stickers and
	// xkcd"): with a GIPHY key on this server, its API joins connect-src
	// and its media hosts img-src and media-src. Never without the key.
	giphyMedia, giphyAPI := "", ""
	if s.cfg.Talk.GiphyKey != "" {
		giphyMedia, giphyAPI = " https://*.giphy.com", " https://api.giphy.com"
	}
	// Talk's calls (internal/talk calls.go): with a LiveKit set, its
	// address joins connect-src (the signalling socket, and the https form
	// its client checks a refused connection with) and Hearth's own pages
	// may use the camera and share the screen. Without one, neither.
	livekit, camera, screen := "", "camera=()", "display-capture=()"
	if u := s.cfg.Talk.Calls.URL; u != "" {
		livekit = " " + u + " " + "https://" + strings.TrimPrefix(strings.TrimPrefix(u, "wss://"), "ws://")
		if strings.HasPrefix(u, "ws://") {
			livekit = " " + u + " " + "http://" + strings.TrimPrefix(u, "ws://")
		}
		camera, screen = "camera=(self)", "display-capture=(self)"
	}
	policy := func(engine string) (string, string) {
		// (blob: is a PDF made in the page, printed from a hidden frame:
		// web/src/screens/pdf/print/send.ts. Only this origin's own
		// script can make one, and it keeps this policy.)
		frames, forms, mic := "'self' blob:"+embeds, "'self'", "self"
		if engine != "" {
			frames, forms, mic = frames+" "+engine, "'self' "+engine, `self "`+engine+`"`
		}
		return "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self'; img-src 'self' data: blob:" + giphyMedia + "; media-src 'self' blob:" + giphyMedia + "; " +
				"connect-src 'self'" + giphyAPI + livekit + "; font-src 'self'; worker-src 'self' blob:; object-src 'none'; base-uri 'none'; form-action " + forms + "; " +
				// Trusted Types: no HTML or script from strings anywhere; the one
				// policies are the PDF viewer's worker URL (web/src/screens/files/PdfView.tsx),
				// the encryption worker's (web/src/crypt/client.ts), the call
				// frame encryption and background workers' (hearth-livekit-worker,
				// web/src/screens/talk/call/e2ee.ts), the Typst
				// preview's (web/src/screens/files/typst/preview.ts) and the
				// picture tools' (web/src/screens/files/image/worker.ts).
				// hearth-sw registers Hearth's service
				// worker (web/public/sw.js, web/src/shell/webPush.ts).
				// hearth-elink-sw registers the relay an end-to-end
				// folder's video plays through (web/src/crypt/stream.ts).
				// dompurify is the mail sanitiser's own policy, for its parsing: mail
				// HTML reaches the page only as the DOM nodes it returns
				// (web/src/screens/mail). The mail reader's frame is served from
				// this origin (frame-src 'self').
				"frame-ancestors 'none'; frame-src " + frames + "; require-trusted-types-for 'script'; trusted-types hearth-pdf-worker hearth-pdf-text-worker hearth-crypt-worker hearth-talk-worker hearth-livekit-worker hearth-typst-worker hearth-picture-worker hearth-sw hearth-elink-sw dompurify",
			// The microphone for Dictate (internal/dictate), on Hearth's own
			// pages and in the office editor's frame only.
			// The camera and screen for Talk's calls (above), on Hearth's
			// own pages only.
			camera + ", microphone=(" + mic + "), " + screen + ", geolocation=(), payment=()"
	}
	csp, perms := policy("")
	// An end-to-end link's page and its API (elinks.go) carry the link's
	// key in the address's fragment: this origin and nothing else in any
	// directive (no GIPHY, LiveKit, office engine or embeds, no frames),
	// and no Referer at all, so no other server ever sees the address
	// (decisions.md, "End-to-end public links"). hearth-elink-sw is the
	// link page's video relay (web/public/elink-sw.js), registered
	// through its own policy.
	elinkCSP := "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:; " +
		"connect-src 'self'; font-src 'self'; worker-src 'self' blob:; object-src 'none'; base-uri 'none'; form-action 'none'; frame-src 'none'; " +
		"frame-ancestors 'none'; require-trusted-types-for 'script'; trusted-types hearth-pdf-worker hearth-crypt-worker hearth-elink-sw"
	elinkPerms := "camera=(), microphone=(), display-capture=(), geolocation=(), payment=()"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		csp, perms := csp, perms
		referrer := "same-origin"
		// Moving a booking and joining a room can put the invitation in
		// the address. Even another request to this installation may pass
		// through a proxy that records Referer.
		path := r.URL.Path
		_, meeting := pim.MeetingPageToken(path)
		if strings.HasPrefix(path, "/p/") || meeting ||
			strings.HasPrefix(path, "/s/") || strings.HasPrefix(path, interviews.PagePrefix) || path == talk.RecorderPage || strings.HasPrefix(path, Prefix+"/talk/meet/") {
			referrer = "no-referrer"
			h.Set("Cache-Control", "no-store")
		}
		if strings.HasPrefix(r.URL.Path, Prefix+"/meeting-connections/") && strings.HasSuffix(r.URL.Path, "/callback") {
			// Remove the provider reply before logging, routing or generic
			// validation can see it, including on an expired browser session.
			r = takeMeetingReply(r)
			referrer = "no-referrer"
		}
		if strings.HasPrefix(r.URL.Path, ELinkPagePrefix) || strings.HasPrefix(r.URL.Path, Prefix+"/elink/") || r.URL.Path == "/elink-sw.js" {
			csp, perms, referrer = elinkCSP, elinkPerms, "no-referrer"
		} else if s.office != nil {
			if o := s.office.EngineOrigin(r.Context()); o != "" {
				csp, perms = policy(o)
			}
		}
		h.Set("Content-Security-Policy", csp)
		r = r.WithContext(context.WithValue(r.Context(), callsKey{}, func(add string) {
			csp = strings.Replace(csp, "connect-src 'self'", "connect-src 'self'"+add, 1)
			h.Set("Content-Security-Policy", csp)
		}))
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", referrer)
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Permissions-Policy", perms)
		if s.cfg.Secure() {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		if strings.HasPrefix(r.URL.Path, Prefix+"/") {
			// API answers are per person and never cached.
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}
