package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Config is the agent's settings, from the environment; every one is
// required, and a missing one stops the start naming it.
type Config struct {
	// DIALIN_LISTEN: where the agent answers its health check
	// (host:port, on loopback in the deployment).
	Listen string
	// LIVEKIT_URL (ws://) and LIVEKIT_API_URL (http://): Hearth's
	// LiveKit, for joining rooms and for its API.
	LiveKitURL string
	APIURL     string
	// LIVEKIT_KEY and LIVEKIT_SECRET: the key pair LiveKit runs with, the
	// same as Hearth's (CALLS_LIVEKIT_KEY and CALLS_LIVEKIT_SECRET). It
	// signs the agent's tokens and its requests to Hearth.
	Key    string
	Secret string
	// HEARTH_URL: Hearth's own address for the agent (http://host:port).
	HearthURL string
}

// configFromEnv reads the settings.
func configFromEnv() (Config, error) {
	var missing []string
	get := func(k string) string {
		v := strings.TrimSpace(os.Getenv(k))
		if v == "" {
			missing = append(missing, k)
		}
		return v
	}
	c := Config{Listen: get("DIALIN_LISTEN"), LiveKitURL: get("LIVEKIT_URL"), APIURL: strings.TrimRight(get("LIVEKIT_API_URL"), "/"),
		Key: get("LIVEKIT_KEY"), Secret: get("LIVEKIT_SECRET"), HearthURL: strings.TrimRight(get("HEARTH_URL"), "/")}
	if len(missing) > 0 {
		return c, fmt.Errorf("dialin: set %s", strings.Join(missing, ", "))
	}
	if len(c.Secret) < 32 {
		return c, errors.New("dialin: LIVEKIT_SECRET: at least 32 characters")
	}
	return c, nil
}

// grant is LiveKit's claim of what a token allows in a room.
type grant struct {
	Room           string `json:"room,omitempty"`
	RoomJoin       bool   `json:"roomJoin,omitempty"`
	RoomAdmin      bool   `json:"roomAdmin,omitempty"`
	RoomCreate     bool   `json:"roomCreate,omitempty"`
	RoomList       bool   `json:"roomList,omitempty"`
	CanPublish     *bool  `json:"canPublish,omitempty"`
	CanSubscribe   *bool  `json:"canSubscribe,omitempty"`
	CanPublishData *bool  `json:"canPublishData,omitempty"`
}

type claims struct {
	jwt.RegisteredClaims
	Name   string `json:"name,omitempty"`
	Video  *grant `json:"video,omitempty"`
	Sha256 string `json:"sha256,omitempty"`
}

// token signs claims with the key pair for a minute (subject: the
// identity, if any). A join token is used once, to connect.
func (c Config) token(cl claims, subject string) (string, error) {
	now := time.Now()
	cl.Issuer, cl.Subject = c.Key, subject
	cl.NotBefore = jwt.NewNumericDate(now.Add(-10 * time.Second))
	cl.ExpiresAt = jwt.NewNumericDate(now.Add(time.Minute))
	return jwt.NewWithClaims(jwt.SigningMethodHS256, cl).SignedString([]byte(c.Secret))
}

// signBody is the Authorization for a body: a token whose sha256 claim is
// the body's, as LiveKit signs its webhooks and Hearth checks the agent's
// requests (internal/talk livekit.go, signed).
func (c Config) signBody(body []byte) (string, error) {
	sum := sha256.Sum256(body)
	return c.token(claims{Sha256: base64.StdEncoding.EncodeToString(sum[:])}, "")
}

// errNotFound is LiveKit's not_found: a room already closed.
var errNotFound = errors.New("not found")

// client makes the agent's HTTP requests.
var client = &http.Client{Timeout: 10 * time.Second}

// post sends a body of the content type with an Authorization and reads
// a JSON answer into out (nil: none wanted); anything but 200 is an error
// naming the status.
func post(ctx context.Context, url, ctype, auth string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+auth)
	req.Header.Set("Content-Type", ctype)
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode == http.StatusNotFound && bytes.Contains(msg, []byte("not_found")) {
		return errNotFound
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s: %.200s", url, res.Status, msg)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(msg, out)
}

// waitingRooms are LiveKit's dial-in waiting rooms now.
func (c Config) waitingRooms(ctx context.Context) ([]string, error) {
	tok, err := c.token(claims{Video: &grant{RoomList: true}}, "")
	if err != nil {
		return nil, err
	}
	var out struct {
		Rooms []struct {
			Name string `json:"name"`
		} `json:"rooms"`
	}
	if err := post(ctx, c.APIURL+"/twirp/livekit.RoomService/ListRooms", "application/json", tok, []byte("{}"), &out); err != nil {
		return nil, err
	}
	var names []string
	for _, r := range out.Rooms {
		if strings.HasPrefix(r.Name, waitRoomPrefix) {
			names = append(names, r.Name)
		}
	}
	return names, nil
}

// deleteRoom closes a LiveKit room (a caller's waiting room), which
// hangs up the phone call in it.
func (c Config) deleteRoom(ctx context.Context, room string) error {
	tok, err := c.token(claims{Video: &grant{Room: room, RoomAdmin: true, RoomCreate: true}}, "")
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"room": room})
	if err := post(ctx, c.APIURL+"/twirp/livekit.RoomService/DeleteRoom", "application/json", tok, body, nil); err != nil && !errors.Is(err, errNotFound) {
		return err
	}
	return nil
}

// hearth is Hearth's dial-in API (internal/talk dialin.go), the Hearth a
// session asks.
type hearth struct{ cfg Config }

func (h hearth) Pin(ctx context.Context, c Caller, pin string) (Reply, error) {
	return h.ask(ctx, "pin", struct {
		Caller
		Pin string `json:"pin"`
	}{c, pin})
}

func (h hearth) Wait(ctx context.Context, c Caller) (Reply, error) {
	return h.ask(ctx, "wait", c)
}

func (h hearth) ask(ctx context.Context, what string, in any) (Reply, error) {
	body, _ := json.Marshal(in)
	auth, err := h.cfg.signBody(body)
	if err != nil {
		return Reply{}, err
	}
	var r Reply
	// Sent as LiveKit sends its webhooks (application/webhook+json): Hearth
	// reads the body as signed bytes, not as a form it checks itself.
	err = post(ctx, h.cfg.HearthURL+"/api/v1/talk/dialin/"+what, "application/webhook+json", auth, body, &r)
	return r, err
}
