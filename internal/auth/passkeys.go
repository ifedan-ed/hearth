package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"hearth/internal/audit"
	"hearth/internal/auth/session"
	"hearth/internal/auth/tries"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/kv"
)

// ceremonyTTL is how long a passkey prompt may stay open.
const ceremonyTTL = 5 * time.Minute

// passkeyStartsPerNetwork and passkeyStartsOverall are how many passkey
// sign-ins may begin in a minute (startGate). The sign-in page begins one by
// itself each time it opens, for the browser's suggestions, so a network's
// share is high; past it the page offers none by itself and a pressed button
// says to wait. A prompt is under half a kilobyte: 25 MB at the most.
const (
	passkeyStartsPerNetwork = 300
	passkeyStartsOverall    = 10000
)

var errPasskey = fault.New(401, "passkey_failed", "The passkey was not accepted")

// Passkey is one registered passkey as listed.
type Passkey struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
}

// ceremonyKey is where the challenge of one passkey prompt waits for its
// answer; kind keeps a registration's challenge from answering a sign-in.
func ceremonyKey(kind, id string) string { return kv.Prefix + "wa:" + kind + ":" + id }

func (s *Service) saveCeremony(ctx context.Context, key string, data *webauthn.SessionData) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return s.kv.Do(ctx, s.kv.B().Set().Key(key).Value(string(raw)).Px(ceremonyTTL).Build()).Error()
}

// takeCeremony returns a prompt's challenge and deletes it: each one is
// answered once.
func (s *Service) takeCeremony(ctx context.Context, key string) (webauthn.SessionData, error) {
	var data webauthn.SessionData
	raw, err := s.kv.Do(ctx, s.kv.B().Getdel().Key(key).Build()).AsBytes()
	if err != nil {
		return data, errPasskey
	}
	return data, json.Unmarshal(raw, &data)
}

// BeginPasskeyRegistration starts adding a passkey to a signed-in account.
// The passkey is made discoverable, so it can also sign in without a
// password, and existing ones are excluded so one device is not added twice.
func (s *Service) BeginPasskeyRegistration(ctx context.Context, sess *session.Session) (*protocol.CredentialCreation, error) {
	row, err := s.user(ctx, sess.UserID)
	if err != nil {
		return nil, err
	}
	if row.Kind == "guest" {
		return nil, errGuestCodesOnly
	}
	u, _, err := s.loadWA(ctx, store.New(s.pool), row)
	if err != nil {
		return nil, err
	}
	exclude := make([]protocol.CredentialDescriptor, len(u.creds))
	for i, c := range u.creds {
		exclude[i] = c.Descriptor()
	}
	opts, data, err := s.webauthn.BeginRegistration(u,
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey: protocol.ResidentKeyRequirementRequired, RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification: protocol.VerificationPreferred,
		}),
		webauthn.WithExclusions(exclude),
		// PRF asked for at creation, so a security key turns on the secret
		// behind it for this passkey: Talk opens a person's messages on the
		// device with it (docs/talk-format.md, "Unlock wraps"). The secret
		// itself is asked for at sign-in by the browser and never sent here.
		webauthn.WithExtensions(webauthn.WithExtensionPRFSupport()))
	if err != nil {
		return nil, err
	}
	return opts, s.saveCeremony(ctx, ceremonyKey("reg", sess.ID), data)
}

