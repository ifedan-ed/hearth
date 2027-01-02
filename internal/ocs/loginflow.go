package ocs

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"html/template"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/auth"
	"hearth/internal/auth/session"
	"hearth/internal/httpapi"
	"hearth/internal/kv"
)

// Login flow v2, as the sync apps use it: the app asks for a flow
// (POST /login/v2), opens the browser at the flow's page, where a signed-in
// person grants access, and polls (POST /login/v2/poll) until it receives
// the app password made for it. The poll token is stored only hashed; the
// flow lasts 20 minutes and its answer can be fetched once.
//
// Anyone can start a flow and send its page to someone else, and the page
// names the app only from what the starter's own request said. So a grant
// is never one click: the person gives their password on this page every
// time, however lately they confirmed it elsewhere. And the app password
// waits for the poll sealed with the master key (auth
// SealWaitingAppPassword): Valkey's data alone holds no working secret.

const flowTTL = 20 * time.Minute

// flowState is a flow in Valkey.
type flowState struct {
	Login     string `json:"login"`  // the page's token
	Client    string `json:"client"` // the app, from its User-Agent
	Granted   bool   `json:"granted"`
	LoginName string `json:"loginName,omitempty"`
	// Sealed is the app password, sealed for this flow's poll key.
	Sealed []byte `json:"sealed,omitempty"`
}

func pollKey(hash string) string   { return kv.Prefix + "lf:poll:" + hash }
func loginKey(token string) string { return kv.Prefix + "lf:login:" + token }

func token() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(t string) string {
	s := sha256.Sum256([]byte(t))
	return hex.EncodeToString(s[:])
}

// clientName names an app password after the app asking for it. The
// strings are the sync apps' own user agents (the desktop app's engine
// calls itself mirall, and its command-line form has a name of its own), matched as
// they send them.
func clientName(ua string) string {
	switch {
	case strings.Contains(ua, "mirall") || strings.Contains(ua, "Nextcloud Desktop") || strings.Contains(ua, "nextcloudcmd"):
		return "Desktop client"
	case strings.Contains(ua, "Nextcloud-android"):
		return "Android app"
	case strings.Contains(ua, "Nextcloud-iOS"):
		return "iOS app"
	case ua == "":
		return "App"
	}
	if len(ua) > 60 {
		ua = ua[:60]
	}
	return ua
}

// client is the caller's address and browser, for counting tries.
func (h *Handler) client(r *http.Request) auth.Client {
	ip := httpapi.ClientIP(r, h.cfg.TrustedProxies)
	if !ip.IsValid() {
		ip = netip.IPv4Unspecified()
	}
	return auth.Client{IP: ip, UserAgent: r.UserAgent()}
}

