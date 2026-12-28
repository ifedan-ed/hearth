package httpapi_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/config"
	"hearth/internal/talk/talktest"
)

// Talk's calls through the API (internal/talk calls.go; docs/plans/
// talk.md, section 6): starting from the caller's own key notice, the
// token LiveKit gets (its room, identity and grants, signed with the key
// pair), one call per room, joining, guests and non-members, LiveKit's
// webhooks (signed, and refused otherwise), and someone taken out of the
// room during a call: out of LiveKit too, and a new key asked for.

const (
	lkKey    = "hearth-test"
	lkSecret = "a test secret of thirty-two characters or more"
)

// liveKitStandIn answers LiveKit's RoomService as Hearth uses it: it
// records the participants taken out and the rooms closed, and lists the
// participants a test put in a room (a room not in rooms is not there),
// and the data messages sent to rooms ("room/topic").
type liveKitStandIn struct {
	mu      sync.Mutex
	removed []string
	deleted []string
	sent    []string
	rooms   map[string][]string
	// tracks: what someone publishes ("room/identity"), as LiveKit lists it;
	// may: the permission Hearth last gave them; muted: the tracks it muted.
	tracks map[string][]map[string]any
	may    map[string]map[string]any
	muted  []string
	listed func()                                                  // if set, pause the next reply after reading the participants
	egress func(w http.ResponseWriter, method string, body []byte) // LiveKit's recorder, for its tests
}

// told gives the data messages Hearth sent so far.
func (lk *liveKitStandIn) told() string {
	lk.mu.Lock()
	defer lk.mu.Unlock()
	return fmt.Sprint(lk.sent)
}

// inRoom says who LiveKit has in a call's room (nil: no room).
func (lk *liveKitStandIn) inRoom(call int64, users ...int64) {
	lk.mu.Lock()
	defer lk.mu.Unlock()
	name := fmt.Sprintf("hearth-call-%d", call)
	if users == nil {
		delete(lk.rooms, name)
		return
	}
	ids := make([]string, len(users))
	for i, u := range users {
		ids[i] = strconv.FormatInt(u, 10)
	}
	lk.rooms[name] = ids
}

// closed gives the rooms Hearth closed so far.
func (lk *liveKitStandIn) closed() string {
	lk.mu.Lock()
	defer lk.mu.Unlock()
	return fmt.Sprint(lk.deleted)
}

func callsEnv(t *testing.T) (*env, *liveKitStandIn) {
	lk, on := withCalls(t, "wss://calls.example.test")
	return newEnv(t, on), lk
}