// FinishPasskeyRegistration stores the new passkey under name.
func (s *Service) FinishPasskeyRegistration(ctx context.Context, sess *session.Session, name string, body []byte) (Passkey, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 64 {
		return Passkey{}, fault.Invalid("name", "Use 1 to 64 characters")
	}
	data, err := s.takeCeremony(ctx, ceremonyKey("reg", sess.ID))
	if err != nil {
		return Passkey{}, err
	}
	row, err := s.user(ctx, sess.UserID)
	if err != nil {
		return Passkey{}, err
	}
	if row.Kind == "guest" {
		return Passkey{}, errGuestCodesOnly
	}
	u, _, err := s.loadWA(ctx, store.New(s.pool), row)
	if err != nil {
		return Passkey{}, err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(body)
	if err != nil {
		return Passkey{}, errPasskey
	}
	cred, err := s.webauthn.CreateCredential(u, data, parsed)
	if err != nil {
		return Passkey{}, errPasskey
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		return Passkey{}, err
	}
	var out Passkey
	err = s.inTx(ctx, func(q *store.Queries) error {
		pk, err := q.CreatePasskey(ctx, store.CreatePasskeyParams{UserID: row.ID, CredentialID: cred.ID, Name: name, Data: raw})
		if db.IsUniqueViolation(err) {
			return fault.Conflict("passkey_exists", "This passkey is already registered")
		}
		if err != nil {
			return err
		}
		out = Passkey{ID: pk.ID, Name: pk.Name, CreatedAt: pk.CreatedAt}
		return audit.Record(ctx, q, actorOf(row), audit.PasskeyAdded, target(row), map[string]any{"name": name})
	})
	if err != nil {
		return Passkey{}, err
	}
	s.NotifySecurity(ctx, row.ID, "New passkey: "+name)
	return out, nil
}

// BeginPasskeySecondFactor starts the passkey step of a pending sign-in.
func (s *Service) BeginPasskeySecondFactor(ctx context.Context, pending *session.Session) (*protocol.CredentialAssertion, error) {
	row, err := s.pendingUser(ctx, pending)
	if err != nil {
		return nil, err
	}
	u, _, err := s.loadWA(ctx, store.New(s.pool), row)
	if err != nil {
		return nil, err
	}
	if len(u.creds) == 0 {
		return nil, errPasskey
	}
	opts, data, err := s.webauthn.BeginLogin(u, webauthn.WithUserVerification(protocol.VerificationPreferred))
	if err != nil {
		return nil, err
	}
	return opts, s.saveCeremony(ctx, ceremonyKey("2fa", pending.ID), data)
}

// FinishPasskeySecondFactor completes a pending sign-in with a passkey.
func (s *Service) FinishPasskeySecondFactor(ctx context.Context, c Client, pending *session.Session, body []byte) (Result, error) {
	row, err := s.pendingUser(ctx, pending)
	if err != nil {
		return Result{}, err
	}
	// A passkey's answer cannot be guessed: a failed one counts against
	// the network only (internal/auth/tries).
	try, err := s.begin(ctx, c, tries.Passkey, "", "", row.Username)
	if err != nil {
		return Result{}, err
	}
	data, err := s.takeCeremony(ctx, ceremonyKey("2fa", pending.ID))
	if err != nil {
		return Result{}, err
	}
	q := store.New(s.pool)
	u, keys, err := s.loadWA(ctx, q, row)
	if err != nil {
		return Result{}, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(body)
	if err != nil {
		return Result{}, s.secondFailed(ctx, try, row, MethodPasskey)
	}
	cred, err := s.webauthn.ValidateLogin(u, data, parsed)
	if err != nil || cred.Authenticator.CloneWarning {
		return Result{}, s.secondFailed(ctx, try, row, MethodPasskey)
	}
	if err := s.notePasskeyUse(ctx, q, keys, cred); err != nil {
		return Result{}, err
	}
	return s.signIn(ctx, c, row, pending.WithSecond(MethodPasskey), pending)
}

// notePasskeyUse saves the passkey's new signature counter and flags.
func (s *Service) notePasskeyUse(ctx context.Context, q *store.Queries, keys []store.Passkey, cred *webauthn.Credential) error {
	if s.lookBack {
		return nil
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	for _, k := range keys {
		if bytes.Equal(k.CredentialID, cred.ID) {
			return q.UpdatePasskeyUse(ctx, store.UpdatePasskeyUseParams{ID: k.ID, Data: raw})
		}
	}
	return errPasskey
}

// BeginPasskeySignin starts signing in with a passkey alone, no username:
// the browser offers the passkeys it has for Hearth. The passkey must
// verify the person (PIN, fingerprint, face), so it stands for both
// factors. The returned id ties the answer to this prompt.
func (s *Service) BeginPasskeySignin(ctx context.Context, c Client) (string, *protocol.CredentialAssertion, error) {
	// Anyone may ask, and each prompt is kept for ceremonyTTL.
	if err := s.passkeyStarts.begin(ctx, c); err != nil {
		return "", nil, err
	}
	opts, data, err := s.webauthn.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return "", nil, err
	}
	id := randomCode(16)
	return id, opts, s.saveCeremony(ctx, ceremonyKey("login", id), data)
}

// FinishPasskeySignin signs in with the passkey's answer.
func (s *Service) FinishPasskeySignin(ctx context.Context, c Client, id string, body []byte) (Result, error) {
	// Counted against the network only, as in the second step.
	try, err := s.begin(ctx, c, tries.Passkey, "", "", "")
	if err != nil {
		return Result{}, err
	}
	data, err := s.takeCeremony(ctx, ceremonyKey("login", id))
	if err != nil {
		return Result{}, err
	}
	fail := func() (Result, error) {
		_ = s.record(ctx, audit.Actor{}, audit.SigninFailed, audit.Target{Type: "user"}, map[string]any{"step": "passkey"})
		return Result{}, try.Wrong(ctx, errPasskey)
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(body)
	if err != nil {
		return fail()
	}
	q := store.New(s.pool)
	var found *waUser
	var keys []store.Passkey
	handler := func(rawID, userHandle []byte) (webauthn.User, error) {
		row, err := q.GetUserByWebauthnHandle(ctx, userHandle)
		if err != nil {
			return nil, err
		}
		found, keys, err = s.loadWA(ctx, q, row)
		return found, err
	}
	_, cred, err := s.webauthn.ValidatePasskeyLogin(handler, data, parsed)
	if err != nil && found == nil {
		// Perhaps the passkey of a sign-up waiting for an admin
		// (internal/users signup.go): checked against it in full before
		// the answer says so.
		if waiting, ok := s.waitingPasskey(ctx, q, data, parsed); ok {
			try.Right(ctx)
			return Result{}, signupRefusal(waiting)
		}
	}
	if err != nil || found == nil || cred.Authenticator.CloneWarning {
		return fail()
	}
	if found.row.DisabledAt != nil {
		return Result{}, errDisabled
	}
	if err := s.notePasskeyUse(ctx, q, keys, cred); err != nil {
		return Result{}, err
	}
	return s.signIn(ctx, c, found.row, session.SigninPasskey, nil)
}

// waitingPasskey says whether a passkey sign-in's answer is a valid one
// of a sign-up waiting for an admin: its handle names one, and the
// answer verifies against the passkey kept with it.
func (s *Service) waitingPasskey(ctx context.Context, q *store.Queries, data webauthn.SessionData, parsed *protocol.ParsedCredentialAssertionData) (store.Signup, bool) {
	if len(parsed.Response.UserHandle) == 0 {
		return store.Signup{}, false
	}
	row, err := q.WaitingSignupByHandle(ctx, parsed.Response.UserHandle)
	if err != nil {
		return store.Signup{}, false
	}
	u := signupUser(row)
	var c webauthn.Credential
	if json.Unmarshal(row.Passkey, &c) != nil {
		return store.Signup{}, false
	}
	u.creds = []webauthn.Credential{c}
	handler := func(rawID, userHandle []byte) (webauthn.User, error) { return u, nil }
	if _, _, err := s.webauthn.ValidatePasskeyLogin(handler, data, parsed); err != nil {
		return store.Signup{}, false
	}
	return row, true
}

// ListPasskeys lists a person's passkeys.
func (s *Service) ListPasskeys(ctx context.Context, userID int64) ([]Passkey, error) {
	rows, err := store.New(s.pool).ListPasskeys(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Passkey, len(rows))
	for i, r := range rows {
		out[i] = Passkey{ID: r.ID, Name: r.Name, CreatedAt: r.CreatedAt, LastUsedAt: r.LastUsedAt}
	}
	return out, nil
}

// RenamePasskey renames one of a person's passkeys.
func (s *Service) RenamePasskey(ctx context.Context, userID, id int64, name string) error {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 64 {
		return fault.Invalid("name", "Use 1 to 64 characters")
	}
	n, err := store.New(s.pool).RenamePasskey(ctx, store.RenamePasskeyParams{ID: id, UserID: userID, Name: name})
	if err == nil && n == 0 {
		return fault.NotFound
	}
	return err
}

// DeletePasskey removes one of a person's passkeys.
func (s *Service) DeletePasskey(ctx context.Context, userID, id int64) error {
	row, err := s.user(ctx, userID)
	if err != nil {
		return err
	}
	var name string
	err = s.inTx(ctx, func(q *store.Queries) error {
		name, err = q.DeletePasskey(ctx, store.DeletePasskeyParams{ID: id, UserID: userID})
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, q, actorOf(row), audit.PasskeyRemoved, target(row), map[string]any{"name": name})
	})
	if err == nil {
		s.NotifySecurity(ctx, userID, "Passkey removed: "+name)
	}
	return err
}

// BeginPasskeyConfirm starts confirming it is the person with one of
// their own passkeys, instead of their password (Maintainer, 2026-12-04:
// opening hidden photos asks as Passwords does). The passkey must verify
// the person (PIN, fingerprint, face). It answers false when they have no
// passkey (the password is asked instead).
func (s *Service) BeginPasskeyConfirm(ctx context.Context, sess *session.Session) (*protocol.CredentialAssertion, bool, error) {
	row, err := s.user(ctx, sess.UserID)
	if err != nil {
		return nil, false, err
	}
	u, _, err := s.loadWA(ctx, store.New(s.pool), row)
	if err != nil {
		return nil, false, err
	}
	if len(u.creds) == 0 {
		return nil, false, nil
	}
	opts, data, err := s.webauthn.BeginLogin(u, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, false, err
	}
	return opts, true, s.saveCeremony(ctx, ceremonyKey("confirm", sess.ID), data)
}

// FinishPasskeyConfirm records the confirmation from the passkey's
// answer, as ConfirmPassword does from the password.
func (s *Service) FinishPasskeyConfirm(ctx context.Context, c Client, sess *session.Session, body []byte) error {
	row, err := s.user(ctx, sess.UserID)
	if err != nil {
		return err
	}
	try, err := s.begin(ctx, c, tries.Passkey, "", "", row.Username)
	if err != nil {
		return err
	}
	data, err := s.takeCeremony(ctx, ceremonyKey("confirm", sess.ID))
	if err != nil {
		return err
	}
	q := store.New(s.pool)
	u, keys, err := s.loadWA(ctx, q, row)
	if err != nil {
		return err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(body)
	if err != nil {
		return try.Wrong(ctx, errPasskey)
	}
	cred, err := s.webauthn.ValidateLogin(u, data, parsed)
	if err != nil || cred.Authenticator.CloneWarning {
		return try.Wrong(ctx, errPasskey)
	}
	if err := s.notePasskeyUse(ctx, q, keys, cred); err != nil {
		return err
	}
	if err := s.sessions.Confirm(ctx, sess); err != nil {
		return err
	}
	return s.record(ctx, actorOf(row), audit.PasswordConfirmed, target(row), map[string]any{"method": "passkey"})
}
