package talk

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/telemetry"
)

// LiveKit is Hearth's own LiveKit server, the media relay for Talk's calls
// (docs/plans/talk.md, section 6): Hearth mints its room tokens itself (a
// signed JWT, as LiveKit's own SDKs make them; no lk-jwt-service, which is
// for Matrix), checks LiveKit's webhooks with the same key and asks its
// API to take someone out of a call. No LiveKit SDK: the three shapes are
// small and fixed, and the SDK would bring its protobufs and WebRTC stack
// into the server for them.
type LiveKit struct {
	// URL is where browsers reach LiveKit (CALLS_LIVEKIT_URL, wss://...).
	URL string
	// APIURL is where Hearth reaches LiveKit's API (CALLS_LIVEKIT_API_URL).
	APIURL string
	// Key and Secret: the API key pair LiveKit is started with
	// (CALLS_LIVEKIT_KEY, CALLS_LIVEKIT_SECRET).
	Key    string
	Secret string
	// Client makes the API calls (nil: a 10 s client).
	Client *http.Client
}

// tokenLife bounds a join token: it is used once, to connect (LiveKit
// refreshes the connection's own token while the call lasts), so a token
// copied out of a removed member's tab is useless soon after.
const tokenLife = 5 * time.Minute

// roomName is the LiveKit room of a call (its main room).
func roomName(call int64) string { return breakoutRoom(call, 0) }

// breakoutRoom is the LiveKit room of one of a call's rooms: n 0 is the
// main room ("hearth-call-<id>"), n 1 and up its breakout rooms
// ("hearth-call-<id>-r<n>", breakouts.go).
func breakoutRoom(call int64, n int) string {
	name := "hearth-call-" + strconv.FormatInt(call, 10)
	if n > 0 {
		name += "-r" + strconv.Itoa(n)
	}
	return name
}

// callOfRoom reads a call's id and which of its rooms back from a LiveKit
// room's name (0: the main room); false for a room that is not one of
// Hearth's calls.
func callOfRoom(name string) (int64, int, bool) {
	rest, ok := strings.CutPrefix(name, "hearth-call-")
	if !ok {
		return 0, 0, false
	}
	n := 0
	if id, r, cut := strings.Cut(rest, "-r"); cut {
		var err error
		if n, err = strconv.Atoi(r); err != nil || n < 1 || strconv.Itoa(n) != r {
			return 0, 0, false
		}
		rest = id
	}
	id, err := strconv.ParseInt(rest, 10, 64)
	return id, n, err == nil && id > 0 && strconv.FormatInt(id, 10) == rest
}

// videoGrant is LiveKit's claim of what a token allows in a room.
type videoGrant struct {
	Room       string `json:"room,omitempty"`
	RoomList   bool   `json:"roomList,omitempty"`
	RoomJoin   bool   `json:"roomJoin,omitempty"`
	RoomAdmin  bool   `json:"roomAdmin,omitempty"`
	RoomCreate bool   `json:"roomCreate,omitempty"`
	CanPublish *bool  `json:"canPublish,omitempty"`
	// CanPublishSources: only these ("microphone"); none named: any.
	CanPublishSources    []string `json:"canPublishSources,omitempty"`
	CanSubscribe         *bool    `json:"canSubscribe,omitempty"`
	CanPublishData       *bool    `json:"canPublishData,omitempty"`
	CanUpdateOwnMetadata *bool    `json:"canUpdateOwnMetadata,omitempty"`
	// Hidden: the others in the room do not see this participant (a
	// host's broadcast relay, RelayToken).
	Hidden bool `json:"hidden,omitempty"`
	// RoomRecord lets a token start and stop recordings (recording.go).
	// Recorder: the participant is LiveKit's recorder itself, in the token
	// it makes for its own page (recorderIn).
	RoomRecord bool `json:"roomRecord,omitempty"`
	Recorder   bool `json:"recorder,omitempty"`
}

// sipGrant is LiveKit's claim of what a token may do with its SIP
// service: admin manages trunks and dispatch rules (dialin.go).
type sipGrant struct {
	Admin bool `json:"admin,omitempty"`
}

