package config

import (
	"crypto/x509"
	"net/url"
	"strings"

	"hearth/internal/bigbluebutton"
	"hearth/internal/conferenceapi"
)

// Each provider has a distinct, fixed callback on the configured Hearth
// origin. Never build a redirect from request headers or a return URL.
func (r *reader) conferences(public *url.URL) []conferenceapi.OAuthConfig {
	var out []conferenceapi.OAuthConfig
	type registration struct{ id, secret string }
	pair := func(id, secret string) registration { return registration{id, secret} }
	for _, reg := range []struct {
		provider conferenceapi.Provider
		registration
	}{
		{conferenceapi.GoogleMeet, pair("CONFERENCE_GOOGLE_CLIENT_ID", "CONFERENCE_GOOGLE_CLIENT_SECRET_FILE")},
		{conferenceapi.Zoom, pair("CONFERENCE_ZOOM_CLIENT_ID", "CONFERENCE_ZOOM_CLIENT_SECRET_FILE")},
		{conferenceapi.Teams, pair("CONFERENCE_MICROSOFT_CLIENT_ID", "CONFERENCE_MICROSOFT_CLIENT_SECRET_FILE")},
		{conferenceapi.Webex, pair("CONFERENCE_WEBEX_CLIENT_ID", "CONFERENCE_WEBEX_CLIENT_SECRET_FILE")},
	} {
		if r.str(strings.TrimSuffix(reg.secret, "_FILE"), "") != "" {
			r.fail("use %s for the client secret", reg.secret)
		}
		if r.str(reg.id, "") == "" && r.str(reg.secret, "") == "" {
			continue
		}
		cfg := conferenceapi.OAuthConfig{
			Provider:     reg.provider,
			ClientID:     r.required(reg.id),
			ClientSecret: r.secretFile(reg.secret),
			RedirectURL:  conferenceapi.CallbackURL(public, reg.provider),
		}
		switch {
		case public.Scheme != "https" || public.User != nil || public.Fragment != "" || public.ForceQuery:
			r.fail("PUBLIC_URL must be an HTTPS origin for meeting connections")
		case cfg.ClientID == "" || cfg.ClientSecret == "":
			// required and secretFile reported the missing settings.
		case cfg.Validate() != nil:
			r.fail("check %s, %s and PUBLIC_URL for meeting connections", reg.id, reg.secret)
		default:
			out = append(out, cfg)
		}
	}
	return out
}

// bigBlueButton is independent of Talk, plugNmeet and personal accounts.
// Refuse Hearth's own cookie host even on a different port.
func (r *reader) bigBlueButton(public *url.URL) *bigbluebutton.Client {
	const key = "BIGBLUEBUTTON_SECRET_FILE"
	if r.str(strings.TrimSuffix(key, "_FILE"), "") != "" {
		r.fail("use BIGBLUEBUTTON_SECRET_FILE for the server secret")
	}
	ca := r.str("BIGBLUEBUTTON_CA_FILE", "")
	if ca == "" && r.str("BIGBLUEBUTTON_URL", "") == "" && r.str("BIGBLUEBUTTON_SECRET_FILE", "") == "" {
		return nil
	}
	origin := r.required("BIGBLUEBUTTON_URL")
	secret := r.secretFile("BIGBLUEBUTTON_SECRET_FILE")
	var roots *x509.CertPool
	if ca != "" {
		bytes, err := r.readFile(ca)
		roots = meetingRoots(bytes)
		if err != nil || roots == nil {
			r.fail("BIGBLUEBUTTON_CA_FILE must contain one or more PEM CA certificates")
			return nil
		}
	}
	u, err := url.Parse(origin)
	if err != nil || strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), strings.TrimSuffix(public.Hostname(), ".")) {
		r.fail("BIGBLUEBUTTON_URL requires a dedicated HTTPS origin without a path")
		return nil
	}
	client, err := bigbluebutton.NewWithRoots(origin, secret, roots)
	if err != nil {
		r.fail("check BIGBLUEBUTTON_URL and BIGBLUEBUTTON_SECRET_FILE")
		return nil
	}
	client.SetRecorder(r.bool("BIGBLUEBUTTON_RECORDING", false))
	hosts, err := bigbluebutton.JoinHosts(r.str("BIGBLUEBUTTON_JOIN_HOSTS", ""))
	if err != nil {
		r.fail("BIGBLUEBUTTON_JOIN_HOSTS takes server names, or *.example.org for those below a name, separated by commas")
		return nil
	}
	client.SetJoinHosts(hosts, public.Hostname())
	return client
}

// MeetingSettings names the settings that turn on each meeting service,
// keyed as Administration, Meetings names the services: what that page
// lists for a service not set up. The optional ones (a CA bundle) are
// left out. Kept beside the readers above and Calls' (config.go), which
// read exactly these.
var MeetingSettings = map[string][]string{
	"talk":          {"TALK", "CALLS_LIVEKIT_URL", "CALLS_LIVEKIT_API_URL", "CALLS_LIVEKIT_KEY", "CALLS_LIVEKIT_SECRET"},
	"plugnmeet":     {"PLUGNMEET_URL", "PLUGNMEET_API_KEY_FILE", "PLUGNMEET_API_SECRET_FILE"},
	"bigbluebutton": {"BIGBLUEBUTTON_URL", "BIGBLUEBUTTON_SECRET_FILE"},
	"zoom":          {"CONFERENCE_ZOOM_CLIENT_ID", "CONFERENCE_ZOOM_CLIENT_SECRET_FILE"},
	"google_meet":   {"CONFERENCE_GOOGLE_CLIENT_ID", "CONFERENCE_GOOGLE_CLIENT_SECRET_FILE"},
	"teams":         {"CONFERENCE_MICROSOFT_CLIENT_ID", "CONFERENCE_MICROSOFT_CLIENT_SECRET_FILE"},
	"webex":         {"CONFERENCE_WEBEX_CLIENT_ID", "CONFERENCE_WEBEX_CLIENT_SECRET_FILE"},
	"jitsi":         {"JITSI_URL"},
}
