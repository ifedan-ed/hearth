package httpapi_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/config"
	"hearth/internal/files"
	"hearth/internal/talk"
)

// Recording a call (internal/talk recording.go) with a stand-in for
// LiveKit's recorder: only a host records, never an Encrypted chat's call,
// and no more calls at once than the setting allows; the video goes to the
// Files of the meeting's organiser or of whoever started it in a chat,
// where a message links it; the recording outlives the one who started it
// and ends with the call; one that failed is told to its owner; and
// without a recorder nothing offers it.

// recorderStandIn is LiveKit's Egress as Hearth uses it.
type recorderStandIn struct {
	mu     sync.Mutex
	asked  []map[string]any  // StartEgress requests
	status map[string]string // by egress id
	files  map[string]string // egress id: where it writes
	away   bool
}

func (r *recorderStandIn) answer(w http.ResponseWriter, method string, body []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var in map[string]any
	_ = json.Unmarshal(body, &in)
	if r.away {
		w.WriteHeader(503)
		_, _ = io.WriteString(w, `{"code":"unavailable","msg":"no response from servers"}`)
		return
	}
	switch method {
	case "StartEgress":
		r.asked = append(r.asked, in)
		id := fmt.Sprintf("EG_%d", len(r.asked))
		r.status[id] = "EGRESS_ACTIVE"
		r.files[id] = in["outputs"].([]any)[0].(map[string]any)["file"].(map[string]any)["filepath"].(string)
		fmt.Fprintf(w, `{"egress_id":%q,"status":"EGRESS_STARTING"}`, id)
	case "StopEgress":
		id := in["egress_id"].(string)
		if r.status[id] != "EGRESS_ACTIVE" {
			w.WriteHeader(412)
			_, _ = io.WriteString(w, `{"code":"failed_precondition","msg":"egress cannot be stopped"}`)
			return
		}
		r.status[id] = "EGRESS_ENDING"
		_, _ = io.WriteString(w, `{}`)
	case "ListEgress":
		id := in["egress_id"].(string)
		if r.status[id] == "" {
			_, _ = io.WriteString(w, `{"items":[]}`)
			return
		}
		fmt.Fprintf(w, `{"items":[{"egress_id":%q,"status":%q}]}`, id, r.status[id])
	}
}

// finish ends a recording as the recorder does: the video in place, then
// the state. No video: it failed.
func (r *recorderStandIn) finish(t *testing.T, id string, video []byte) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if video == nil {
		r.status[id] = "EGRESS_FAILED"
		return
	}
	if err := os.WriteFile(r.files[id], video, 0o644); err != nil {
		t.Fatal(err)
	}
	r.status[id] = "EGRESS_COMPLETE"
}

func (r *recorderStandIn) is(id string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status[id]
}

func recorderEnv(t *testing.T, at int) (*env, *liveKitStandIn, *recorderStandIn) {
	lk, on := withCalls(t, "wss://calls.example.test")
	rec := &recorderStandIn{status: map[string]string{}, files: map[string]string{}}
	lk.egress = rec.answer
	e := newEnv(t, on, func(c *config.Config) { c.Talk.Calls.RecordingsDir, c.Talk.Calls.RecordingsMax = t.TempDir(), at })
	return e, lk, rec
}

// standardCall starts a call in a Standard room and gives its path, id and
// first notice.
func standardCall(t *testing.T, a *talker, room int64, key string) (string, int64, int64) {
	t.Helper()
	body := plainBody(room, a.p.User, 5, 0, `{"v":1,"notice":"call","video":true,"key":"`+key+`"}`)
	seq := int64(must(t, a.do("POST", roomPath(room, "/messages"), map[string]any{"body": body}), 200).body["seq"].(float64))
	j := must(t, a.do("POST", roomPath(room, "/calls"), map[string]any{"seq": seq, "video": true}), 200).body
	id := int64(j["call"].(map[string]any)["id"].(float64))
	return roomPath(room, fmt.Sprintf("/calls/%d", id)), id, seq
}

// recorderToken is a token as LiveKit's recorder makes one for its page.
func recorderToken(room string, recorder bool, secret string) string {
	tok, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"iss": lkKey, "sub": "EG_1", "exp": time.Now().Add(time.Hour).Unix(),
		"video": map[string]any{"room": room, "roomJoin": true, "hidden": true, "recorder": recorder}}).SignedString([]byte(secret))
	return tok
}

