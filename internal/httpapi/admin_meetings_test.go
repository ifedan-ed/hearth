package httpapi_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/bigbluebutton"
	"hearth/internal/config"
)

const adminMeetings = "/api/v1/admin/meetings"

// meetingServices reads Administration, Meetings' list by service id.
func meetingServices(t *testing.T, r resp) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, s := range r.body["services"].([]any) {
		m := s.(map[string]any)
		out[m["id"].(string)] = m
	}
	if len(out) != 8 {
		t.Fatalf("want the eight meeting services: %s", r.raw)
	}
	return out
}

// TestAdminMeetingsOff: with nothing set up every service is listed off
// with the settings that turn it on, and nothing can be tested. Only an
// admin reads the page.
func TestAdminMeetingsOff(t *testing.T) {
	e := newEnv(t)
	e.user("admin", true, "user")
	e.user("member", false, "user")
	admin, member := e.client(), e.client()
	must(t, admin.signin("admin", pw), 200)
	must(t, member.signin("member", pw), 200)
	must(t, e.client().do("GET", adminMeetings, nil), 401)
	must(t, member.do("GET", adminMeetings, nil), 403)
	must(t, member.do("POST", adminMeetings+"/talk/test", nil), 403)

	list := meetingServices(t, must(t, admin.do("GET", adminMeetings, nil), 200))
	for id, s := range list {
		if s["on"] != false || s["address"] != nil || len(s["settings"].([]any)) == 0 {
			t.Fatalf("%s: want off with its settings: %v", id, s)
		}
	}
	if list["plugnmeet"]["settings"].([]any)[0] != "PLUGNMEET_URL" || list["talk"]["kind"] != "server" || list["zoom"]["kind"] != "account" {
		t.Fatalf("wrong settings or kinds: %v", list)
	}
	if list["webex"]["kind"] != "account" || list["webex"]["settings"].([]any)[0] != "CONFERENCE_WEBEX_CLIENT_ID" {
		t.Fatalf("webex: %v", list["webex"])
	}
	if want := e.base + "/api/v1/meeting-connections/teams/callback"; list["teams"]["callback"] != want {
		t.Fatalf("callback %v, want %s", list["teams"]["callback"], want)
	}
	for _, id := range []string{"talk", "plugnmeet", "bigbluebutton", "jitsi"} {
		if r := must(t, admin.do("POST", adminMeetings+"/"+id+"/test", nil), 404); r.code() != "meeting_service_off" {
			t.Fatalf("%s: %s", id, r.raw)
		}
	}
	// Zoom, Meet and Teams have no server of Hearth's to test.
	must(t, admin.do("POST", adminMeetings+"/zoom/test", nil), 422)
}

