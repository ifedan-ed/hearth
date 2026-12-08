package talk

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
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

// roomName is the LiveKit room of a call.
func roomName(call int64) string { return "hearth-call-" + strconv.FormatInt(call, 10) }

// callOfRoom reads a call's id back from its LiveKit room's name; false
// for a room that is not one of Hearth's calls.
func callOfRoom(name string) (int64, bool) {
	rest, ok := strings.CutPrefix(name, "hearth-call-")
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(rest, 10, 64)
	return id, err == nil && id > 0
}

// videoGrant is LiveKit's claim of what a token allows in a room.
type videoGrant struct {
	Room                 string `json:"room,omitempty"`
	RoomJoin             bool   `json:"roomJoin,omitempty"`
	RoomAdmin            bool   `json:"roomAdmin,omitempty"`
	RoomCreate           bool   `json:"roomCreate,omitempty"`
	CanPublish           *bool  `json:"canPublish,omitempty"`
	CanSubscribe         *bool  `json:"canSubscribe,omitempty"`
	CanPublishData       *bool  `json:"canPublishData,omitempty"`
	CanUpdateOwnMetadata *bool  `json:"canUpdateOwnMetadata,omitempty"`
}

type lkClaims struct {
	jwt.RegisteredClaims
	Name  string      `json:"name,omitempty"`
	Video *videoGrant `json:"video,omitempty"`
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

// JoinToken lets one person into one call's LiveKit room: publish their
// microphone, camera and screen, hear and see the others, and set their
// own attributes (a raised hand). The identity is the user's id (a
// meeting's guest's id negated), which is how webhooks name them back.
func (l *LiveKit) JoinToken(call, user int64, name string) (string, error) {
	yes := true
	return l.sign(lkClaims{RegisteredClaims: jwt.RegisteredClaims{Subject: strconv.FormatInt(user, 10)}, Name: name,
		Video: &videoGrant{Room: roomName(call), RoomJoin: true, CanPublish: &yes, CanSubscribe: &yes, CanPublishData: &yes, CanUpdateOwnMetadata: &yes}}, tokenLife)
}

// hook is the part of a LiveKit webhook Talk reads.
type hook struct {
	Event       string                 `json:"event"`
	Room        *struct{ Name string } `json:"room"`
	Participant *struct {
		Identity string `json:"identity"`
	} `json:"participant"`
}

// readHook checks a webhook's signature (a token of LiveKit's key whose
// sha256 claim is the body's) and reads it.
func (l *LiveKit) readHook(auth string, body []byte) (hook, error) {
	var c lkClaims
	_, err := jwt.ParseWithClaims(strings.TrimPrefix(auth, "Bearer "), &c, func(*jwt.Token) (any, error) { return []byte(l.Secret), nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(l.Key), jwt.WithLeeway(30*time.Second))
	if err != nil {
		return hook{}, ErrBadHook
	}
	sum := sha256.Sum256(body)
	want := base64.StdEncoding.EncodeToString(sum[:])
	if subtle.ConstantTimeCompare([]byte(c.Sha256), []byte(want)) != 1 {
		return hook{}, ErrBadHook
	}
	var h hook
	if err := json.Unmarshal(body, &h); err != nil {
		return hook{}, ErrBadHook
	}
	return h, nil
}

// removeParticipant takes someone out of a call's LiveKit room. Not
// there is no error.
func (l *LiveKit) removeParticipant(ctx context.Context, call, user int64) error {
	_, err := l.twirp(ctx, "RemoveParticipant", call, map[string]string{"room": roomName(call), "identity": strconv.FormatInt(user, 10)})
	return err
}

// deleteRoom closes a call's LiveKit room, which disconnects everyone
// still in it: a call that is over here is over for every device, even
// one whose event stream is down. Not there is no error.
func (l *LiveKit) deleteRoom(ctx context.Context, call int64) error {
	_, err := l.twirp(ctx, "DeleteRoom", call, map[string]string{"room": roomName(call)})
	return err
}

// sendData sends a small message to everyone in a call's room over
// LiveKit's reliable data channel, under a topic the pages listen for (a
// meeting's lobby changed: "hearth.lobby"). A room not there is no
// error: nobody is in it to tell.
func (l *LiveKit) sendData(ctx context.Context, call int64, topic string, data []byte) error {
	// The nonce lets LiveKit drop a repeat of the same request.
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	_, err := l.twirp(ctx, "SendData", call, map[string]any{"room": roomName(call), "data": data, "kind": "RELIABLE", "topic": topic, "nonce": nonce})
	return err
}

// participants says who LiveKit has in a call's room now (by user id);
// none when the room is not there (closed, or never opened).
func (l *LiveKit) participants(ctx context.Context, call int64) ([]int64, error) {
	body, err := l.twirp(ctx, "ListParticipants", call, map[string]string{"room": roomName(call)})
	if err != nil || body == nil {
		return nil, err
	}
	var out struct {
		Participants []struct {
			Identity string `json:"identity"`
		} `json:"participants"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("livekit: participants: %w", err)
	}
	ids := make([]int64, 0, len(out.Participants))
	for _, p := range out.Participants {
		if id, ok := userOf(p.Identity); ok && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// twirp calls one method of LiveKit's RoomService (its Twirp JSON API)
// about a call's room, with an admin token for that room alone (and the
// right to close rooms). A room or participant not there (not_found) is
// a nil body and no error.
func (l *LiveKit) twirp(ctx context.Context, method string, call int64, in any) ([]byte, error) {
	tok, err := l.sign(lkClaims{Video: &videoGrant{Room: roomName(call), RoomAdmin: true, RoomCreate: true}}, time.Minute)
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(l.APIURL, "/")+"/twirp/livekit.RoomService/"+method, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	client := l.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	switch {
	case res.StatusCode == http.StatusOK:
		return msg, nil
	case res.StatusCode == http.StatusNotFound && bytes.Contains(msg, []byte("not_found")):
		return nil, nil
	}
	return nil, fmt.Errorf("livekit: %s: %s: %.200s", method, res.Status, msg)
}