func runRecordings(t *testing.T, e *env) {
	t.Helper()
	if err := e.app.RunCallRecordings(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestTalkRecordingInChat(t *testing.T) {
	e, lk, rec := recorderEnv(t, 1)
	a, b := newTalker(t, e, "alice"), newTalker(t, e, "bob")
	room := int64(must(t, a.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "name": "Case review", "members": []int64{b.p.User}, "standard": true}), 200).body["id"].(float64))
	// Bob starts the call; Alice owns the group.
	call, id, first := standardCall(t, b, room, "a2V5LW9uZQ==")
	for _, u := range []int64{a.p.User, b.p.User} {
		hookAs(t, e.client(), lkSecret, "participant_joined", id, u)
	}
	at := call + "/recording"
	if must(t, a.do("GET", at, nil), 200).body["can"] != true || must(t, b.do("GET", at, nil), 200).body["can"] != false {
		t.Fatal("the group's owner alone should be offered recording")
	}
	must(t, b.do("POST", at, nil), 403)

	// A recorder that does not answer leaves nothing behind.
	rec.away = true
	if r := must(t, a.do("POST", at, nil), 503); r.code() != "talk_recorder_away" {
		t.Fatal(r.raw)
	}
	rec.away = false
	must(t, a.do("POST", at, nil), 204)
	must(t, a.do("POST", at, nil), 204) // pressed twice: one recording
	if len(rec.asked) != 1 || rec.asked[0]["room_name"] != fmt.Sprintf("hearth-call-%d", id) ||
		rec.asked[0]["template"].(map[string]any)["custom_base_url"] != e.base+"/recorder" {
		t.Fatalf("the recorder was asked %v", rec.asked)
	}

	// The recorder's page gets the call and its key; nobody else does.
	page := e.client()
	join := func(token string) resp {
		return page.do("POST", "/api/v1/talk/recorder", map[string]any{"token": token})
	}
	name := fmt.Sprintf("hearth-call-%d", id)
	if j := must(t, join(recorderToken(name, true, lkSecret)), 200).body; j["key"] != "a2V5LW9uZQ==" || j["n"] != 0.0 || j["url"] != "wss://calls.example.test" {
		t.Fatalf("the page's call: %v", j)
	}
	for _, bad := range []string{recorderToken(name, false, lkSecret), recorderToken(name, true, lkSecret+"x"), recorderToken(name+"-r1", true, lkSecret), "x"} {
		must(t, join(bad), 401)
	}
	// A new key: the page is told, and gets that one.
	next := plainBody(room, b.p.User, 5, first, `{"v":1,"notice":"callkey","n":1,"key":"a2V5LXR3bw=="}`)
	seq := must(t, b.do("POST", roomPath(room, "/messages"), map[string]any{"body": next}), 200).body["seq"]
	must(t, b.do("POST", call+"/key", map[string]any{"seq": seq}), 200)
	if !strings.Contains(lk.told(), name+"/hearth.key/EG_1") {
		t.Fatal("the recorder was not told of the new key:", lk.told())
	}
	if j := must(t, join(recorderToken(name, true, lkSecret)), 200).body; j["key"] != "a2V5LXR3bw==" || j["n"] != 1.0 {
		t.Fatalf("the page's call after a new key: %v", j)
	}

	// The limit counts every call's: another chat waits its turn.
	other := int64(must(t, a.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "direct", "members": []int64{b.p.User}, "standard": true}), 200).body["id"].(float64))
	second, _, _ := standardCall(t, b, other, "a2V5")
	if r := must(t, a.do("POST", second+"/recording", nil), 409); r.code() != "talk_recorder_busy" {
		t.Fatal(r.raw)
	}

	// Alice leaves: it goes on. She stops it later, from the call again.
	hookAs(t, e.client(), lkSecret, "participant_left", id, a.p.User)
	runRecordings(t, e)
	if rec.is("EG_1") != "EGRESS_ACTIVE" {
		t.Fatal("the recording ended with the one who started it")
	}
	must(t, b.do("DELETE", at, nil), 403)
	must(t, a.do("DELETE", at, nil), 204)
	if rec.is("EG_1") != "EGRESS_ENDING" {
		t.Fatal("the recording was not stopped")
	}
	must(t, a.do("DELETE", at, nil), 204)
	// Either person of a direct chat may record it now.
	must(t, b.do("POST", second+"/recording", nil), 204)

	video := bytes.Repeat([]byte("\x00\x00\x00\x18ftypmp42 call "), 4096)
	rec.finish(t, "EG_1", video)
	runRecordings(t, e)
	alice := files.User{ID: a.p.User, Username: "alice"}
	got := recordedFiles(t, e, alice)
	if len(got) != 1 || !strings.HasPrefix(got[0], "Case review ") || !strings.HasSuffix(got[0], ".mp4") {
		t.Fatalf("recordings in Files: %v", got)
	}
	if _, err := os.Stat(rec.files["EG_1"]); !os.IsNotExist(err) {
		t.Fatal("the recorder's copy was kept", err)
	}
	// The chat says once who began it, and links it; Bob opens it, to view
	// only.
	var card map[string]any
	said := 0
	for _, p := range payloads(t, b.client, roomPath(room, "/messages?after=0"), nil) {
		if c, ok := p["card"].(map[string]any); ok && p["bot"] == "recording" && p["_sender"] == 0.0 {
			card = c
		}
		if p["text"] == "alice started recording the call" && p["bot"] == "recording" && p["_sender"] == 0.0 {
			said++
		}
	}
	if said != 1 {
		t.Fatal("the chat said that the call is recorded", said, "times")
	}
	if card == nil || card["title"] != got[0] || card["by"] != float64(a.p.User) {
		t.Fatalf("the chat's message: %v", card)
	}
	var perm int
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT permissions FROM shares WHERE file_id = $1 AND with_user_id = $2`, int64(card["file"].(float64)), b.p.User).Scan(&perm); err != nil || perm != int(files.PermRead) {
		t.Fatal("shared with Bob as", perm, err)
	}
	runRecordings(t, e)
	if n := len(recordedFiles(t, e, alice)); n != 1 {
		t.Fatal("saved again:", n)
	}

	// The end of the call ends its recording; one with no video is said.
	must(t, b.do("POST", second+"/leave", nil), 200)
	runRecordings(t, e)
	if rec.is("EG_2") != "EGRESS_ENDING" {
		t.Fatal("the recording outlived its call")
	}
	rec.finish(t, "EG_2", nil)
	runRecordings(t, e)
	var notes int
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM notifications WHERE user_id = $1 AND subject LIKE 'A recording of % could not be saved'`, b.p.User).Scan(&notes); err != nil || notes != 1 {
		t.Fatal("a lost recording was said", notes, "times", err)
	}
}

