package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/auth/session"
	"hearth/internal/auth/tries"
	"hearth/internal/fault"
	"hearth/internal/kv"
)

// The system's contacts and calendars from the native app. The app sets
// up the phone's own Contacts, Calendar and Reminders against Hearth's
// CardDAV and CalDAV with an app password of their own, never the
// person's password. On Apple's systems that is a configuration profile,
// which Safari (iOS) or the Mac app downloads from an address: the
// address carries a one-time link, made here from the app's session or
// a signed-in browser (web Settings, opened in Safari on the phone),
// that lives DavProfileTTL and works once. The profile holds the app
// password's secret, so what Valkey keeps for the link has the secret
// sealed with the master key (secretbox): a copy of Valkey's data alone
// reveals no password.

// DavAccountPrefix is the start of the name every app password made for
// the system's contacts and calendars carries; the device's name follows
// in brackets.
const DavAccountPrefix = "Contacts and calendars"

// appPasswordNameMax is the longest app password name (the column's
// check and CreateAppPassword's).
const appPasswordNameMax = 64

// DavAccountName is the app password's name for a device: "Contacts and
// calendars (<device>)", the device's part trimmed so the whole stays
// within the 64 characters an app password's name may have.
func DavAccountName(device string) string {
	room := appPasswordNameMax - len([]rune(DavAccountPrefix+" ()"))
	if r := []rune(device); len(r) > room {
		device = string(r[:room])
	}
	return DavAccountPrefix + " (" + device + ")"
}

// DavProfileTTL is how long a profile's link waits to be opened.
const DavProfileTTL = 600 * time.Second

// davProfileBytes is the link token's randomness: 256 bits.
const davProfileBytes = 32

// errNoProfile is every refused download: the caller learns nothing more.
var errNoProfile = fault.NotFound

// davProfileRecord is what Valkey keeps under the link token's hash.
type davProfileRecord struct {
	UserID        int64  `json:"uid"`
	AppPasswordID int64  `json:"ap"`
	Sealed        []byte `json:"sealed"`
	// Mailboxes are the person's mail accounts (ids) chosen for the
	// profile's Exchange accounts; their passwords are made at download.
	Mailboxes []int64 `json:"mail,omitempty"`
}

// DavProfile is what a link opens: whose account, which app password and
// its secret, to be written into the profile.
type DavProfile struct {
	UserID        int64
	AppPasswordID int64
	Secret        string
	// Mailboxes chosen for the profile (mail account ids), in order.
	Mailboxes []int64
}

// davProfileKey is the link's place in Valkey: the token's SHA-256, never
// the token itself.
func davProfileKey(token string) string {
	h := sha256.Sum256([]byte(token))
	return kv.Prefix + "davprofile:" + hex.EncodeToString(h[:])
}

// davProfileContext binds a sealed secret to its link and app password,
// so a sealed value moved under another key does not open.
func davProfileContext(key string, apID int64) string {
	return "dav profile:" + key + ":" + strconv.FormatInt(apID, 10)
}

// DavProfileLink keeps an app password's secret for one download of a
// profile and returns the link's token. A fully signed-in session makes
// one: the native app's, or a browser's whose password was confirmed
// recently (the API's access rules, AppSession and Fresh, say which).
func (s *Service) DavProfileLink(ctx context.Context, from *session.Session, apID int64, secret string, mailboxes []int64) (string, error) {
	if from == nil || from.State != session.Full {
		return "", fault.Forbidden
	}
	b := make([]byte, davProfileBytes)
	rand.Read(b)
	token := base64.RawURLEncoding.EncodeToString(b)
	key := davProfileKey(token)
	sealed, err := s.box.Seal([]byte(secret), davProfileContext(key, apID))
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(davProfileRecord{UserID: from.UserID, AppPasswordID: apID, Sealed: sealed, Mailboxes: mailboxes})
	if err != nil {
		return "", err
	}
	if err := s.kv.Do(ctx, s.kv.B().Set().Key(key).Value(string(raw)).Nx().Px(DavProfileTTL).Build()).Error(); err != nil {
		return "", err
	}
	return token, nil
}

// TakeDavProfile spends a profile's link (GETDEL: once, even when two
// downloads race) and returns what it was made for. A token that is
// unknown, used or expired, or whose app password was revoked since
// (alive says whether it still exists), is fault.NotFound, counted
// against the network by the one count of wrong tries.
func (s *Service) TakeDavProfile(ctx context.Context, c Client, token string, alive func(userID, apID int64) (bool, error)) (DavProfile, error) {
	var out DavProfile
	err := s.Ticket(ctx, c, tries.DavProfile, errNoProfile, func() (bool, error) {
		rec, ok, err := s.takeDavProfile(ctx, token)
		if err != nil || !ok {
			return ok || err != nil, err
		}
		secret, err := s.box.Open(rec.Sealed, davProfileContext(davProfileKey(token), rec.AppPasswordID))
		if err != nil {
			return true, err
		}
		if ok, err := alive(rec.UserID, rec.AppPasswordID); err != nil || !ok {
			return ok || err != nil, err
		}
		out = DavProfile{UserID: rec.UserID, AppPasswordID: rec.AppPasswordID, Secret: string(secret), Mailboxes: rec.Mailboxes}
		return true, nil
	})
	return out, err
}

// takeDavProfile reads and deletes a link's record; ok is false when
// there is none (a text that cannot be a token costs no round trip).
func (s *Service) takeDavProfile(ctx context.Context, token string) (davProfileRecord, bool, error) {
	var rec davProfileRecord
	if b, err := base64.RawURLEncoding.DecodeString(token); err != nil || len(b) != davProfileBytes {
		return rec, false, nil
	}
	raw, err := s.kv.Do(ctx, s.kv.B().Getdel().Key(davProfileKey(token)).Build()).AsBytes()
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
