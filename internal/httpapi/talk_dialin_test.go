package httpapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/talk"
	"hearth/internal/testenv"
)

// Phone dial-in to meetings (internal/talk dialin.go): the SIP trunk and
// dispatch rule Hearth keeps in LiveKit; each meeting's PIN on its page and
// in its event; the dial-in agent's requests (signed with the key pair):
// a wrong PIN, the right one making a guest who knocks in the lobby, let
// in with a token for the call under that guest, turned away, the door
// open, the meeting over; and the one control, PIN tries per caller.
// talk_dialin_chain_test.go runs the same with LiveKit, its SIP service,
// the agent and a phone for real.

// sipStandIn answers LiveKit's RoomService as callsEnv's does (accepting
// everything) and its SIP service's trunks and dispatch rules, kept in
// memory.
type sipStandIn struct {
	mu     sync.Mutex
	trunks []map[string]any
	rules  []map[string]any
	n      int
}

func (s *sipStandIn) serve(w http.ResponseWriter, r *http.Request) {
	var c jwt.MapClaims
	if _, err := jwt.ParseWithClaims(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), &c,
		func(*jwt.Token) (any, error) { return []byte(lkSecret), nil }); err != nil {
		http.Error(w, "refused", 401)
		return
	}
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in)
	method, sip := strings.CutPrefix(r.URL.Path, "/twirp/livekit.SIP/")
	if !sip {
		_, _ = io.WriteString(w, "{}")
		return
	}
	if g, _ := c["sip"].(map[string]any); g["admin"] != true {
		http.Error(w, "refused", 401)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]any{}
	switch method {
	case "ListSIPInboundTrunk":
		out["items"] = s.trunks
	case "ListSIPDispatchRule":
		out["items"] = s.rules
	case "CreateSIPInboundTrunk":
		t := in["trunk"].(map[string]any)
		s.n++
		t["sip_trunk_id"] = fmt.Sprintf("ST_%d", s.n)
		s.trunks = append(s.trunks, t)
		out = t
	case "CreateSIPDispatchRule":
		d := in["dispatch_rule"].(map[string]any)
		s.n++
		d["sip_dispatch_rule_id"] = fmt.Sprintf("SDR_%d", s.n)
		s.rules = append(s.rules, d)
		out = d
	case "DeleteSIPTrunk":
		s.trunks = without(s.trunks, "sip_trunk_id", in["sip_trunk_id"])
	case "DeleteSIPDispatchRule":
		s.rules = without(s.rules, "sip_dispatch_rule_id", in["sip_dispatch_rule_id"])
	default:
		http.Error(w, "unknown", 404)
		return
	}
	_ = json.NewEncoder(w).Encode(out)
}

func without(items []map[string]any, key string, id any) []map[string]any {
	var out []map[string]any
	for _, it := range items {
		if it[key] != id {
			out = append(out, it)
		}
	}
	return out
}

// state is what the stand-in holds, as text a test compares.
func (s *sipStandIn) state() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, _ := json.Marshal(map[string]any{"trunks": s.trunks, "rules": s.rules})
	return string(raw)
}

var usNumber = talk.DialNumber{Label: "United States", Number: "+15550100000"}

// dialInBody is the admins' dial-in as Administration > Talk sends it.
var dialInBody = map[string]any{
	"numbers":        []map[string]string{{"label": "United States", "number": "+1 555 010 0000"}, {"label": "Nigeria", "number": "+2342012345678"}},
	"trunkAddresses": []string{"192.0.2.10"},
}

// dialInAdmin is a signed-in admin who has just confirmed their password
// (the dial-in settings are AdminFresh).
func dialInAdmin(t *testing.T, e *env) *client {
	t.Helper()
	e.user("root", true, "user")
	admin := e.client()
	must(t, admin.signin("root", pw), 200)
	must(t, admin.do("POST", "/api/v1/auth/confirm", map[string]any{"password": pw}), 200)
	return admin
}