// TestAdminMeetings tests each server against a stand-in: one signed,
// read-only call each, the answer's kind and time, never a secret.
func TestAdminMeetings(t *testing.T) {
	const (
		pnmKey    = "sample-plugnmeet-key"
		pnmSecret = "sample-plugnmeet-secret-of-32-bytes!"
		bbbKey    = "sample-bigbluebutton-secret"
	)
	var pnmCalls, lkCalls, bbbCalls atomic.Int32
	pnm := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte(pnmSecret))
		mac.Write(body)
		var in struct {
			RoomID string `json:"room_id"`
		}
		if r.URL.Path != "/auth/room/isRoomActive" || r.Header.Get("API-KEY") != pnmKey ||
			r.Header.Get("HASH-SIGNATURE") != hex.EncodeToString(mac.Sum(nil)) || json.Unmarshal(body, &in) != nil || in.RoomID == "" {
			t.Errorf("unexpected plugNmeet request %s", r.URL.Path)
			http.Error(w, `{"status":false}`, 401)
			return
		}
		pnmCalls.Add(1)
		fmt.Fprint(w, `{"status":true,"status_code":"ROOM_NOT_ACTIVE","msg":"room not active"}`)
	}))
	t.Cleanup(pnm.Close)
	// The BigBlueButton stand-in knows another secret: Hearth's checksum
	// is refused, as a server whose secret was rotated would.
	bbbSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bigbluebutton/api/isMeetingRunning" || r.URL.Query().Get("checksum") == "" {
			t.Errorf("unexpected BigBlueButton request %s", r.URL.Path)
		}
		bbbCalls.Add(1)
		fmt.Fprint(w, `<response><returncode>FAILED</returncode><messageKey>checksumError</messageKey><message>Checksums do not match</message></response>`)
	}))
	t.Cleanup(bbbSrv.Close)
	lk := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/twirp/livekit.RoomService/ListRooms" {
			// Talk's own work (dial-in's check) may ask other things.
			http.Error(w, `{"code":"not_found"}`, 404)
			return
		}
		var c jwt.MapClaims
		_, err := jwt.ParseWithClaims(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), &c, func(*jwt.Token) (any, error) { return []byte(lkSecret), nil })
		video, _ := c["video"].(map[string]any)
		if err != nil || c["iss"] != lkKey || video["roomList"] != true || video["roomAdmin"] != nil || video["roomCreate"] != nil {
			t.Errorf("ListRooms with a wrong token: %v %v", err, c)
			http.Error(w, `{"code":"unauthenticated"}`, 401)
			return
		}
		lkCalls.Add(1)
		fmt.Fprint(w, `{"rooms":[]}`)
	}))
	t.Cleanup(lk.Close)

	// The Jitsi stand-in's certificate is one Hearth does not trust: its
	// test reports the certificate (internal/jitsi tests a trusted one).
	var jitsiCalls atomic.Int32
	jitsiSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jitsiCalls.Add(1)
		fmt.Fprint(w, "<!doctype html><title>Jitsi Meet</title>")
	}))
	t.Cleanup(jitsiSrv.Close)

	roots := x509.NewCertPool()
	roots.AddCert(pnm.Certificate())
	roots.AddCert(bbbSrv.Certificate())
	bbb, err := bigbluebutton.NewWithRoots(bbbSrv.URL, bbbKey, roots)
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(c *config.Config) {
		c.Talk = config.Talk{Enabled: true, SealedCopyDefault: true, Calls: config.Calls{URL: "wss://calls.example.test", APIURL: lk.URL, Key: lkKey, Secret: lkSecret}}
		c.PlugNmeet = config.PlugNmeet{URL: pnm.URL, Key: pnmKey, Secret: pnmSecret, RootCAs: roots}
		c.BigBlueButton = bbb
		c.Jitsi = config.Jitsi{URL: jitsiSrv.URL, AppID: "sample-jitsi-app", Secret: jitsiSecret}
		c.Conferences = meetingRegistrations()
	})
	e.user("admin", true, "user")
	member := e.user("member", false, "user")
	other := e.user("other", false, "user")
	admin := e.client()
	must(t, admin.signin("admin", pw), 200)

	// Two Zoom accounts: one through this server's registration, one
	// left from an earlier one, which no longer works and is not counted.
	reg := meetingRegistrations()[1]
	sum := sha256.Sum256([]byte(strings.Join([]string{string(reg.Provider), reg.ClientID, reg.RedirectURL}, "\x00")))
	current := base64.RawURLEncoding.EncodeToString(sum[:])
	old := strings.Repeat("o", 43)
	for i, row := range []struct {
		user int64
		reg  string
	}{{member.ID, current}, {other.ID, old}} {
		if _, err := e.app.Pool.Exec(t.Context(), `INSERT INTO conference_connections
			(id, user_id, provider, registration, host_id, org_id, email, status, expires_at)
			VALUES ($1, $2, 'zoom', $3, 'host', 'org', 'person@example.org', 'reconnect', $4)`,
			strings.Repeat(fmt.Sprint(i), 43), row.user, row.reg, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}

	r := must(t, admin.do("GET", adminMeetings, nil), 200)
	for _, secret := range []string{lkSecret, pnmKey, pnmSecret, bbbKey, jitsiSecret, "sample-jitsi-app", "private-file-value", "sample-client", "person@example.org"} {
		if strings.Contains(string(r.raw), secret) {
			t.Fatalf("the page carries a secret or an account: %s", r.raw)
		}
	}
	list := meetingServices(t, r)
	if s := list["talk"]; s["on"] != true || s["address"] != "wss://calls.example.test" {
		t.Fatalf("talk: %v", s)
	}
	if s := list["plugnmeet"]; s["on"] != true || s["address"] != pnm.URL {
		t.Fatalf("plugnmeet: %v", s)
	}
	if s := list["bigbluebutton"]; s["on"] != true || s["address"] != bbbSrv.URL {
		t.Fatalf("bigbluebutton: %v", s)
	}
	if s := list["jitsi"]; s["on"] != true || s["address"] != jitsiSrv.URL || s["public"] != nil {
		t.Fatalf("jitsi: %v", s)
	}
	if list["zoom"]["on"] != true || list["zoom"]["people"] != float64(1) || list["teams"]["people"] != nil || list["google_meet"]["on"] != true {
		t.Fatalf("accounts: %v %v %v", list["zoom"], list["google_meet"], list["teams"])
	}

	test := func(id string, ok bool, problem string) {
		t.Helper()
		r := must(t, admin.do("POST", adminMeetings+"/"+id+"/test", nil), 200)
		if r.body["ok"] != ok || (r.body["problem"] == nil) != (problem == "") || (problem != "" && r.body["problem"] != problem) {
			t.Fatalf("%s: %s", id, r.raw)
		}
		for _, secret := range []string{lkSecret, pnmSecret, bbbKey, jitsiSecret, "checksum", "Checksums"} {
			if strings.Contains(string(r.raw), secret) {
				t.Fatalf("%s: the answer carries a secret or the server's words: %s", id, r.raw)
			}
		}
	}
	test("talk", true, "")
	test("plugnmeet", true, "")
	test("bigbluebutton", false, "refused")
	test("jitsi", false, "certificate")
	if pnmCalls.Load() != 1 || lkCalls.Load() != 1 || bbbCalls.Load() != 1 {
		t.Fatalf("want one call each: plugNmeet %d, LiveKit %d, BigBlueButton %d", pnmCalls.Load(), lkCalls.Load(), bbbCalls.Load())
	}
	// Again at once: refused without a call.
	if r := must(t, admin.do("POST", adminMeetings+"/plugnmeet/test", nil), 429); r.code() != "meeting_test_busy" || pnmCalls.Load() != 1 {
		t.Fatalf("a second test went through: %s", r.raw)
	}

	// A server that cannot be reached.
	lk.Close()
	time.Sleep(5 * time.Second) // the test's spacing (meetingTestEvery)
	test("talk", false, "unreachable")
}