type lkClaims struct {
	jwt.RegisteredClaims
	Name  string      `json:"name,omitempty"`
	Video *videoGrant `json:"video,omitempty"`
	SIP   *sipGrant   `json:"sip,omitempty"`
	// Sha256 is a webhook's: the base64 SHA-256 of its body.
	Sha256 string `json:"sha256,omitempty"`
}

// sign makes a token with LiveKit's claims.
func (l *LiveKit) sign(c lkClaims, life time.Duration) (string, error) {
	now := time.Now()
	c.Issuer = l.Key
	c.NotBefore = jwt.NewNumericDate(now.Add(-10 * time.Second))
	c.ExpiresAt = jwt.NewNumericDate(now.Add(life))
	return jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString([]byte(l.Secret))
}

// RoomToken lets one person into one of a call's LiveKit rooms (n 0: the
// main room; a breakout room otherwise, breakouts.go): publish what they
// may (Service.callToken), hear and see the others, and set their own
// attributes (a raised hand). The identity is the user's id (a meeting's
// guest's id negated), which is how webhooks name them back.
func (l *LiveKit) RoomToken(call int64, n int, user int64, name string, may Rights) (string, error) {
	yes := true
	some, only := publishes(may)
	for i := range only {
		only[i] = strings.ToLower(only[i])
	}
	return l.sign(lkClaims{RegisteredClaims: jwt.RegisteredClaims{Subject: strconv.FormatInt(user, 10)}, Name: name,
		Video: &videoGrant{Room: breakoutRoom(call, n), RoomJoin: true, CanPublish: &some, CanPublishSources: only, CanSubscribe: &yes, CanPublishData: &yes, CanUpdateOwnMetadata: &yes}}, tokenLife)
}

// publishes is rights as LiveKit has them: whether someone publishes at
// all, and if so from which sources only (none: from any).
func publishes(may Rights) (bool, []string) {
	if may == allRights {
		return true, nil
	}
	var only []string
	for _, s := range []struct {
		on   bool
		name string
	}{{may.Mic, "mic"}, {may.Camera, "camera"}, {may.Screen, "screen"}} {
		if s.on {
			only = append(only, sources[s.name]...)
		}
	}
	return len(only) > 0, only
}

// allow changes what someone in a room may publish; LiveKit takes away what
// they are sending and no longer may. Everything else stays as their token
// had it (RoomToken): the request replaces the permission as a whole.
func (l *LiveKit) allow(ctx context.Context, room string, user int64, may Rights) error {
	some, only := publishes(may)
	_, err := l.twirp(ctx, "UpdateParticipant", room, map[string]any{"room": room, "identity": strconv.FormatInt(user, 10), "permission": map[string]any{
		"can_subscribe": true, "can_publish": some, "can_publish_sources": only, "can_publish_data": true, "can_update_metadata": true}})
	return err
}

// muteTrack mutes one track someone publishes. Theirs to turn on again:
// LiveKit lets no server do that (its enable_remote_unmute is off).
func (l *LiveKit) muteTrack(ctx context.Context, room string, user int64, sid string) error {
	_, err := l.twirp(ctx, "MutePublishedTrack", room, map[string]any{"room": room, "identity": strconv.FormatInt(user, 10), "track_sid": sid, "muted": true})
	return err
}

// relayPrefix starts a broadcast relay's identity (RelayToken): never a
// number, so the webhooks and the sweep (userOf) never count it as
// someone in the call.
const relayPrefix = "relay-"

// RelayToken lets a host's device into one of the call's rooms to send a
// broadcast there and leave (breakouts.go): hidden from the others, with
// no sound, picture or subscription, only the data channel. Its identity
// is the host's with relayPrefix, so it never takes the place of the
// host's own connection in the room they are in; its name is theirs, said
// with the broadcast.
func (l *LiveKit) RelayToken(call int64, n int, user int64, name string) (string, error) {
	no, yes := false, true
	return l.sign(lkClaims{RegisteredClaims: jwt.RegisteredClaims{Subject: relayPrefix + strconv.FormatInt(user, 10)}, Name: name,
		Video: &videoGrant{Room: breakoutRoom(call, n), RoomJoin: true, Hidden: true, CanPublish: &no, CanSubscribe: &no, CanPublishData: &yes}}, tokenLife)
}

