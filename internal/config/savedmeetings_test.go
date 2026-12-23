package config

import (
	"fmt"
	"strings"
	"testing"

	"hearth/internal/conferenceapi"
)

// TestSavedMeetings: what an admin saved is read by the environment's
// readers, applied only to services the environment leaves off, and a
// bad saved service stays off without naming a value.
func TestSavedMeetings(t *testing.T) {
	m := base()
	m["PUBLIC_URL"] = "https://hearth.example.org"
	m["BIGBLUEBUTTON_URL"] = "https://room.example.org"
	m["BIGBLUEBUTTON_SECRET_FILE"] = "/secret"
	c, err := load(env(m), files(map[string]string{"/k": key["/k"], "/secret": "env-secret"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.MeetingSources["bigbluebutton"] != "env" || c.MeetingSources["plugnmeet"] != "" {
		t.Fatalf("sources %v", c.MeetingSources)
	}
	const secret = "a-saved-secret-of-at-least-32-bytes!"
	saved := map[string]map[string]string{
		"plugnmeet": {"PLUGNMEET_URL": "https://meet.example.org", "PLUGNMEET_API_KEY_FILE": "key", "PLUGNMEET_API_SECRET_FILE": secret},
		// The environment's BigBlueButton wins over a saved one.
		"bigbluebutton": {"BIGBLUEBUTTON_URL": "https://other.example.org", "BIGBLUEBUTTON_SECRET_FILE": secret},
		"zoom":          {"CONFERENCE_ZOOM_CLIENT_ID": "client", "CONFERENCE_ZOOM_CLIENT_SECRET_FILE": secret},
		// On Hearth's own host: refused, and stays off.
		"jitsi": {"JITSI_URL": "https://hearth.example.org:8443"},
	}
	err = c.ApplySavedMeetings(saved)
	if err == nil || !strings.Contains(err.Error(), "jitsi: JITSI_URL") || strings.Contains(err.Error(), secret) {
		t.Fatalf("bad saved service not named: %v", err)
	}
	if c.PlugNmeet.URL != "https://meet.example.org" || c.PlugNmeet.Secret != secret || c.MeetingSources["plugnmeet"] != "saved" {
		t.Fatalf("plugNmeet not applied: %v", c.MeetingSources)
	}
	if c.BigBlueButton.Origin() != "https://room.example.org" || c.MeetingSources["bigbluebutton"] != "env" {
		t.Fatal("a saved service replaced the environment's")
	}
	if !c.Registered(conferenceapi.Zoom) || c.Registered(conferenceapi.Teams) || c.Jitsi.URL != "" {
		t.Fatalf("registrations %v, jitsi %q", c.MeetingSources, c.Jitsi.URL)
	}
	if strings.Contains(fmt.Sprintf("%+v %#v", c, c), secret) {
		t.Fatal("printed a saved secret")
	}

	// The save's own check: the same rules, the setting named, no value.
	for _, tc := range []struct {
		service string
		values  map[string]string
		want    string
	}{
		{"plugnmeet", map[string]string{"PLUGNMEET_URL": "http://meet.example.org", "PLUGNMEET_API_KEY_FILE": "k", "PLUGNMEET_API_SECRET_FILE": secret}, "PLUGNMEET_URL"},
		{"plugnmeet", map[string]string{"PLUGNMEET_URL": "https://meet.example.org", "PLUGNMEET_API_KEY_FILE": "k", "PLUGNMEET_API_SECRET_FILE": "short"}, "PLUGNMEET_API_SECRET_FILE"},
		{"bigbluebutton", map[string]string{"BIGBLUEBUTTON_URL": "https://room.example.org"}, "BIGBLUEBUTTON_SECRET_FILE"},
		{"bigbluebutton", map[string]string{"BIGBLUEBUTTON_URL": "https://room.example.org", "BIGBLUEBUTTON_SECRET_FILE": secret, "BIGBLUEBUTTON_JOIN_HOSTS": "*"}, "BIGBLUEBUTTON_JOIN_HOSTS"},
		{"jitsi", map[string]string{"JITSI_URL": "https://meet.example.org", "JITSI_APP_ID": "hearth"}, "JITSI_APP_SECRET_FILE"},
		{"zoom", map[string]string{"CONFERENCE_ZOOM_CLIENT_ID": "client"}, "CONFERENCE_ZOOM_CLIENT_SECRET_FILE"},
	} {
		err := c.CheckSavedMeeting(tc.service, tc.values)
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "short") {
			t.Errorf("%s: %v", tc.service, err)
		}
	}
	if err := c.CheckSavedMeeting("jitsi", map[string]string{"JITSI_URL": "https://meet.jit.si"}); err != nil {
		t.Fatal(err)
	}
	if err := c.CheckSavedMeeting("talk", map[string]string{"TALK": "true"}); err == nil {
		t.Fatal("Talk's LiveKit saved from the page")
	}
}

// TestJitsiConfiguration: JITSI_URL alone, or with the app id and its
// secret's file together; meet.jit.si is known as public.
func TestJitsiConfiguration(t *testing.T) {
	const secret = "a-jitsi-app-secret-of-32-bytes-or-more"
	data := map[string]string{"/k": key["/k"], "/secret": secret}
	m := base()
	m["PUBLIC_URL"] = "https://hearth.example.org"
	m["JITSI_URL"] = "https://meet.jit.si/"
	c, err := load(env(m), files(data))
	if err != nil || c.Jitsi.URL != "https://meet.jit.si" || !c.Jitsi.Public() || c.Jitsi.Secret != "" || c.MeetingSources["jitsi"] != "env" {
		t.Fatal("public Jitsi", err, c.Jitsi)
	}
	m["JITSI_URL"], m["JITSI_APP_ID"], m["JITSI_APP_SECRET_FILE"] = "https://jitsi.example.org", "hearth", "/secret"
	if c, err = load(env(m), files(data)); err != nil || c.Jitsi.Public() || c.Jitsi.AppID != "hearth" || c.Jitsi.Secret != secret {
		t.Fatal("token Jitsi", err)
	}
	for _, tc := range []struct{ k, v string }{
		{"JITSI_APP_ID", ""}, {"JITSI_APP_SECRET_FILE", ""}, {"JITSI_APP_SECRET", secret},
		{"JITSI_URL", "http://jitsi.example.org"}, {"JITSI_URL", "https://jitsi.example.org/room"},
		{"JITSI_URL", "https://hearth.example.org:444"},
	} {
		old := m[tc.k]
		m[tc.k] = tc.v
		if _, err := load(env(m), files(data)); err == nil || !strings.Contains(err.Error(), "JITSI_") || strings.Contains(err.Error(), secret) {
			t.Errorf("unsafe setting %s=%q accepted or disclosed: %v", tc.k, tc.v, err)
		}
		m[tc.k] = old
	}
}
