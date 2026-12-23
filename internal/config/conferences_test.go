package config

import (
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hearth/internal/bigbluebutton"
	"hearth/internal/conferenceapi"
)

func TestBigBlueButtonConfiguration(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	const secret = "private-example-value"
	data := map[string]string{"/k": key["/k"], "/secret": secret, "/bad": "one\ntwo", "/ca": ca}
	m := base()
	c, err := load(env(m), files(data))
	if err != nil || c.BigBlueButton != nil {
		t.Fatal("enabled by default", err)
	}
	m["PUBLIC_URL"] = "https://hearth.example.org"
	m["BIGBLUEBUTTON_URL"] = "https://room.example.org"
	m["BIGBLUEBUTTON_SECRET_FILE"] = "/secret"
	m["BIGBLUEBUTTON_CA_FILE"] = "/ca"
	m["BIGBLUEBUTTON_JOIN_HOSTS"] = "bbb1.example.org, *.class.example.org"
	c, err = load(env(m), files(data))
	if err != nil || c.BigBlueButton == nil || bigbluebutton.Connect(c.BigBlueButton, nil).Recorder() || c.BigBlueButton.ConnectionID() == "" || c.Talk.Enabled || c.PlugNmeet.URL != "" {
		t.Fatal("invalid provider settings", err)
	}
	if strings.Contains(fmt.Sprintf("%+v %#v", c, c), secret) {
		t.Fatal("printed server secret")
	}
	for _, tc := range []struct{ k, v string }{
		{"BIGBLUEBUTTON_SECRET_FILE", ""}, {"BIGBLUEBUTTON_SECRET_FILE", "/bad"}, {"BIGBLUEBUTTON_SECRET", secret},
		{"BIGBLUEBUTTON_URL", ""}, {"BIGBLUEBUTTON_URL", "https://hearth.example.org.:8443/"},
		{"BIGBLUEBUTTON_URL", "https://room.example.org/api"}, {"BIGBLUEBUTTON_URL", "http://room.example.org"},
		{"BIGBLUEBUTTON_URL", "https://user:pass@room.example.org"}, {"BIGBLUEBUTTON_CA_FILE", "/bad"},
		{"BIGBLUEBUTTON_JOIN_HOSTS", "*.org"}, {"BIGBLUEBUTTON_JOIN_HOSTS", "https://bbb1.example.org"},
	} {
		old := m[tc.k]
		m[tc.k] = tc.v
		if _, err := load(env(m), files(data)); err == nil || !strings.Contains(err.Error(), "BIGBLUEBUTTON_") || strings.Contains(err.Error(), secret) {
			t.Errorf("unsafe setting %s accepted or disclosed", tc.k)
		}
		m[tc.k] = old
	}
}

func TestMeetingConnectionsConfiguration(t *testing.T) {
	m := base()
	const secret = "sample-file-value"
	data := map[string]string{"/k": key["/k"], "/valid": secret + "\n"}
	read := files(data)
	c, err := load(env(m), read)
	if err != nil || c.Conferences != nil {
		t.Fatal("meeting accounts enabled by default")
	}
	m["PUBLIC_URL"] = "https://hearth.example.org:8443/"
	for i, name := range []string{"GOOGLE", "ZOOM", "MICROSOFT", "WEBEX"} {
		prefix := "CONFERENCE_" + name + "_CLIENT_"
		m[prefix+"ID"], m[prefix+"SECRET_FILE"] = name+"-app", "/valid"
		c, err = load(env(m), read)
		if err != nil || len(c.Conferences) != i+1 || c.Talk.Enabled || c.PlugNmeet.URL != "" {
			t.Fatalf("%s registration failed or changed another service", name)
		}
		reg := c.Conferences[i]
		want := []conferenceapi.Provider{conferenceapi.GoogleMeet, conferenceapi.Zoom, conferenceapi.Teams, conferenceapi.Webex}[i]
		if reg.Provider != want || reg.ClientID != name+"-app" || reg.ClientSecret != secret ||
			reg.RedirectURL != "https://hearth.example.org:8443/api/v1/meeting-connections/"+string(want)+"/callback" {
			t.Fatalf("wrong %s registration or callback", name)
		}
	}
	if strings.Contains(fmt.Sprintf("%+v %#v", c, c), secret) {
		t.Fatal("formatted configuration revealed provider secrets")
	}
}

func TestMeetingConnectionsRefusePartialOrUnsafeSettings(t *testing.T) {
	const prefix = "CONFERENCE_ZOOM_CLIENT_"
	const secret = "sample-file-value"
	read := files(map[string]string{"/k": key["/k"], "/valid": secret, "/bad": secret + "\nsecond", "/blank": " "})
	for _, trial := range []struct{ field, value, want string }{
		{prefix + "ID", "", prefix + "ID"},
		{prefix + "ID", "invalid:client", prefix + "ID"},
		{prefix + "ID", secret, prefix + "ID"},
		{prefix + "SECRET_FILE", "", prefix + "SECRET_FILE"},
		{prefix + "SECRET_FILE", "/bad", prefix + "SECRET_FILE"},
		{prefix + "SECRET_FILE", "/blank", prefix + "SECRET_FILE"},
		{prefix + "SECRET_FILE", "/missing", prefix + "SECRET_FILE"},
		{prefix + "SECRET", secret, prefix + "SECRET_FILE"},
		{"PUBLIC_URL", "http://localhost:3000", "PUBLIC_URL"},
		{"PUBLIC_URL", "https://hearth.example.org/#test", "PUBLIC_URL"},
		{"PUBLIC_URL", "https://someone:password@hearth.example.org", "PUBLIC_URL"},
		{"PUBLIC_URL", "https://hearth.example.org?", "PUBLIC_URL"},
	} {
		m := base()
		m[prefix+"ID"], m[prefix+"SECRET_FILE"] = "sample-id", "/valid"
		m[trial.field] = trial.value
		if _, err := load(env(m), read); err == nil || !strings.Contains(err.Error(), trial.want) ||
			strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "someone:password") {
			t.Errorf("%s was accepted or its value was exposed", trial.field)
		}
	}
}