// withCalls is a LiveKit of a server's own, which browsers reach at
// address, and the setting for it.
func withCalls(t *testing.T, address string) (*liveKitStandIn, func(*config.Config)) {
	lk := &liveKitStandIn{rooms: map[string][]string{}, tracks: map[string][]map[string]any{}, may: map[string]map[string]any{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var c jwt.MapClaims
		_, err := jwt.ParseWithClaims(r.Header.Get("Authorization")[len("Bearer "):], &c, func(*jwt.Token) (any, error) { return []byte(lkSecret), nil })
		video, _ := c["video"].(map[string]any)
		raw, _ := io.ReadAll(r.Body)
		if method, ok := strings.CutPrefix(r.URL.Path, "/twirp/livekit.Egress/"); ok && err == nil && video["roomRecord"] == true && lk.egress != nil {
			lk.egress(w, method, raw)
			return
		}
		var in struct {
			Room, Identity, Topic, Kind string
			Data, Nonce                 []byte
			TrackSid                    string `json:"track_sid"`
			Muted                       bool
			Permission                  map[string]any
			To                          []string `json:"destination_identities"`
		}
		_ = json.Unmarshal(raw, &in)
		if err != nil || video["roomAdmin"] != true || video["room"] != in.Room {
			http.Error(w, "refused", 401)
			return
		}
		lk.mu.Lock()
		defer lk.mu.Unlock()
		switch r.URL.Path {
		case "/twirp/livekit.RoomService/RemoveParticipant":
			lk.removed = append(lk.removed, in.Room+"/"+in.Identity)
			_, _ = io.WriteString(w, "{}")
		case "/twirp/livekit.RoomService/UpdateParticipant":
			if !slices.Contains(lk.rooms[in.Room], in.Identity) {
				w.WriteHeader(404)
				_, _ = io.WriteString(w, `{"code":"not_found","msg":"participant does not exist"}`)
				return
			}
			lk.may[in.Room+"/"+in.Identity] = in.Permission
			_, _ = io.WriteString(w, "{}")
		case "/twirp/livekit.RoomService/MutePublishedTrack":
			if !in.Muted {
				http.Error(w, "remote unmute not enabled", 400)
				return
			}
			lk.muted = append(lk.muted, in.Room+"/"+in.Identity+"/"+in.TrackSid)
			_, _ = io.WriteString(w, "{}")
		case "/twirp/livekit.RoomService/DeleteRoom":
			if video["roomCreate"] != true {
				http.Error(w, "refused", 401)
				return
			}
			lk.deleted = append(lk.deleted, in.Room)
			delete(lk.rooms, in.Room)
			_, _ = io.WriteString(w, "{}")
		case "/twirp/livekit.RoomService/SendData":
			if in.Kind != "RELIABLE" || len(in.Data) == 0 || len(in.Nonce) != 16 {
				http.Error(w, "bad data", 400)
				return
			}
			lk.sent = append(lk.sent, strings.Join(append([]string{in.Room, in.Topic}, in.To...), "/"))
			_, _ = io.WriteString(w, "{}")
		case "/twirp/livekit.RoomService/ListParticipants":
			ids, ok := lk.rooms[in.Room]
			if pause := lk.listed; pause != nil {
				lk.listed = nil
				lk.mu.Unlock()
				pause()
				lk.mu.Lock()
			}
			if !ok {
				w.WriteHeader(404)
				_, _ = io.WriteString(w, `{"code":"not_found","msg":"requested room does not exist"}`)
				return
			}
			out := []map[string]any{}
			for _, id := range ids {
				out = append(out, map[string]any{"identity": id, "tracks": lk.tracks[in.Room+"/"+id]})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"participants": out})
		default:
			http.Error(w, "refused", 401)
		}
	}))
	t.Cleanup(srv.Close)
	return lk, func(c *config.Config) {
		c.Talk = config.Talk{Enabled: true, SealedCopyDefault: true,
			Calls: config.Calls{URL: address, APIURL: srv.URL, Key: lkKey, Secret: lkSecret}}
	}
}

// notice seals a notice (kind 5) about a call, as the caller's device does.
func (tk *talker) notice(t *testing.T, room int64, gen int32, ref int64, payload string) int64 {
	t.Helper()
	body := tk.p.Seal(tk.keys[roomKeyName(room, gen)], talktest.Head{Kind: 5, Room: room, Generation: gen, Ref: ref}, []byte(payload))
	r := must(t, tk.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/messages", room), map[string]any{"body": body}), 200)
	return int64(r.body["seq"].(float64))
}

// hookAs posts a LiveKit webhook signed with secret.
func hookAs(t *testing.T, c *client, secret, event string, call, user int64) int {
	t.Helper()
	body := fmt.Sprintf(`{"event":%q,"room":{"name":"hearth-call-%d"},"participant":{"identity":"%d"},"id":"EV_1","createdAt":"%d"}`, event, call, user, time.Now().Unix())
	return hook(t, c, secret, body)
}

// hook sends Hearth a webhook as LiveKit does.
func hook(t *testing.T, c *client, secret, body string) int {
	t.Helper()
	sum := sha256.Sum256([]byte(body))
	tok, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"iss": lkKey, "exp": time.Now().Add(time.Minute).Unix(),
		"sha256": base64.StdEncoding.EncodeToString(sum[:])}).SignedString([]byte(secret))
	res, _ := c.raw("POST", "/api/v1/talk/calls/hook", bytes.NewReader([]byte(body)), map[string]string{"Authorization": tok, "Content-Type": "application/webhook+json"})
	return res.StatusCode
}