// dialInEnv is a server with calls on a LiveKit stand-in that keeps SIP
// settings, and dial-in set by an admin (two numbers, one address).
func dialInEnv(t *testing.T) (*env, *sipStandIn) {
	lk := &sipStandIn{}
	srv := httptest.NewServer(http.HandlerFunc(lk.serve))
	t.Cleanup(srv.Close)
	e := newEnv(t, func(c *config.Config) {
		c.Talk = config.Talk{Enabled: true, SealedCopyDefault: true,
			Calls: config.Calls{URL: "wss://calls.example.test", APIURL: srv.URL, Key: lkKey, Secret: lkSecret}}
	})
	must(t, dialInAdmin(t, e).do("PUT", "/api/v1/admin/talk/dialin", dialInBody), 200)
	return e, lk
}

// agentAsk is the dial-in agent's request: no session, no Origin, signed
// with secret over the body. It gives the status and the state answered.
func agentAsk(t *testing.T, e *env, what, secret string, body map[string]string) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	sum := sha256.Sum256(raw)
	tok, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"iss": lkKey, "exp": time.Now().Add(time.Minute).Unix(),
		"sha256": base64.StdEncoding.EncodeToString(sum[:])}).SignedString([]byte(secret))
	req, _ := http.NewRequest("POST", e.base+"/api/v1/talk/dialin/"+what, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/webhook+json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

// phone is one caller as the agent names them to Hearth.
type phone struct{ room, identity, name string }

func (p phone) pin(t *testing.T, e *env, pin string) map[string]any {
	t.Helper()
	code, out := agentAsk(t, e, "pin", lkSecret, map[string]string{"room": p.room, "identity": p.identity, "name": p.name, "pin": pin})
	if code != 200 {
		t.Fatalf("pin: %d %v", code, out)
	}
	return out
}

func (p phone) wait(t *testing.T, e *env) map[string]any {
	t.Helper()
	code, out := agentAsk(t, e, "wait", lkSecret, map[string]string{"room": p.room, "identity": p.identity, "name": p.name})
	if code != 200 {
		t.Fatalf("wait: %d %v", code, out)
	}
	return out
}

func TestTalkDialIn(t *testing.T) {
	e, lk := dialInEnv(t)
	a := newTalker(t, e, "alice")
	e.setProfile("alice", "Alice Organiser", "alice@example.org")

	// LiveKit's SIP settings: one trunk for the numbers, only from the
	// provider's address, and one rule that puts each caller alone in a
	// waiting room under a hash of their number. A second run changes
	// nothing.
	if err := e.app.Talk.EnsureDialIn(t.Context()); err != nil {
		t.Fatal(err)
	}
	first := lk.state()
	want := `{"rules":[{"hide_phone_number":true,"name":"hearth-dialin","rule":{"dispatch_rule_individual":{"room_prefix":"hearth-dial"}},"sip_dispatch_rule_id":"SDR_2","trunk_ids":["ST_1"]}],` +
		`"trunks":[{"allowed_addresses":["192.0.2.10/32"],"name":"hearth-dialin","numbers":["+15550100000","+2342012345678"],"sip_trunk_id":"ST_1"}]}`
	if first != want {
		t.Fatalf("LiveKit's SIP settings:\n%s\nwant\n%s", first, want)
	}
	if err := e.app.Talk.EnsureDialIn(t.Context()); err != nil || lk.state() != first {
		t.Fatalf("a second run changed them: %v\n%s", err, lk.state())
	}
	// A trunk of Hearth's that no longer matches (a number changed by
	// hand) is replaced, and the rule follows the new trunk.
	lk.mu.Lock()
	lk.trunks[0]["numbers"] = []any{"+15550109999"}
	lk.mu.Unlock()
	if err := e.app.Talk.EnsureDialIn(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s := lk.state(); !strings.Contains(s, `"ST_3"`) || !strings.Contains(s, `"trunk_ids":["ST_3"]`) || strings.Contains(s, "ST_1") || strings.Contains(s, "+15550109999") {
		t.Fatalf("not replaced: %s", s)
	}

	// An event's meeting: its description says how to join by phone, and
	// its page shows the numbers and the nine-digit PIN to anyone with the
	// link.
	cals := must(t, a.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)
	cal := int(cals[0].(map[string]any)["id"].(float64))
	day := time.Now().UTC().AddDate(0, 0, 1).Format("2006-01-02")
	ev := must(t, a.do("POST", fmt.Sprintf("/api/v1/pim/calendars/%d/events", cal), map[string]any{"title": "Planning", "start": day + "T10:00:00",
		"end": day + "T11:00:00", "timeZone": "UTC", "talkMeeting": "new"}), 201).body
	tok := ev["talkMeeting"].(string)
	meet := "/api/v1/talk/meet/" + tok
	dial := must(t, e.client().do("GET", meet, nil), 200).body["dialIn"].(map[string]any)
	pin, _ := dial["pin"].(string)
	nums, _ := json.Marshal(dial["numbers"])
	if !regexp.MustCompile(`^[0-9]{9}$`).MatchString(pin) || string(nums) != `[{"label":"United States","number":"+15550100000"},{"label":"Nigeria","number":"+2342012345678"}]` {
		t.Fatalf("dial-in on the page: %v", dial)
	}
	line := "Join by phone: +15550100000 (United States) or +2342012345678 (Nigeria), PIN " + talk.GroupPin(pin) + " then #"
	if d := ev["description"].(string); d != "Join the Talk meeting: "+e.base+"/meet/"+tok+"\n"+line {
		t.Fatalf("description: %q", d)
	}

	// The agent's requests are signed with LiveKit's key pair; others are
	// refused, and so is a room or identity not of dial-in.
	caller := phone{room: "hearth-dial_0001_AbC", identity: "sip_0123456789abcdef", name: "Phone 0001"}
	if code, _ := agentAsk(t, e, "pin", "another secret of thirty-two characters!", map[string]string{"room": caller.room, "identity": caller.identity, "pin": pin}); code != 401 {
		t.Fatalf("unsigned: %d", code)
	}
	if code, _ := agentAsk(t, e, "pin", lkSecret, map[string]string{"room": "hearth-call-1", "identity": caller.identity, "pin": pin}); code != 422 {
		t.Fatalf("not a waiting room: %d", code)
	}

	// A wrong PIN, then the right one: a guest named by the last digits,
	// waiting in the lobby, which the organiser sees.
	if r := caller.pin(t, e, "000000000"); r["state"] != "wrong" {
		t.Fatalf("wrong PIN: %v", r)
	}
	if r := caller.pin(t, e, pin); r["state"] != "waiting" || r["join"] != nil {
		t.Fatalf("right PIN: %v", r)
	}
	waiting := must(t, a.do("GET", meet, nil), 200).body["waiting"].([]any)
	if len(waiting) != 1 || waiting[0].(map[string]any)["name"] != "Phone ···0001" {
		t.Fatalf("lobby: %v", waiting)
	}
	who := int64(waiting[0].(map[string]any)["who"].(float64))
	if who >= 0 {
		t.Fatalf("a phone caller is a guest: %d", who)
	}
	if r := caller.wait(t, e); r["state"] != "waiting" {
		t.Fatalf("knock: %v", r)
	}
	// Let in: the next knock carries the call to join under the guest.
	must(t, a.do("POST", meet+"/lobby", map[string]any{"who": []int64{who}, "admit": true}), 200)
	r := caller.wait(t, e)
	join, _ := r["join"].(map[string]any)
	if r["state"] != "in" || join == nil {
		t.Fatalf("let in: %v", r)
	}
	sub, name := lkSubject(t, join["token"].(string))
	if sub != fmt.Sprint(who) || name != "Phone ···0001" || join["call"].(map[string]any)["id"] == nil {
		t.Fatalf("join: %s %q %v", sub, name, join)
	}

	// Another caller turned away.
	other := phone{room: "hearth-dial_0002_XyZ", identity: "sip_fedcba9876543210", name: "Phone 0002"}
	if r := other.pin(t, e, pin); r["state"] != "waiting" {
		t.Fatalf("second caller: %v", r)
	}
	must(t, a.do("POST", meet+"/lobby", map[string]any{"admit": false}), 200)
	if r := other.wait(t, e); r["state"] != "refused" {
		t.Fatalf("turned away: %v", r)
	}

	// The door open: a caller with the PIN comes straight in.
	must(t, a.do("PUT", meet+"/door", map[string]any{"open": true}), 200)
	third := phone{room: "hearth-dial_0003_Q", identity: "sip_00000000000000aa", name: "Phone"}
	if r := third.pin(t, e, pin); r["state"] != "in" || r["join"] == nil {
		t.Fatalf("door open: %v", r)
	}
	if _, name := lkSubject(t, third.pin(t, e, pin)["join"].(map[string]any)["token"].(string)); name != "Phone" {
		t.Fatalf("a number with no digits shown: %q", name)
	}

	// The meeting ended: those waiting hear so, its PIN finds nothing.
	must(t, a.do("POST", meet+"/end", nil), 204)
	if r := caller.wait(t, e); r["state"] != "ended" {
		t.Fatalf("after the end: %v", r)
	}
	if r := third.pin(t, e, pin); r["state"] != "wrong" {
		t.Fatalf("an ended meeting's PIN: %v", r)
	}
	if v := must(t, a.do("GET", meet, nil), 200).body; v["dialIn"] != nil {
		t.Fatalf("an ended meeting shows its PIN: %v", v["dialIn"])
	}
}

// The one control: DialInTries PIN tries an hour per caller (the hash of
// their number), the right PIN included; another caller is not held up.
func TestTalkDialInTries(t *testing.T) {
	e, _ := dialInEnv(t)
	a := newTalker(t, e, "alice")
	m, err := e.app.Talk.CreateMeeting(t.Context(), a.p.User, "Standup", time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	pin := must(t, a.do("GET", "/api/v1/talk/meet/"+m.Token, nil), 200).body["dialIn"].(map[string]any)["pin"].(string)
	guesser := phone{room: "hearth-dial_6666_a", identity: "sip_6666666666666666", name: "Phone 6666"}
	for i := range talk.DialInTries {
		if r := guesser.pin(t, e, fmt.Sprintf("%09d", i)); r["state"] != "wrong" {
			t.Fatalf("try %d: %v", i, r)
		}
	}
	if r := guesser.pin(t, e, pin); r["state"] != "blocked" {
		t.Fatalf("past the tries: %v", r)
	}
	if r := (phone{room: "hearth-dial_7777_b", identity: "sip_7777777777777777", name: "Phone 7777"}).pin(t, e, pin); r["state"] != "waiting" {
		t.Fatalf("another caller: %v", r)
	}
}

// TestTalkDialInOff: with calls set up but no dial-in numbers (the
// deployment until an admin enters a telephone number), nothing of dial-in
// shows or runs: no PIN on a meeting's page or in its event, no PIN even
// drawn, LiveKit never asked for SIP settings (the SIP service may not
// run at all), and the agent's routes answer as if absent.
func TestTalkDialInOff(t *testing.T) {
	e, _ := callsEnv(t)
	a := newTalker(t, e, "alice")
	if d := must(t, dialInAdmin(t, e).do("GET", "/api/v1/admin/talk/dialin", nil), 200).body; d["calls"] != true ||
		len(d["numbers"].([]any)) != 0 || len(d["trunkAddresses"].([]any)) != 0 {
		t.Fatalf("dial-in before an admin sets it: %v", d)
	}
	m, err := e.app.Talk.CreateMeeting(t.Context(), a.p.User, "Standup", time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if v := must(t, a.do("GET", "/api/v1/talk/meet/"+m.Token, nil), 200).body; v["dialIn"] != nil {
		t.Fatalf("a PIN without dial-in: %v", v["dialIn"])
	}
	// An event's meeting: the description has the link and nothing about
	// phones.
	cals := must(t, a.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)
	cal := int(cals[0].(map[string]any)["id"].(float64))
	day := time.Now().UTC().AddDate(0, 0, 1).Format("2006-01-02")
	ev := must(t, a.do("POST", fmt.Sprintf("/api/v1/pim/calendars/%d/events", cal), map[string]any{"title": "Planning", "start": day + "T10:00:00",
		"end": day + "T11:00:00", "timeZone": "UTC", "talkMeeting": "new"}), 201).body
	tok := ev["talkMeeting"].(string)
	if d := ev["description"].(string); d != "Join the Talk meeting: "+e.base+"/meet/"+tok {
		t.Fatalf("description without dial-in: %q", d)
	}
	if v := must(t, e.client().do("GET", "/api/v1/talk/meet/"+tok, nil), 200).body; v["dialIn"] != nil {
		t.Fatalf("a PIN on the event's meeting: %v", v["dialIn"])
	}
	var pins int
	if err := e.app.Pool.QueryRow(t.Context(), "SELECT count(*) FROM talk_meeting_pins").Scan(&pins); err != nil || pins != 0 {
		t.Fatalf("PINs drawn without dial-in: %d %v", pins, err)
	}
	// callsEnv's LiveKit refuses SIP requests (no room grant), so a nil
	// here means none was made.
	if err := e.app.Talk.EnsureDialIn(t.Context()); err != nil {
		t.Fatalf("SIP settings asked for without dial-in: %v", err)
	}
	if code, _ := agentAsk(t, e, "pin", lkSecret, map[string]string{"room": "hearth-dial_1_a", "identity": "sip_ab", "pin": "123456789"}); code != 404 {
		t.Fatalf("dial-in off: %d", code)
	}
	if code, _ := agentAsk(t, e, "wait", lkSecret, map[string]string{"room": "hearth-dial_1_a", "identity": "sip_ab"}); code != 404 {
		t.Fatalf("dial-in off, wait: %d", code)
	}
}

// TestTalkDialInAdmin: Administration > Talk sets dial-in without a
// restart. Only admins, with a fresh password; numbers and addresses
// both or neither, checked and tidied. Set, a meeting made before shows
// the numbers and its PIN at once, and LiveKit has the trunk; emptied,
// the page shows nothing again, LiveKit's trunk and rule are taken away
// and the agent's routes are gone. Each change is in the audit log.
func TestTalkDialInAdmin(t *testing.T) {
	lk := &sipStandIn{}
	srv := httptest.NewServer(http.HandlerFunc(lk.serve))
	t.Cleanup(srv.Close)
	e := newEnv(t, func(c *config.Config) {
		c.Talk = config.Talk{Enabled: true, SealedCopyDefault: true,
			Calls: config.Calls{URL: "wss://calls.example.test", APIURL: srv.URL, Key: lkKey, Secret: lkSecret}}
	})
	admin := dialInAdmin(t, e)
	a := newTalker(t, e, "alice")
	m, err := e.app.Talk.CreateMeeting(t.Context(), a.p.User, "Standup", time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	meet := "/api/v1/talk/meet/" + m.Token
	if v := must(t, e.client().do("GET", meet, nil), 200).body; v["dialIn"] != nil {
		t.Fatalf("dial-in before it is set: %v", v["dialIn"])
	}

	must(t, a.do("PUT", "/api/v1/admin/talk/dialin", dialInBody), 403)
	for name, body := range map[string]map[string]any{
		"not E.164":      {"numbers": []map[string]string{{"label": "US", "number": "5550100000"}}, "trunkAddresses": []string{"192.0.2.10"}},
		"no label":       {"numbers": []map[string]string{{"label": " ", "number": "+15550100000"}}, "trunkAddresses": []string{"192.0.2.10"}},
		"twice":          {"numbers": []map[string]string{{"label": "A", "number": "+15550100000"}, {"label": "B", "number": "+1 555 010 0000"}}, "trunkAddresses": []string{"192.0.2.10"}},
		"no addresses":   {"numbers": []map[string]string{{"label": "US", "number": "+15550100000"}}, "trunkAddresses": []string{}},
		"no numbers":     {"numbers": []map[string]string{}, "trunkAddresses": []string{"192.0.2.10"}},
		"not an address": {"numbers": []map[string]string{{"label": "US", "number": "+15550100000"}}, "trunkAddresses": []string{"twilio.example"}},
		"whole internet": {"numbers": []map[string]string{{"label": "US", "number": "+15550100000"}}, "trunkAddresses": []string{"0.0.0.0/0"}},
	} {
		if r := admin.do("PUT", "/api/v1/admin/talk/dialin", body); r.status != 422 {
			t.Errorf("%s: %d %v", name, r.status, r.body)
		}
	}

	// Set: tidied as stored, the meeting's page shows it now, LiveKit has
	// Hearth's trunk for the numbers from the address.
	set := must(t, admin.do("PUT", "/api/v1/admin/talk/dialin", map[string]any{
		"numbers":        []map[string]string{{"label": " United States ", "number": "+1 555 010 0000"}},
		"trunkAddresses": []string{"54.172.60.0/30", "54.172.60.1/30", " 192.0.2.10 "},
	}), 200).body
	if got, _ := json.Marshal(set); string(got) != `{"numbers":[{"label":"United States","number":"+15550100000"}],"trunkAddresses":["54.172.60.0/30","192.0.2.10/32"]}` {
		t.Fatalf("stored: %s", got)
	}
	if d := must(t, admin.do("GET", "/api/v1/admin/talk/dialin", nil), 200).body; len(d["numbers"].([]any)) != 1 || d["calls"] != true {
		t.Fatalf("read back: %v", d)
	}
	dial, _ := must(t, e.client().do("GET", meet, nil), 200).body["dialIn"].(map[string]any)
	if dial == nil || !regexp.MustCompile(`^[0-9]{9}$`).MatchString(dial["pin"].(string)) {
		t.Fatalf("the page after dial-in was set: %v", dial)
	}
	if st := lk.state(); !strings.Contains(st, `"numbers":["+15550100000"]`) || !strings.Contains(st, `"allowed_addresses":["54.172.60.0/30","192.0.2.10/32"]`) || !strings.Contains(st, `"rules":[{`) {
		t.Fatalf("LiveKit after dial-in was set: %s", st)
	}

	// Emptied: off everywhere again.
	must(t, admin.do("PUT", "/api/v1/admin/talk/dialin", map[string]any{"numbers": []any{}, "trunkAddresses": []any{}}), 200)
	if v := must(t, e.client().do("GET", meet, nil), 200).body; v["dialIn"] != nil {
		t.Fatalf("dial-in after it was emptied: %v", v["dialIn"])
	}
	if st := lk.state(); st != `{"rules":null,"trunks":null}` {
		t.Fatalf("LiveKit after dial-in was emptied: %s", st)
	}
	if code, _ := agentAsk(t, e, "pin", lkSecret, map[string]string{"room": "hearth-dial_1_a", "identity": "sip_ab", "pin": dial["pin"].(string)}); code != 404 {
		t.Fatalf("the agent after dial-in was emptied: %d", code)
	}
	if n := auditCount(e, "talk.dialin_set"); n != 2 {
		t.Fatalf("audit entries: %d", n)
	}
}

// Disabled deployments need no SIP service. If one did have a trunk,
// removing it must survive a provider outage and a worker restart. An
// admin turning it back on during cleanup must keep the new settings.
func TestTalkDialInCleanup(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	lk := &sipStandIn{}
	var calls atomic.Int32
	var down, hold atomic.Bool
	deleting, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if down.Load() {
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/DeleteSIPDispatchRule") && hold.Swap(false) {
			close(deleting)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		lk.serve(w, r)
	}))
	defer srv.Close()
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	deps := talk.Deps{Pool: pool, Log: slog.New(slog.DiscardHandler),
		LiveKit: &talk.LiveKit{APIURL: srv.URL, Key: lkKey, Secret: lkSecret}}
	web := talk.New(deps)
	save := func(set talk.DialInSettings) error {
		_, err := web.SetDialIn(ctx, audit.Actor{}, set)
		return err
	}
	off := talk.DialInSettings{}
	on := talk.DialInSettings{Numbers: []talk.DialNumber{usNumber}, TrunkAddresses: []string{"192.0.2.10"}}
	if err := save(off); err != nil || calls.Load() != 0 {
		t.Fatalf("never enabled: %d SIP calls, %v", calls.Load(), err)
	}
	down.Store(true)
	if err := save(on); err != nil {
		t.Fatal(err)
	}
	if err := talk.New(deps).EnsureDialIn(ctx); err == nil {
		t.Fatal("enabled dial-in did not request a retry during an outage")
	}
	down.Store(false)
	if err := talk.New(deps).EnsureDialIn(ctx); err != nil || !strings.Contains(lk.state(), usNumber.Number) {
		t.Fatalf("enabled retry: %s, %v", lk.state(), err)
	}
	down.Store(true)
	if err := save(off); err != nil {
		t.Fatal(err)
	}
	if got, err := web.DialInFor(ctx); err != nil || got.On() {
		t.Fatalf("still enabled while cleanup was pending: %+v, %v", got, err)
	}
	if err := talk.New(deps).EnsureDialIn(ctx); err == nil {
		t.Fatal("failed removal did not request a retry")
	}
	down.Store(false)
	hold.Store(true)
	cleaned := make(chan error, 1)
	go func() { cleaned <- talk.New(deps).EnsureDialIn(ctx) }()
	select {
	case <-deleting:
	case err := <-cleaned:
		t.Fatalf("cleanup returned before removing the rule: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	next := talk.DialInSettings{Numbers: []talk.DialNumber{{Label: "Next", Number: "+15550100002"}}, TrunkAddresses: []string{"192.0.2.11"}}
	saved := make(chan error, 1)
	go func() { saved <- save(next) }()
	for {
		var waiting bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND query LIKE '%INSERT INTO talk_dialin_settings%'
			AND cardinality(pg_blocking_pids(pid)) > 0)`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-saved:
			t.Fatalf("re-enable passed the running removal: %v", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
	resume()
	if err := <-cleaned; err != nil {
		t.Fatal(err)
	}
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
	if got, err := web.DialInFor(ctx); err != nil || len(got.Numbers) != 1 || got.Numbers[0] != next.Numbers[0] {
		t.Fatalf("lost re-enable: %+v, %v", got, err)
	}
	if st := lk.state(); !strings.Contains(st, next.Numbers[0].Number) || strings.Contains(st, usNumber.Number) || !strings.Contains(st, `"rules":[{`) {
		t.Fatalf("wrong trunk or rule after re-enable: %s", st)
	}
	if err := save(off); err != nil || lk.state() != `{"rules":null,"trunks":null}` {
		t.Fatalf("final removal: %s, %v", lk.state(), err)
	}
	before := calls.Load()
	if err := talk.New(deps).EnsureDialIn(ctx); err != nil || calls.Load() != before {
		t.Fatalf("queried SIP after cleanup: %d calls, %v", calls.Load()-before, err)
	}
}
