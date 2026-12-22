package config

import (
	"net/url"
	"strings"
)

// Jitsi is one Jitsi Meet server meetings can be held on (JITSI_URL).
// Each meeting gets its own unguessable room there. With JITSI_APP_ID and
// JITSI_APP_SECRET_FILE (a self-hosted server with token authentication)
// Hearth signs a token per person and meeting; without them the server
// lets in anyone who knows the room's name. Nothing here is a browser
// setting but the address.
type Jitsi struct {
	URL, AppID, Secret string
}

// Keep the app secret out of anything that prints the settings.
func (Jitsi) String() string   { return "Jitsi settings" }
func (Jitsi) GoString() string { return "Jitsi settings" }

// Public says whether the server is Jitsi's own public meet.jit.si, where
// anyone can open a room and nothing but the room's name keeps it.
func (j Jitsi) Public() bool {
	u, err := url.Parse(j.URL)
	return err == nil && strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), "meet.jit.si")
}

// jitsi reads the settings together. As for plugNmeet, Hearth's own host
// is refused even on another port: session cookies are shared across ports.
func (r *reader) jitsi(public *url.URL) Jitsi {
	if r.str("JITSI_URL", "") == "" && r.str("JITSI_APP_ID", "") == "" && r.str("JITSI_APP_SECRET_FILE", "") == "" {
		return Jitsi{}
	}
	if r.str("JITSI_APP_SECRET", "") != "" {
		r.fail("use JITSI_APP_SECRET_FILE for the app secret")
	}
	j := Jitsi{URL: strings.TrimRight(r.required("JITSI_URL"), "/")}
	u, err := url.Parse(j.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.EscapedPath() != "" ||
		strings.ContainsAny(j.URL, "?#") || strings.HasSuffix(u.Host, ":") ||
		strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), strings.TrimSuffix(public.Hostname(), ".")) {
		r.fail("JITSI_URL requires a dedicated HTTPS origin without a path")
	}
	if r.str("JITSI_APP_ID", "") != "" || r.str("JITSI_APP_SECRET_FILE", "") != "" {
		j.AppID = r.required("JITSI_APP_ID")
		j.Secret = r.secretFile("JITSI_APP_SECRET_FILE")
		if strings.ContainsAny(j.AppID, " \t\r\n") {
			r.fail("JITSI_APP_ID must be a single word")
		}
		if j.Secret != "" && len(j.Secret) < 32 {
			r.fail("JITSI_APP_SECRET_FILE must hold at least 32 bytes")
		}
	}
	return j
}