func TestTalkCalls(t *testing.T) {
	e, lk := callsEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	g := newTalkerAs(t, e, "gina", "guest")
	outsider := newTalker(t, e, "olga")
	room := createRoom(t, a, "group", "Standup", b.p.User, g.p.User)
	members := map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint(), g.p.User: g.p.Fingerprint()}
	text := int64(must(t, a.send(t, room, 1, "hello", members), 200).body["seq"].(float64))
	b.keys[roomKeyName(room, 1)] = a.keys[roomKeyName(room, 1)]
	g.keys[roomKeyName(room, 1)] = a.keys[roomKeyName(room, 1)]
	lines, stop := openStream(t, b.client)
	defer stop()

	// The list says calls are on.
	if l := must(t, a.do("GET", "/api/v1/talk/rooms", nil), 200).body; l["calls"] != true {
		t.Fatalf("calls off in the list: %v", l["calls"])
	}
	start := fmt.Sprintf("/api/v1/talk/rooms/%d/calls", room)
	// Only the caller's own notice starts a call: a written message, or
	// someone else's notice, is refused.
	must(t, a.do("POST", start, map[string]any{"seq": text, "video": true}), 422)
	seq := a.notice(t, room, 1, 0, `{"v":1,"notice":"call","video":true,"key":"x"}`)
	must(t, b.do("POST", start, map[string]any{"seq": seq, "video": true}), 422)
	// A non-member learns nothing.
	must(t, outsider.do("POST", start, map[string]any{"seq": seq, "video": true}), 404)

	t0 := time.Now()
	j := must(t, a.do("POST", start, map[string]any{"seq": seq, "video": true}), 200).body
	took := time.Since(t0)
	call := j["call"].(map[string]any)
	id := int64(call["id"].(float64))
	if j["url"] != "wss://calls.example.test" || call["startSeq"].(float64) != float64(seq) || call["video"] != true {
		t.Fatalf("joining: %v", j)
	}
	// The token: LiveKit's claims for this person in this call's room,
	// signed with the key pair, short-lived.
	var c jwt.MapClaims
	if _, err := jwt.ParseWithClaims(j["token"].(string), &c, func(*jwt.Token) (any, error) { return []byte(lkSecret), nil }, jwt.WithIssuer(lkKey)); err != nil {
		t.Fatalf("token: %v", err)
	}
	video := c["video"].(map[string]any)
	if c["sub"] != strconv.FormatInt(a.p.User, 10) || video["room"] != fmt.Sprintf("hearth-call-%d", id) || video["roomJoin"] != true ||
		video["canPublish"] != true || video["roomAdmin"] != nil || c["exp"].(float64)-float64(time.Now().Unix()) > 301 {
		t.Fatalf("claims: %v", c)
	}
	t.Logf("start and token: %v", took)
	// The others hear it ring, and Bob has a notification.
	waitFor(t, lines, `"ring":true`)
	var n int
	_ = e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM notifications WHERE kind = 'talk' AND user_id = $1`, b.p.User).Scan(&n)
	if n != 1 {
		t.Fatalf("bob has %d call notifications", n)
	}

	// Bob reads the chat without taking the call: in his bell it is read,
	// a reminder he set there is not.
	if _, err := e.app.Pool.Exec(t.Context(), `INSERT INTO notifications (user_id, kind, subject, link) VALUES ($1, 'talk', 'Reminder: stretch', $2)`,
		b.p.User, fmt.Sprintf("/talk/r/%d", room)); err != nil {
		t.Fatal(err)
	}
	must(t, b.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/read", room), map[string]any{"seq": seq}), 200)
	var left string
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT string_agg(subject, ',') FROM notifications WHERE user_id = $1 AND read_at IS NULL`, b.p.User).Scan(&left); err != nil || left != "Reminder: stretch" {
		t.Fatalf("unread in bob's bell after reading the chat: %q (%v)", left, err)
	}

	// Bob pressing Call at the same moment joins Alice's call.
	seqB := b.notice(t, room, 1, 0, `{"v":1,"notice":"call","video":false,"key":"y"}`)
	if jb := must(t, b.do("POST", start, map[string]any{"seq": seqB, "video": false}), 200).body; int64(jb["call"].(map[string]any)["id"].(float64)) != id {
		t.Fatalf("a second call in the room: %v", jb)
	}
	// The guest is in the room, so may join; the outsider may not.
	join := fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/join", room, id)
	must(t, g.do("POST", join, nil), 200)
	must(t, outsider.do("POST", join, nil), 404)

	// The room list shows the call going on, with who is in it from
	// LiveKit's webhooks; an unsigned or wrongly signed one changes nothing.
	if st := hookAs(t, a.client, "not the secret at all, thirty-two+", "participant_joined", id, a.p.User); st != 401 {
		t.Fatalf("a webhook with another secret: %d", st)
	}
	for _, u := range []int64{a.p.User, b.p.User, g.p.User} {
		if st := hookAs(t, e.client(), lkSecret, "participant_joined", id, u); st != 204 && st != 200 {
			t.Fatalf("webhook: %d", st)
		}
	}
	waitFor(t, lines, `"t":"call"`)
	rooms := must(t, b.do("GET", "/api/v1/talk/rooms", nil), 200).body["rooms"].([]any)
	live := rooms[0].(map[string]any)["call"].(map[string]any)
	if len(live["people"].([]any)) != 3 || live["answeredAt"] == nil {
		t.Fatalf("the call in the list: %v", live)
	}

	// The guest is taken out of the room during the call: out of LiveKit
	// too, and the members hear that a new key is wanted.
	must(t, a.do("DELETE", fmt.Sprintf("/api/v1/talk/rooms/%d/members/%d", room, g.p.User), nil), 204)
	waitFor(t, lines, `"rekey":true`)
	lk.mu.Lock()
	removed := fmt.Sprint(lk.removed)
	lk.mu.Unlock()
	if removed != fmt.Sprintf("[hearth-call-%d/%d]", id, g.p.User) {
		t.Fatalf("removed from LiveKit: %s", removed)
	}
	must(t, g.do("POST", join, nil), 404)
	// Bob seals the new key in the next generation, naming the call's first
	// notice; a notice naming anything else is refused.
	must(t, b.send(t, room, 2, "after gina", map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}), 200)
	a.keys[roomKeyName(room, 2)] = b.keys[roomKeyName(room, 2)]
	wrong := b.notice(t, room, 2, 0, `{"v":1,"notice":"callkey","key":"z"}`)
	key := fmt.Sprintf("/api/v1/talk/rooms/%d/calls/%d/key", room, id)
	must(t, b.do("POST", key, map[string]any{"seq": wrong}), 422)
	rekey := b.notice(t, room, 2, seq, `{"v":1,"notice":"callkey","key":"z"}`)
	if k := must(t, b.do("POST", key, map[string]any{"seq": rekey}), 200).body; k["keySeq"].(float64) != float64(rekey) {
		t.Fatalf("new key: %v", k)
	}
	waitFor(t, lines, fmt.Sprintf(`"keySeq":%d`, rekey))

	// Everyone leaves and LiveKit closes the room: over, and the history
	// line's call says so.
	for _, u := range []int64{a.p.User, b.p.User} {
		hookAs(t, e.client(), lkSecret, "participant_left", id, u)
	}
	hookAs(t, e.client(), lkSecret, "room_finished", id, 0)
	got := must(t, a.do("GET", fmt.Sprintf("/api/v1/talk/rooms/%d/calls?seqs=%d,%d", room, seq, seqB), nil), 200).body["calls"].([]any)
	if len(got) != 1 || got[0].(map[string]any)["endedAt"] == nil || len(got[0].(map[string]any)["joined"].([]any)) != 3 {
		t.Fatalf("calls at: %v", got)
	}
	must(t, b.do("POST", join, nil), 404)
	if r := must(t, a.do("GET", "/api/v1/talk/rooms", nil), 200).body["rooms"].([]any)[0].(map[string]any); r["call"] != nil {
		t.Fatalf("an ended call in the list: %v", r["call"])
	}
	// A new call may start now.
	again := a.notice(t, room, 2, 0, `{"v":1,"notice":"call","video":false,"key":"w"}`)
	if j := must(t, a.do("POST", start, map[string]any{"seq": again, "video": false}), 200).body; int64(j["call"].(map[string]any)["id"].(float64)) == id {
		t.Fatal("the ended call came back")
	}
}

// TestTalkCallsOff: without a LiveKit the routes say so and the list has
// no Call button.
func TestTalkCallsOff(t *testing.T) {
	e := talkEnv(t)
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	room := createRoom(t, a, "direct", "", b.p.User)
	if l := must(t, a.do("GET", "/api/v1/talk/rooms", nil), 200).body; l["calls"] != false {
		t.Fatalf("calls: %v", l["calls"])
	}
	must(t, a.do("POST", fmt.Sprintf("/api/v1/talk/rooms/%d/calls", room), map[string]any{"seq": 1, "video": false}), 404)
	if st := hookAs(t, e.client(), lkSecret, "room_finished", 1, 0); st != 404 {
		t.Fatalf("hook without calls: %d", st)
	}
}