// TestAdminMeetingsBalancer: behind a load balancer the connection test
// names the server that is missing from the list, and no more of where it
// was sent; a balancer without a free server is told apart.
func TestAdminMeetingsBalancer(t *testing.T) {
	var free atomic.Bool
	free.Store(true)
	ended := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		room := r.URL.Query().Get("meetingID")
		switch strings.TrimPrefix(r.URL.Path, "/bigbluebutton/api") {
		case "":
			fmt.Fprint(w, `<response><returncode>SUCCESS</returncode><version>2.0</version></response>`)
		case "/isMeetingRunning":
			fmt.Fprint(w, `<response><returncode>SUCCESS</returncode><running>false</running></response>`)
		case "/create":
			if !free.Load() {
				fmt.Fprint(w, `<response><returncode>FAILED</returncode><messageKey>internalError</messageKey><message>Could not find any available servers.</message></response>`)
				return
			}
			fmt.Fprintf(w, `<response><returncode>SUCCESS</returncode><meetingID>%s</meetingID><internalMeetingID>one</internalMeetingID><createTime>1715261728123</createTime></response>`, room)
		case "/join":
			http.Redirect(w, r, "https://bbb2.class.example.org/bigbluebutton/api/join?"+r.URL.RawQuery, http.StatusFound)
		case "/end":
			ended++
			fmt.Fprint(w, `<response><returncode>SUCCESS</returncode></response>`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	bbb, err := bigbluebutton.NewWithRoots(srv.URL, "sample-balancer-secret", roots)
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(c *config.Config) { c.BigBlueButton = bbb })
	e.user("admin", true, "user")
	admin := e.client()
	must(t, admin.signin("admin", pw), 200)
	test := func(problem string, host any) {
		t.Helper()
		r := must(t, admin.do("POST", adminMeetings+"/bigbluebutton/test", nil), 200)
		if r.body["ok"] != false || r.body["problem"] != problem || r.body["host"] != host || strings.Contains(string(r.raw), "checksum") {
			t.Fatalf("%s", r.raw)
		}
	}
	test("joinHost", "bbb2.class.example.org")
	if ended != 1 {
		t.Fatal("the test left its room open")
	}
	free.Store(false)
	time.Sleep(5 * time.Second) // the test's spacing (meetingTestEvery)
	test("busy", nil)
}

// TestAdminMeetingsSave: an admin saves a service the deployment leaves
// off; the secrets are sealed and never shown again, a secret left out is
// kept, the saved settings pass the environment's checks, the change is in
// the audit log by setting name, and it applies at the next start. A
// service the deployment sets up cannot be saved.
func TestAdminMeetingsSave(t *testing.T) {
	const (
		key    = "sample-saved-plugnmeet-key"
		secret = "sample-saved-plugnmeet-secret-32-bytes"
	)
	e := newEnv(t, func(c *config.Config) {
		c.MeetingSources = map[string]string{"bigbluebutton": "env"}
	})
	e.user("admin", true, "user")
	e.user("member", false, "user")
	admin, member := e.client(), e.client()
	must(t, admin.signin("admin", pw), 200)
	must(t, member.signin("member", pw), 200)
	path := adminMeetings + "/plugnmeet"
	values := map[string]any{"values": map[string]string{
		"PLUGNMEET_URL": "https://meet.example.org", "PLUGNMEET_API_KEY_FILE": key, "PLUGNMEET_API_SECRET_FILE": secret}}
	must(t, member.do("PUT", path, values), 403)
	must(t, e.client().do("PUT", path, values), 401)
	must(t, admin.do("PUT", path, values), 204)

	list := meetingServices(t, must(t, admin.do("GET", adminMeetings, nil), 200))
	pnm := list["plugnmeet"]
	saved, _ := pnm["saved"].(map[string]any)
	if pnm["on"] != false || pnm["restart"] != true || saved == nil ||
		saved["values"].(map[string]any)["PLUGNMEET_URL"] != "https://meet.example.org" ||
		fmt.Sprint(saved["secrets"]) != "[PLUGNMEET_API_KEY_FILE PLUGNMEET_API_SECRET_FILE]" {
		t.Fatalf("saved plugNmeet: %v", pnm)
	}
	if len(pnm["fields"].([]any)) != 3 || len(list["talk"]["fields"].([]any)) != 0 {
		t.Fatalf("fields: %v %v", pnm["fields"], list["talk"]["fields"])
	}
	raw := string(must(t, admin.do("GET", adminMeetings, nil), 200).raw)
	if strings.Contains(raw, key) || strings.Contains(raw, secret) {
		t.Fatalf("a saved secret came back: %s", raw)
	}
	var sealed []byte
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT secrets_sealed FROM meeting_settings WHERE service = 'plugnmeet'`).Scan(&sealed); err != nil ||
		strings.Contains(string(sealed), secret) {
		t.Fatal("secrets not sealed", err)
	}

	// A new address alone keeps the secrets; a bad one is refused by the
	// environment's rule, named without a value.
	must(t, admin.do("PUT", path, map[string]any{"values": map[string]string{"PLUGNMEET_URL": "https://meet2.example.org"}}), 204)
	r := must(t, admin.do("PUT", path, map[string]any{"values": map[string]string{"PLUGNMEET_URL": "http://meet.example.org"}}), 422)
	if !strings.Contains(string(r.raw), "PLUGNMEET_URL") || strings.Contains(string(r.raw), secret) {
		t.Fatalf("refusal: %s", r.raw)
	}
	// Taking the secret away leaves plugNmeet unable to start: refused.
	must(t, admin.do("PUT", path, map[string]any{"values": map[string]string{}, "remove": []string{"PLUGNMEET_API_SECRET_FILE"}}), 422)
	must(t, admin.do("PUT", path, map[string]any{"values": map[string]string{"BIGBLUEBUTTON_URL": "https://x.example.org"}}), 422)
	// The deployment's BigBlueButton wins: nothing is saved for it.
	if r := must(t, admin.do("PUT", adminMeetings+"/bigbluebutton", map[string]any{"values": map[string]string{
		"BIGBLUEBUTTON_URL": "https://room.example.org", "BIGBLUEBUTTON_SECRET_FILE": secret}}), 409); r.code() != "meeting_in_deployment" {
		t.Fatalf("deployment's service: %s", r.raw)
	}

	// The next start reads them with the environment's readers.
	loaded, err := e.app.MeetingSettings.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	next := &config.Config{PublicURL: e.cfg.PublicURL}
	if err := next.ApplySavedMeetings(loaded); err != nil || next.PlugNmeet.URL != "https://meet2.example.org" ||
		next.PlugNmeet.Key != key || next.PlugNmeet.Secret != secret || next.MeetingSources["plugnmeet"] != "saved" {
		t.Fatalf("next start: %v %v", err, next.MeetingSources)
	}

	var details string
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT details::text FROM audit_log WHERE action = 'admin.meeting_settings_changed'
		ORDER BY id LIMIT 1`).Scan(&details); err != nil || !strings.Contains(details, "PLUGNMEET_API_SECRET_FILE") || strings.Contains(details, secret) {
		t.Fatalf("audit: %q %v", details, err)
	}

	must(t, admin.do("DELETE", path, nil), 204)
	pnm = meetingServices(t, must(t, admin.do("GET", adminMeetings, nil), 200))["plugnmeet"]
	if pnm["saved"] != nil || pnm["restart"] != nil {
		t.Fatalf("removed: %v", pnm)
	}
	var n int
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = 'admin.meeting_settings_removed'`).Scan(&n); err != nil || n != 1 {
		t.Fatal("removal not audited", err)
	}
}
