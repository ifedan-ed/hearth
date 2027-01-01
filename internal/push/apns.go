package push

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/netguard"
)

// APNsConfig is Apple's push service's token sign-in: a team's .p8 key
// (PEM text), its key ID, the team ID, and the topic (the app's bundle ID).
// VoIPTopic is Hearth Talk's VoIP topic (its bundle ID and ".voip"), which
// calls are pushed to; empty: calls do not ring closed iPhones.
type APNsConfig struct {
	Key       string
	KeyID     string
	TeamID    string
	Topic     string
	VoIPTopic string
}

// APNs sends to Apple's push service directly, without a middleman such
// as Expo's push service (Maintainer's choice for every app): one signed JWT,
// renewed every 40 minutes (Apple refuses tokens older than an hour and
// rate-limits renewing more often than every 20), over one reused HTTP/2
// connection per host.
type APNs struct {
	key    *ecdsa.PrivateKey
	keyID  string
	teamID string
	topic  string
	// voipTopic: calls' topic (APNsConfig.VoIPTopic); empty: calls off.
	voipTopic string
	client    *http.Client
	// hosts maps an environment to its service; replaced in tests.
	hosts map[string]string
	now   func() time.Time

	mu    sync.Mutex
	jwt   string
	jwtAt time.Time
}

// jwtLife is how long one provider token is used.
const jwtLife = 40 * time.Minute

// NewAPNs checks the key and makes the client.
func NewAPNs(c APNsConfig) (*APNs, error) {
	block, _ := pem.Decode([]byte(c.Key))
	if block == nil {
		return nil, errors.New("PUSH_APNS_KEY: not a PEM key")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("PUSH_APNS_KEY: %w", err)
	}
	ek, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("PUSH_APNS_KEY: not an EC key")
	}
	return &APNs{key: ek, keyID: c.KeyID, teamID: c.TeamID, topic: c.Topic, voipTopic: c.VoIPTopic,
		client: &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{
			DialContext:       netguard.Dialer(10 * time.Second).DialContext,
			ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
			IdleConnTimeout: 10 * time.Minute, MaxIdleConnsPerHost: 4,
		}},
		hosts: map[string]string{EnvProduction: "https://api.push.apple.com", EnvDevelopment: "https://api.sandbox.push.apple.com"},
		now:   time.Now}, nil
}

// token is the current provider token, signed anew when it is old.
func (a *APNs) token() (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.jwt != "" && a.now().Sub(a.jwtAt) < jwtLife {
		return a.jwt, nil
	}
	now := a.now()
	t := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{"iss": a.teamID, "iat": now.Unix()})
	t.Header["kid"] = a.keyID
	s, err := t.SignedString(a.key)
	if err != nil {
		return "", err
	}
	a.jwt, a.jwtAt = s, now
	return s, nil
}

// forget drops the provider token after Apple refused it.
func (a *APNs) forget() {
	a.mu.Lock()
	a.jwt = ""
	a.mu.Unlock()
}

// apnsPayload is what Apple delivers: the aps dictionary iOS reads, and
// the notification's own fields beside it for the app.
type apnsPayload struct {
	APS struct {
		Alert struct {
			Title string `json:"title"`
			Body  string `json:"body"`
		} `json:"alert"`
		Badge    int64  `json:"badge"`
		Sound    string `json:"sound"`
		ThreadID string `json:"thread-id,omitempty"`
		Category string `json:"category,omitempty"`
	} `json:"aps"`
	ID   int64  `json:"id,omitempty"`
	Kind string `json:"kind,omitempty"`
	Link string `json:"link,omitempty"`
	// Account as in Message.
	Account int64 `json:"account"`
}

// bellCategory is the category of a push of the bell, which the app
// registers: iOS tells an app that a notification was dismissed only for
// a category that asks for it, and the app then marks it read. An app
// that does not know the category takes no notice of it.
const bellCategory = "bell"

// Send delivers m to one device in an environment. ErrUnregistered means
// the token is dead and must be forgotten.
func (a *APNs) Send(ctx context.Context, env, device string, m Message) error {
	host, ok := a.hosts[env]
	if !ok {
		return fmt.Errorf("apns: unknown environment %q", env)
	}
	var p apnsPayload
	p.APS.Alert.Title, p.APS.Alert.Body = m.Title, m.Body
	p.APS.Badge, p.APS.Sound, p.APS.ThreadID = m.Badge, "default", m.Kind
	p.ID, p.Kind, p.Link, p.Account = m.ID, m.Kind, m.Link, m.Account
	if m.ID != 0 {
		p.APS.Category = bellCategory
	}
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return a.post(ctx, host, device, apnsHeaders{topic: a.topic, pushType: "alert", priority: "10"}, body)
}

// apnsHeaders is how Apple is to take one push: its topic, push type
// (alert for notifications and badges, voip for calls), priority (10 now,
// 5 when it may wait for the phone's convenience) and collapse id (pushes
// with the same one replace each other while undelivered; empty: none).
type apnsHeaders struct {
	topic, pushType, priority, collapseID string
}

// post sends one push's body to a device as h says.
func (a *APNs) post(ctx context.Context, host, device string, h apnsHeaders, body []byte) error {
	tok, err := a.token()
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, host+"/3/device/"+device, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("authorization", "bearer "+tok)
	req.Header.Set("apns-topic", h.topic)
	req.Header.Set("apns-push-type", h.pushType)
	req.Header.Set("apns-priority", h.priority)
	if h.collapseID != "" {
		req.Header.Set("apns-collapse-id", h.collapseID)
	}
	if h.pushType == "voip" {
		// A ring is now or never: Apple keeps no call to deliver later.
		req.Header.Set("apns-expiration", "0")
	}
	req.Header.Set("content-type", "application/json")
	res, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusOK {
		_, _ = io.Copy(io.Discard, res.Body)
		return nil
	}
	var e struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 4<<10)).Decode(&e)
	switch {
	case res.StatusCode == http.StatusGone, e.Reason == "BadDeviceToken", e.Reason == "Unregistered", e.Reason == "DeviceTokenNotForTopic":
		return fmt.Errorf("%w: apns %d %s", ErrUnregistered, res.StatusCode, e.Reason)
	case e.Reason == "ExpiredProviderToken", e.Reason == "InvalidProviderToken":
		a.forget()
	}
	return fmt.Errorf("apns: %d %s", res.StatusCode, e.Reason)
}