// TestTalkRecordingEncrypted: the server holds no key to an Encrypted
// chat's call, and never records it.
func TestTalkRecordingEncrypted(t *testing.T) {
	e, _, rec := recorderEnv(t, 1)
	s := startCall(t, e, "group", "")
	at := fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/recording", s.room, s.call)
	if must(t, s.a.do("GET", at, nil), 200).body["can"] != false {
		t.Fatal("recording offered in an Encrypted chat")
	}
	if r := must(t, s.a.do("POST", at, nil), 422); r.code() != "talk_recording_encrypted" || len(rec.asked) != 0 {
		t.Fatal(r.raw, rec.asked)
	}
}

func TestTalkRecordingInMeeting(t *testing.T) {
	e, lk, rec := recorderEnv(t, 2)
	a, b, c := newTalker(t, e, "alice"), newTalker(t, e, "bob"), newTalker(t, e, "carol")
	e.setProfile("bob", "Bob Member", "bob@example.org")
	cals := must(t, a.do("GET", "/api/v1/pim/collections?kind=calendar", nil), 200).body["collections"].([]any)
	start := time.Now().UTC().Add(-5 * time.Minute)
	ev := must(t, a.do("POST", fmt.Sprintf("/api/v1/pim/calendars/%d/events", int(cals[0].(map[string]any)["id"].(float64))), map[string]any{
		"title": "Planning", "start": start.Format("2006-01-02T15:04:05"), "end": start.Add(time.Hour).Format("2006-01-02T15:04:05"),
		"timeZone": "UTC", "talkMeeting": "new", "attendees": []map[string]any{{"email": "bob@example.org"}}}), 201).body
	meet := "/api/v1/talk/meet/" + ev["talkMeeting"].(string)
	must(t, a.do("PUT", meet+"/door", map[string]any{"open": true}), 200)
	// Whoever opens the link is told, signed in or not.
	if v := must(t, e.client().do("GET", meet, nil), 200).body; v["recording"] != true || v["recorder"] != nil {
		t.Fatalf("a visitor's view: %v", v)
	}
	j := must(t, b.do("POST", meet+"/call", map[string]any{"video": true}), 200).body
	id := int64(j["call"].(map[string]any)["id"].(float64))
	must(t, c.do("POST", meet+"/call", map[string]any{"video": true}), 200)
	for _, u := range []int64{b.p.User, c.p.User} {
		hookAs(t, e.client(), lkSecret, "participant_joined", id, u)
	}
	at := fmt.Sprintf("%s/calls/%d/recording", meet, id)
	if must(t, c.do("GET", at, nil), 200).body["can"] != false {
		t.Fatal("recording offered to a visitor")
	}
	must(t, c.do("POST", at, nil), 403)
	// An interview's room is not recorded, not even by its organiser.
	interview := func(is bool) {
		if _, err := e.app.Pool.Exec(t.Context(), `UPDATE talk_meetings SET interview = $1`, is); err != nil {
			t.Fatal(err)
		}
	}
	interview(true)
	must(t, a.do("POST", at, nil), 403)
	if v := must(t, e.client().do("GET", meet, nil), 200).body; v["recording"] == true {
		t.Fatalf("an interview's visitor reads that it may be recorded: %v", v)
	}
	interview(false)
	// Bob lets people in, so he may record; the video is Alice's.
	must(t, b.do("POST", at, nil), 204)
	if j := must(t, e.client().do("POST", "/api/v1/talk/recorder", map[string]any{"token": recorderToken(fmt.Sprintf("hearth-call-%d", id), true, lkSecret)}), 200).body; j["key"] != nil {
		t.Fatal("a meeting's call has no media key", j)
	}
	rec.finish(t, "EG_1", []byte("\x00\x00\x00\x18ftypmp42 meeting"))
	// The recorder is taken out of the room, so the word Recording goes.
	if st := hook(t, e.client(), lkSecret, fmt.Sprintf(`{"event":"egress_ended","egressInfo":{"egressId":"EG_1","roomName":"hearth-call-%d"}}`, id)); st != 204 {
		t.Fatalf("webhook: %d", st)
	}
	lk.mu.Lock()
	removed := fmt.Sprint(lk.removed)
	lk.mu.Unlock()
	if removed != fmt.Sprintf("[hearth-call-%d/EG_1]", id) {
		t.Fatalf("removed from LiveKit: %s", removed)
	}
	runRecordings(t, e)
	if got := recordedFiles(t, e, files.User{ID: a.p.User, Username: "alice"}); len(got) != 1 || !strings.HasPrefix(got[0], "Planning ") {
		t.Fatalf("the organiser's recordings: %v", got)
	}
	if got := recordedFiles(t, e, files.User{ID: b.p.User, Username: "bob"}); len(got) != 0 {
		t.Fatalf("Bob's recordings: %v", got)
	}
	if recs, _ := must(t, a.do("GET", meet+"/recordings", nil), 200).body["recordings"].([]any); len(recs) != 1 {
		t.Fatal("the meeting does not list its recording")
	}
}

// TestTalkRecordingOff: without a recorder nobody is offered recording.
func TestTalkRecordingOff(t *testing.T) {
	e, _ := callsEnv(t)
	a, b := newTalker(t, e, "alice"), newTalker(t, e, "bob")
	room := int64(must(t, a.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "name": "Plans", "members": []int64{b.p.User}, "standard": true}), 200).body["id"].(float64))
	call, _, _ := standardCall(t, a, room, "a2V5")
	if must(t, a.do("GET", call+"/recording", nil), 200).body["can"] != false {
		t.Fatal("recording offered without a recorder")
	}
	if r := must(t, a.do("POST", call+"/recording", nil), 404); r.code() != "talk_recording_off" {
		t.Fatal(r.raw)
	}
	must(t, e.client().do("POST", "/api/v1/talk/recorder", map[string]any{"token": recorderToken("hearth-call-1", true, lkSecret)}), 404)
	if e.app.Talk.RecorderOn() || talk.RecorderPage != "/recorder" {
		t.Fatal("a recorder without its setting")
	}
}