// hook is the part of a LiveKit webhook Talk reads.
type hook struct {
	Event       string                 `json:"event"`
	Room        *struct{ Name string } `json:"room"`
	Participant *struct {
		Identity string `json:"identity"`
	} `json:"participant"`
	// Egress is the recording an egress_ event is about (recording.go).
	Egress struct {
		ID   string `json:"egressId"`
		Room string `json:"roomName"`
	} `json:"egressInfo"`
}

// readHook checks a webhook's signature (signed) and reads it.
func (l *LiveKit) readHook(auth string, body []byte) (hook, error) {
	if !l.signed(auth, body) {
		return hook{}, ErrBadHook
	}
	var h hook
	if err := json.Unmarshal(body, &h); err != nil {
		return hook{}, ErrBadHook
	}
	return h, nil
}

// signed says whether a request was signed with the key pair as LiveKit
// signs its webhooks: a token of the key whose sha256 claim is the body's.
// The dial-in agent signs its requests the same way (dialin.go).
func (l *LiveKit) signed(auth string, body []byte) bool {
	var c lkClaims
	_, err := jwt.ParseWithClaims(strings.TrimPrefix(auth, "Bearer "), &c, func(*jwt.Token) (any, error) { return []byte(l.Secret), nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(l.Key), jwt.WithLeeway(30*time.Second), jwt.WithExpirationRequired())
	if err != nil {
		return false
	}
	sum := sha256.Sum256(body)
	want := base64.StdEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(c.Sha256), []byte(want)) == 1
}

// removeParticipant takes someone out of a call's LiveKit room. Not
// there is no error.
func (l *LiveKit) removeParticipant(ctx context.Context, call, user int64) error {
	return l.removeFrom(ctx, roomName(call), user)
}

// removeFrom takes someone out of one LiveKit room (a breakout room too).
func (l *LiveKit) removeFrom(ctx context.Context, room string, user int64) error {
	return l.remove(ctx, room, strconv.FormatInt(user, 10))
}

func (l *LiveKit) remove(ctx context.Context, room, identity string) error {
	_, err := l.twirp(ctx, "RemoveParticipant", room, map[string]string{"room": room, "identity": identity})
	return err
}

// deleteRoom closes a call's LiveKit room, which disconnects everyone
// still in it: a call that is over here is over for every device, even
// one whose event stream is down. Not there is no error.
func (l *LiveKit) deleteRoom(ctx context.Context, call int64) error {
	return l.deleteNamed(ctx, roomName(call))
}

// deleteNamed closes one LiveKit room (a breakout room too).
func (l *LiveKit) deleteNamed(ctx context.Context, room string) error {
	_, err := l.twirp(ctx, "DeleteRoom", room, map[string]string{"room": room})
	return err
}

// sendData sends a small message to everyone in a call's room over
// LiveKit's reliable data channel, under a topic the pages listen for (a
// meeting's lobby changed: "hearth.lobby"). A room not there is no
// error: nobody is in it to tell.
func (l *LiveKit) sendData(ctx context.Context, call int64, topic string, data []byte) error {
	return l.sendTo(ctx, roomName(call), topic, data)
}

// sendTo is sendData to one LiveKit room (a breakout room too), or to some
// of the people in it only.
func (l *LiveKit) sendTo(ctx context.Context, room, topic string, data []byte, who ...int64) error {
	// The nonce lets LiveKit drop a repeat of the same request.
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	in := map[string]any{"room": room, "data": data, "kind": "RELIABLE", "topic": topic, "nonce": nonce}
	if len(who) > 0 {
		to := make([]string, len(who))
		for i, id := range who {
			to[i] = strconv.FormatInt(id, 10)
		}
		in["destination_identities"] = to
	}
	_, err := l.twirp(ctx, "SendData", room, in)
	return err
}