func (h *Handler) flowStart(w http.ResponseWriter, r *http.Request) {
	if err := h.auth.BeginLoginFlow(r.Context(), h.client(r)); err != nil {
		status, msg := h.refusal(w, r, err)
		http.Error(w, msg, status)
		return
	}
	poll, login := token(), token()
	st := flowState{Login: login, Client: clientName(r.UserAgent())}
	raw, _ := json.Marshal(st)
	hash := hashToken(poll)
	for _, res := range h.kv.DoMulti(r.Context(),
		h.kv.B().Set().Key(pollKey(hash)).Value(string(raw)).Px(flowTTL).Build(),
		h.kv.B().Set().Key(loginKey(login)).Value(hash).Px(flowTTL).Build()) {
		if err := res.Error(); err != nil {
			http.Error(w, "flow unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	origin := h.cfg.Origin()
	writeJSON(w, http.StatusOK, map[string]any{
		"poll":  map[string]string{"token": poll, "endpoint": origin + "/index.php/login/v2/poll"},
		"login": origin + "/index.php/login/v2/flow/" + login,
	})
}

func (h *Handler) flowPoll(w http.ResponseWriter, r *http.Request) {
	poll := r.FormValue("token")
	if poll == "" {
		http.NotFound(w, r)
		return
	}
	hash := hashToken(poll)
	raw, err := h.kv.Do(r.Context(), h.kv.B().Get().Key(pollKey(hash)).Build()).AsBytes()
	var st flowState
	if err != nil || json.Unmarshal(raw, &st) != nil || !st.Granted {
		// Not granted yet (or no such flow): the app keeps polling.
		http.NotFound(w, r)
		return
	}
	// Answered once only: the poll that removes the record is the one
	// that is answered.
	if n, err := h.kv.Do(r.Context(), h.kv.B().Del().Key(pollKey(hash)).Build()).AsInt64(); err != nil || n != 1 {
		http.NotFound(w, r)
		return
	}
	_ = h.kv.Do(r.Context(), h.kv.B().Del().Key(loginKey(st.Login)).Build()).Error()
	secret, err := h.auth.OpenWaitingAppPassword(st.Sealed, pollKey(hash))
	if err != nil {
		h.log.ErrorContext(r.Context(), "login flow: the waiting app password does not open", "err", err)
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"server": h.cfg.Origin(), "loginName": st.LoginName, "appPassword": secret})
}

// flow loads a flow by its page token.
func (h *Handler) flow(r *http.Request) (string, *flowState) {
	hash, err := h.kv.Do(r.Context(), h.kv.B().Get().Key(loginKey(r.PathValue("token"))).Build()).ToString()
	if err != nil {
		return "", nil
	}
	raw, err := h.kv.Do(r.Context(), h.kv.B().Get().Key(pollKey(hash)).Build()).AsBytes()
	var st flowState
	if err != nil || json.Unmarshal(raw, &st) != nil {
		return "", nil
	}
	return hash, &st
}

// session is the browser's full session, or nil.
func (h *Handler) session(r *http.Request) *session.Session {
	c, err := r.Cookie(h.cookieName)
	if err != nil {
		return nil
	}
	sess, err := h.auth.Sessions().GetBrowser(r.Context(), c.Value)
	if err != nil || sess == nil || sess.State != session.Full {
		return nil
	}
	return sess
}

// flowView is what the page shows.
type flowView struct {
	Client   string
	Action   string
	CSRF     string
	Signin   string // set when the person must sign in first
	Confirm  bool   // ask for the password: always, for an account that has one
	Error    string
	Done     bool
	NotFound bool
	// Theme is the theme stylesheet when the instance's colours are not
	// the defaults (internal/theming).
	Theme string
}

func (h *Handler) flowPage(w http.ResponseWriter, r *http.Request) {
	_, st := h.flow(r)
	if st == nil {
		h.render(w, r, http.StatusNotFound, flowView{NotFound: true})
		return
	}
	sess := h.session(r)
	if sess == nil {
		h.render(w, r, http.StatusOK, flowView{Client: st.Client, Signin: "/?then=" + r.URL.Path})
		return
	}
	row, err := h.users.Get(r.Context(), sess.UserID)
	if err != nil {
		http.Error(w, "error", http.StatusInternalServerError)
		return
	}
	h.render(w, r, http.StatusOK, flowView{Client: st.Client, Action: r.URL.Path, CSRF: sess.CSRF, Confirm: !row.NoPassword})
}

func (h *Handler) flowGrant(w http.ResponseWriter, r *http.Request) {
	hash, st := h.flow(r)
	if st == nil || st.Granted {
		h.render(w, r, http.StatusNotFound, flowView{NotFound: true})
		return
	}
	sess := h.session(r)
	if sess == nil {
		h.render(w, r, http.StatusOK, flowView{Client: st.Client, Signin: "/?then=" + r.URL.Path})
		return
	}
	// Only Hearth's own page may grant: its origin and its session's token.
	if o := r.Header.Get("Origin"); (o != "" && o != h.cfg.Origin()) ||
		subtle.ConstantTimeCompare([]byte(r.FormValue("csrf")), []byte(sess.CSRF)) != 1 {
		http.Error(w, "request refused", http.StatusForbidden)
		return
	}
	row, err := h.users.Get(r.Context(), sess.UserID)
	if err != nil {
		http.Error(w, "error", http.StatusInternalServerError)
		return
	}
	view := flowView{Client: st.Client, Action: r.URL.Path, CSRF: sess.CSRF, Confirm: !row.NoPassword}
	switch {
	case !row.NoPassword:
		// The password, here and now: a recent confirmation elsewhere
		// does not stand for it (see the top of this file). Counted as
		// every password try is.
		if err := h.auth.ConfirmPassword(r.Context(), h.client(r), sess, r.FormValue("password")); err != nil {
			view.Error = "Wrong password"
			h.render(w, r, http.StatusOK, view)
			return
		}
	case !h.auth.Confirmed(sess):
		// An account of the organisation's identity provider has no
		// password to give: its confirmation is the provider's fresh
		// sign-in (internal/sso), which the web app asks for.
		view.Error = "Sign in again, then open this link once more"
		h.render(w, r, http.StatusOK, view)
		return
	}
	_, secret, err := h.auth.CreateAppPassword(r.Context(), sess.UserID, st.Client, auth.ScopeDAV)
	if err != nil {
		h.log.ErrorContext(r.Context(), "login flow: app password failed", "err", err)
		http.Error(w, "error", http.StatusInternalServerError)
		return
	}
	sealed, err := h.auth.SealWaitingAppPassword(secret, pollKey(hash))
	if err != nil {
		h.log.ErrorContext(r.Context(), "login flow: sealing failed", "err", err)
		http.Error(w, "error", http.StatusInternalServerError)
		return
	}
	st.Granted, st.LoginName, st.Sealed = true, row.Username, sealed
	raw, _ := json.Marshal(st)
	if err := h.kv.Do(r.Context(), h.kv.B().Set().Key(pollKey(hash)).Value(string(raw)).Px(flowTTL).Build()).Error(); err != nil && !valkey.IsValkeyNil(err) {
		http.Error(w, "error", http.StatusInternalServerError)
		return
	}
	h.render(w, r, http.StatusOK, flowView{Client: st.Client, Done: true})
}

// The page: Hearth's look, labels and controls only. Its stylesheet is
// served beside it (the site's policy allows no inline styles).
var flowTemplate = template.Must(template.New("flow").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light dark"><title>Connect - Hearth Suite</title>
<link rel="stylesheet" href="/login/v2/flow.css">{{if .Theme}}<link rel="stylesheet" href="{{.Theme}}">{{end}}</head>
<body><main class="card">
<h1>{{if .NotFound}}Link expired{{else if .Done}}Connected{{else}}Connect {{.Client}}{{end}}</h1>
{{if .Signin}}<a class="btn" href="{{.Signin}}">Sign in</a>
{{else if and (not .Done) (not .NotFound)}}<form method="post" action="{{.Action}}">
<input type="hidden" name="csrf" value="{{.CSRF}}">
{{if .Confirm}}<label for="pw">Password</label><input id="pw" name="password" type="password" autocomplete="current-password" required autofocus>{{end}}
{{if .Error}}<p class="error" role="alert">{{.Error}}</p>{{end}}
<button class="btn" type="submit">Grant access</button></form>{{end}}
</main></body></html>`))

// flowCSS draws the page as the web app's sign-in: the page in the primary
// colour, a pale card. Phone rules as the web app's (docs/design.md,
// "Phone"): the field at 16px (iOS zooms the page on focus under that),
// 44px targets, the height from dvh where the engine has it. The token names are the web app's, so the theme
// stylesheet recolours it as well.
const flowCSS = `:root{--page:#0082c9;--page-text:#fff;--surface:#fff;--text:#242424;--muted:#616161;--border-max:#616161;--accent:#006da9;--accent-text:#fff;--danger:#b10e1c}
@media (prefers-color-scheme:dark){:root{--surface:#292929;--text:#fff;--muted:#adadad;--border-max:#adadad;--accent:#2e99d3;--accent-text:#000;--danger:#e37d80}}
*{box-sizing:border-box}body{margin:0;min-height:100vh;min-height:100dvh;display:grid;place-items:center;background:var(--page);color:var(--text);font:14px/20px system-ui,-apple-system,"Segoe UI",Roboto,Oxygen-Sans,Cantarell,Ubuntu,"Helvetica Neue","Noto Sans",sans-serif;padding:16px}
.card{width:100%;max-width:360px;background:var(--surface);border-radius:8px;padding:24px;display:flex;flex-direction:column;gap:12px;box-shadow:0 0 2px rgb(0 0 0/12%),0 8px 16px rgb(0 0 0/14%)}
h1{font-size:20px;line-height:28px;margin:0;font-weight:600;text-align:center}form{display:flex;flex-direction:column;gap:12px}label{font-size:14px}
input{min-height:44px;padding:0 12px;border:1px solid var(--border-max);border-radius:4px;background:var(--surface);color:var(--text);font:inherit;font-size:16px}
.btn{display:flex;align-items:center;justify-content:center;min-height:44px;border:0;border-radius:4px;background:var(--accent);color:var(--accent-text);font:inherit;font-weight:600;text-decoration:none;cursor:pointer}
.error{color:var(--danger);margin:0}`

func (h *Handler) render(w http.ResponseWriter, r *http.Request, status int, v flowView) {
	// The instance's colours (the page is shown signed out as well, so the
	// instance's alone).
	if h.theming != nil {
		if e, err := h.theming.Effective(r.Context(), 0); err == nil {
			v.Theme = e.StylesheetURL
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = flowTemplate.Execute(w, v)
}

// flowStyle serves the page's stylesheet.
func (h *Handler) flowStyle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write([]byte(flowCSS))
}
