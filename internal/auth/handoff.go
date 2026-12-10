package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/audit"
	"hearth/internal/auth/session"
	"hearth/internal/auth/tries"
	"hearth/internal/fault"
	"hearth/internal/kv"
)

// One app signing another in on the same device: the Hearth app, signed
// in, hands Hearth Talk (an app of its own) a sign-in, so the person signs
// in once for both (docs/decisions.md, "Hearth Talk signed in by Hearth").
// The Hearth app asks, with its Bearer session, for a code: 256 random
// bits that live AppHandoffTTL and work once, bound to that session. It
// gives the code to Talk on the device (Talk's own URL scheme or the
// shared keychain group; never the network). Talk exchanges it for an app
// session of its own: its own token and its own row in the person's
// sessions, marked as handed off, signed in as the parent was. It is the
// parent's child (session.CreateAppChild): signing the Hearth app out, or
// ending its session from the sessions list, ends Talk's too (Talk then
// hears 401 unauthorized); signing Talk out ends only Talk's.

// AppHandoffTTL is how long a handoff code waits to be exchanged.
const AppHandoffTTL = 60 * time.Second

// appHandoffBytes is the code's randomness: 256 bits.
const appHandoffBytes = 32

// AppClients are the apps a session may be handed to: Hearth Talk alone.
var AppClients = []string{"talk"}

// errHandoff is every refused exchange; the caller learns nothing more.
var errHandoff = fault.New(401, "handoff_refused", "Sign in again")

// appHandoff is what Valkey keeps under the code's hash: which app session
// handed off, for whom, to which app and device.
type appHandoff struct {
	Session  string `json:"sid"`
	UserID   int64  `json:"uid"`
	Client   string `json:"client"`
	Device   string `json:"device"`
	Platform string `json:"platform"`
}

// appHandoffKey is the code's place in Valkey: its SHA-256, never the code.
func appHandoffKey(code string) string {
	h := sha256.Sum256([]byte(code))
	return kv.Prefix + "handoff:" + hex.EncodeToString(h[:])
}

// AppHandoff makes a code that signs `client` in on the device, for an
// app session (the Hearth app's), recorded in the audit log.
func (s *Service) AppHandoff(ctx context.Context, app *session.Session, client, device, platform string) (string, error) {
	if app == nil || !app.App || app.State != session.Full || app.Parent != "" {
		// A handed-off session hands nothing on: one level, always the
		// Hearth app's own sign-in at the root.
		return "", ErrAppOnly
	}
	b := make([]byte, appHandoffBytes)
	rand.Read(b)
	code := base64.RawURLEncoding.EncodeToString(b)
	raw, err := json.Marshal(appHandoff{Session: app.ID, UserID: app.UserID, Client: client, Device: device, Platform: platform})
	if err != nil {
		return "", err
	}
	if err := s.kv.Do(ctx, s.kv.B().Set().Key(appHandoffKey(code)).Value(string(raw)).Nx().Px(AppHandoffTTL).Build()).Error(); err != nil {
		return "", err
	}
	row, err := s.user(ctx, app.UserID)
	if err != nil {
		return "", err
	}
	if err := s.record(ctx, actorOf(row), audit.AppHandoffMade, target(row), map[string]any{"client": client, "device": device, "platform": platform}); err != nil {
		return "", err
	}
	return code, nil
}

// ExchangeAppHandoff turns a code into the other app's own session. Taking
// the code deletes it (GETDEL), so it works once even when two requests
// race. A code that is unknown, used, expired, or whose parent session or
// account has ended since is refused alike (errHandoff), and counted
// against the network (internal/auth/tries), as a web ticket is. Only an
// app may exchange (X-Hearth-Client: app): a browser gets ErrAppOnly.
func (s *Service) ExchangeAppHandoff(ctx context.Context, c Client, code string) (Result, error) {
	if !c.App {
		return Result{}, ErrAppOnly
	}
	try, err := s.begin(ctx, c, tries.AppHandoff, "", "", "")
	if err != nil {
		return Result{}, err
	}
	rec, ok, err := s.takeAppHandoff(ctx, code)
	if err != nil {
		try.Void(ctx)
		return Result{}, err
	}
	var parent *session.Session
	if ok {
		if parent, err = s.sessions.Find(ctx, rec.UserID, rec.Session); err != nil {
			return Result{}, err
		}
	}
	if parent != nil {
		if alive, err := s.sessions.Alive(ctx, parent.ID); err != nil {
			return Result{}, err
		} else if !alive || !parent.App || parent.State != session.Full {
			parent = nil
		}
	}
	if parent == nil {
		_ = s.record(ctx, audit.Actor{}, audit.SigninFailed, audit.Target{Type: "user"}, map[string]any{"step": "app_handoff"})
		return Result{}, try.Wrong(ctx, errHandoff)
	}
	row, err := s.user(ctx, parent.UserID)
	if err != nil || row.DisabledAt != nil {
		return Result{}, errHandoff
	}
	token, child, err := s.sessions.CreateAppChild(ctx, parent, rec.Client, rec.Device, c.ip(), c.UserAgent)
	if err != nil {
		return Result{}, err
	}
	err = s.record(ctx, actorOf(row), audit.AppFromHandoff, target(row),
		map[string]any{"client": rec.Client, "device": rec.Device, "platform": rec.Platform, "method": parent.Method})
	return Result{Token: token, Session: child, UserID: row.ID}, err
}

// takeAppHandoff reads and deletes a code; ok is false when there is none
// (or the text cannot be one, which costs no Valkey round trip).
func (s *Service) takeAppHandoff(ctx context.Context, code string) (appHandoff, bool, error) {
	var rec appHandoff
	if b, err := base64.RawURLEncoding.DecodeString(code); err != nil || len(b) != appHandoffBytes {
		return rec, false, nil
	}
	raw, err := s.kv.Do(ctx, s.kv.B().Getdel().Key(appHandoffKey(code)).Build()).AsBytes()
	if valkey.IsValkeyNil(err) {
		return rec, false, nil
	}
	if err != nil {
		return rec, false, err
	}
	if err := json.Unmarshal(raw, &rec); err != nil {
		return rec, false, err
	}
	return rec, true, nil
}