// participants says who LiveKit has in a call's room now (by user id);
// none when the room is not there (closed, or never opened).
func (l *LiveKit) participants(ctx context.Context, call int64) ([]int64, error) {
	return l.participantsIn(ctx, roomName(call))
}

// participantsIn says who LiveKit has in one LiveKit room (by user id).
func (l *LiveKit) participantsIn(ctx context.Context, room string) ([]int64, error) {
	in, err := l.peopleIn(ctx, room)
	if err != nil || in == nil {
		return nil, err
	}
	ids := make([]int64, 0, len(in))
	for _, p := range in {
		if !slices.Contains(ids, p.id) {
			ids = append(ids, p.id)
		}
	}
	return ids, nil
}

// participant is someone in a LiveKit room, with what they publish.
type participant struct {
	Identity string `json:"identity"`
	id       int64  // Identity's, as the call knows them
	Tracks   []struct {
		Sid    string `json:"sid"`
		Source string `json:"source"`
		Muted  bool   `json:"muted"`
	} `json:"tracks"`
}

// peopleIn lists the people in one LiveKit room (a host's relay is none);
// nil when the room is not there.
func (l *LiveKit) peopleIn(ctx context.Context, room string) ([]participant, error) {
	body, err := l.twirp(ctx, "ListParticipants", room, map[string]string{"room": room})
	if err != nil || body == nil {
		return nil, err
	}
	var out struct {
		Participants []participant `json:"participants"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("livekit: participants: %w", err)
	}
	in := make([]participant, 0, len(out.Participants))
	for _, p := range out.Participants {
		if id, ok := userOf(p.Identity); ok {
			p.id = id
			in = append(in, p)
		}
	}
	return in, nil
}

// Ping makes one signed, read-only call to LiveKit's API (ListRooms for
// a room name Hearth never uses, with a token that may only list rooms):
// it fails when LiveKit cannot be reached or refuses the key's token.
// Administration, Meetings' connection test.
func (l *LiveKit) Ping(ctx context.Context) error {
	body, err := l.call(ctx, "livekit.RoomService/ListRooms", lkClaims{Video: &videoGrant{RoomList: true}},
		map[string][]string{"names": {"hearth-connection-test"}})
	if err != nil {
		return err
	}
	// A 200 from something that is not LiveKit's Twirp API (a proxy's
	// page) is no answer: LiveKit's is a JSON object.
	var out map[string]json.RawMessage
	if body == nil || json.Unmarshal(body, &out) != nil {
		return errors.New("livekit: ListRooms: not LiveKit's answer")
	}
	return nil
}

// twirp calls one method of LiveKit's RoomService (its Twirp JSON API)
// about one LiveKit room, with an admin token for that room alone (and
// the right to close rooms). A room or participant not there (not_found)
// is a nil body and no error.
func (l *LiveKit) twirp(ctx context.Context, method, room string, in any) ([]byte, error) {
	return l.call(ctx, "livekit.RoomService/"+method, lkClaims{Video: &videoGrant{Room: room, RoomAdmin: true, RoomCreate: true}}, in)
}

var errLiveKitUnavailable = errors.New("livekit unavailable")

// call makes one Twirp JSON request to LiveKit with a token of the
// claims given, good for a minute.
func (l *LiveKit) call(ctx context.Context, method string, claims lkClaims, in any) ([]byte, error) {
	tok, err := l.sign(claims, time.Minute)
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(l.APIURL, "/")+"/twirp/"+method, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	client := l.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second, Transport: telemetry.Transport("livekit", nil)}
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode == http.StatusOK {
		return msg, nil
	}
	var reply struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(msg, &reply) == nil {
		switch {
		case res.StatusCode == http.StatusNotFound && reply.Code == "not_found":
			return nil, nil
		case reply.Code == "unavailable":
			return nil, fmt.Errorf("%w: %s: HTTP %d", errLiveKitUnavailable, method, res.StatusCode)
		}
	}
	// Errors reach job logs. A provider can echo a phone number or a
	// participant identity in the body or even the status text.
	return nil, fmt.Errorf("livekit: %s: HTTP %d", method, res.StatusCode)
}
