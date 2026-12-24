package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/users"
)

// Sync devices (docs/sync-api.md 3.3 to 3.6): the computers and phones
// that run Hearth's own sync engine. A device is a row of the person's
// device list; it signs in one of three ways (Device* below). A device
// with its own token ('token') got it through the browser grant
// (syncgrant.go); the phone app's session and app passwords already sign
// in, and register the device they speak for.
//
// What a sync token opens is decided in internal/httpapi's access check
// (only the sync API, WebDAV of the person's files and the event stream);
// this file knows who a token is and keeps the device list.

// How a device signs in (sync_devices.auth).
const (
	DeviceToken    = "token"
	DeviceApp      = "app"
	DevicePassword = "password"
)

// Token states (sync_device_tokens.state).
const (
	tokenCurrent = "current"
	tokenNext    = "next"
	tokenOld     = "old"
)

// SyncTokenPrefix starts every sync token: "hsd_" and 43 base64url
// characters (32 random bytes).
const SyncTokenPrefix = "hsd_"

// SyncTokenRotateDays is how often a client rotates its token (3.4,
// Maintainer's answer of 2026-11-24: every 30 days); announced in hello's
// limits.
const SyncTokenRotateDays = 30

// Refusals of a device's sign-in (14.1).
var (
	ErrDeviceRevoked   = fault.New(401, "device_revoked", "This device was disconnected from Hearth")
	ErrAccountDisabled = fault.New(403, "account_disabled", "This account is disabled")
	// ErrGuestSync: a guest's sign-in opens nothing of the sync API, by
	// any credential and any door (3.5, R34; Maintainer's to confirm).
	ErrGuestSync = fault.New(403, "forbidden", "Guests cannot sync")
	errSyncToken = fault.New(401, "unauthorized", "Connect this device again")
)

// errPromoted rolls back a promotion another request already made.
var errPromoted = errors.New("token already promoted")

// SyncDevice is one device of the person's list.
type SyncDevice struct {
	ID          int64
	UserID      int64
	Name        string
	Platform    string
	Client      string
	Auth        string
	Created     time.Time
	LastSeen    *time.Time
	LastAddress string
	// EpochWrites: the device has sent its epochs with a write
	// (docs/sync-api.md 8.1, feature epoch-writes), and every write of its
	// must carry them from then on.
	EpochWrites bool
	// appPasswordID and sessionID: the credential an 'app' or 'password'
	// device speaks through, which it ends with.
	appPasswordID int64
	sessionID     string
}

// APIID is the device's id as the API names it ("d_81").
func (d SyncDevice) APIID() string { return DeviceAPIID(d.ID) }

// DeviceAPIID is a device id as the API names it.
func DeviceAPIID(id int64) string { return "d_" + strconv.FormatInt(id, 10) }

// ParseDeviceID reads an API device id; false for anything this server
// does not make.
func ParseDeviceID(s string) (int64, bool) {
	rest, ok := strings.CutPrefix(s, "d_")
	if !ok || rest == "" || len(rest) > 19 || rest[0] == '0' {
		return 0, false
	}
	n, err := strconv.ParseInt(rest, 10, 64)
	return n, err == nil && n > 0
}

func deviceOf(r store.SyncDevice) SyncDevice {
	d := SyncDevice{ID: r.ID, UserID: r.UserID, Name: r.Name, Platform: r.Platform, Client: r.Client, Auth: r.Auth,
		Created: r.CreatedAt, LastSeen: r.LastSeenAt, LastAddress: r.LastAddress, EpochWrites: r.EpochWrites}
	if r.AppPasswordID != nil {
		d.appPasswordID = *r.AppPasswordID
	}
	if r.SessionID != nil {
		d.sessionID = *r.SessionID
	}
	return d
}

func newSyncToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return SyncTokenPrefix + base64.RawURLEncoding.EncodeToString(b)
}

// syncTokenHash is how a token is kept: only its SHA-256.
func syncTokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// IsSyncToken says whether a Bearer token is a sync token by its form, so
// the access check can send it to the sync rules without a lookup.
func IsSyncToken(token string) bool { return strings.HasPrefix(token, SyncTokenPrefix) }

// validSyncToken: the prefix and exactly 43 base64url characters.
func validSyncToken(token string) bool {
	rest, ok := strings.CutPrefix(token, SyncTokenPrefix)
	if !ok || len(rest) != 43 {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(rest)
	return err == nil
}

func (s *Service) createDevice(ctx context.Context, p store.CreateSyncDeviceParams) (SyncDevice, error) {
	r, err := store.New(s.pool).CreateSyncDevice(ctx, p)
	if err != nil {
		return SyncDevice{}, err
	}
	return deviceOf(r), nil
}

func (s *Service) syncDevice(ctx context.Context, id int64) (SyncDevice, error) {
	r, err := store.New(s.pool).GetSyncDevice(ctx, id)
	if db.NotFound(err) {
		return SyncDevice{}, ErrDeviceRevoked
	}
	if err != nil {
		return SyncDevice{}, err
	}
	return deviceOf(r), nil
}

// MarkEpochWrites records that a device sends its epochs with its writes
// (EpochWrites). Once only: a device already marked is not written to.
func (s *Service) MarkEpochWrites(ctx context.Context, d SyncDevice) error {
	if d.EpochWrites {
		return nil
	}
	return store.New(s.pool).MarkSyncDeviceEpochWrites(ctx, d.ID)
}

// idle says whether a device has gone unused past SYNC_TOKEN_IDLE_DAYS
// (0: never).
func (s *Service) idle(lastSeen *time.Time, created time.Time) bool {
	if s.syncIdleDays <= 0 {
		return false
	}
	last := created
	if lastSeen != nil {
		last = *lastSeen
	}
	return now().Sub(last) > time.Duration(s.syncIdleDays)*24*time.Hour
}

// SyncTokenUser is who a sync token signs in as (every request with one):
// the account and the device. In order:
//   - an unknown token: 401 unauthorized;
//   - a token replaced by a rotation, more than rotationWindow after its
//     successor's first use: two holders. The device is removed at once
//     (both tokens end), the person is notified, the Security log records
//     it: 401 device_revoked. Inside the window it is served (R28);
//   - the successor's first use starts the window of the token it
//     replaced (3.4);
//   - unused past the idle limit: the device goes, 401 unauthorized;
//   - a disabled account: 403 account_disabled.
//
// The device's last use and address are recorded (at most once a minute).
func (s *Service) SyncTokenUser(ctx context.Context, c Client, token string) (store.User, SyncDevice, error) {
	if !validSyncToken(token) {
		return store.User{}, SyncDevice{}, errSyncToken
	}
	q := store.New(s.pool)
	hash := syncTokenHash(token)
	t, err := q.FindSyncToken(ctx, hash)
	if db.NotFound(err) {
		return store.User{}, SyncDevice{}, errSyncToken
	}
	if err != nil {
		return store.User{}, SyncDevice{}, err
	}
	switch t.State {
	case tokenOld:
		// Inside the window a request with the replaced token is one the
		// client sent before it switched (another connection, a stream
		// handled late): answered as any other. After it, two holders.
		if t.RetiredAt == nil || s.clock().Sub(*t.RetiredAt) > rotationWindow {
			s.tokenReused(ctx, t.DeviceID, t.UserID, t.Name)
			return store.User{}, SyncDevice{}, ErrDeviceRevoked
		}
	case tokenNext:
		if err := s.inTx(ctx, func(q *store.Queries) error {
			if err := q.RetireCurrentSyncToken(ctx, store.RetireCurrentSyncTokenParams{DeviceID: t.DeviceID, At: s.clock()}); err != nil {
				return err
			}
			n, err := q.PromoteNextSyncToken(ctx, store.PromoteNextSyncTokenParams{DeviceID: t.DeviceID, TokenHash: hash})
			if err == nil && n != 1 {
				// Promoted by a request racing this one, with the same
				// token: the same holder, nothing to undo but this.
				return errPromoted
			}
			return err
		}); err != nil && !errors.Is(err, errPromoted) {
			return store.User{}, SyncDevice{}, err
		}
	}
	if s.idle(t.LastSeenAt, t.CreatedAt) {
		_, _ = q.DeleteSyncDevice(ctx, store.DeleteSyncDeviceParams{ID: t.DeviceID, UserID: t.UserID})
		return store.User{}, SyncDevice{}, errSyncToken
	}
	return s.deviceUser(ctx, c, t.DeviceID, t.UserID)
}

// deviceUser loads the account and the device for a request that
// authenticated as it, and records the use.
func (s *Service) deviceUser(ctx context.Context, c Client, deviceID, userID int64) (store.User, SyncDevice, error) {
	row, err := s.user(ctx, userID)
	if err != nil {
		return store.User{}, SyncDevice{}, err
	}
	if row.DisabledAt != nil {
		return store.User{}, SyncDevice{}, ErrAccountDisabled
	}
	if row.Kind == users.KindGuest {
		// A guest cannot connect a device (3.2); a device made before
		// the account became a guest's opens nothing either, through the
		// sync API, WebDAV or the event stream alike.
		return store.User{}, SyncDevice{}, ErrGuestSync
	}
	q := store.New(s.pool)
	if err := q.TouchSyncDevice(ctx, store.TouchSyncDeviceParams{ID: deviceID, LastAddress: c.ip()}); err != nil {
		return store.User{}, SyncDevice{}, err
	}
	d, err := s.syncDevice(ctx, deviceID)
	return row, d, err
}

// tokenReused removes a device whose replaced token came back: someone
// else holds a copy. Both tokens end with the row.
func (s *Service) tokenReused(ctx context.Context, deviceID, userID int64, name string) {
	ctx = context.WithoutCancel(ctx)
	_, err := store.New(s.pool).DeleteSyncDevice(ctx, store.DeleteSyncDeviceParams{ID: deviceID, UserID: userID})
	if db.NotFound(err) {
		// Another request with the reused token removed it a moment ago
		// and told the person: one reuse, one notice, one log entry.
		return
	}
	if err != nil {
		s.log.ErrorContext(ctx, "removing a device whose token was reused failed", "err", err)
		return
	}
	if row, err := s.user(ctx, userID); err == nil {
		if err := s.record(ctx, actorOf(row), audit.SyncTokenReused, target(row), map[string]any{"name": name}); err != nil {
			s.log.ErrorContext(ctx, "audit of a reused sync token failed", "err", err)
		}
	}
	s.NotifySecurity(ctx, userID, "A device was disconnected: its sign-in was used from two places ("+name+")")
}

// RotateSyncToken hands a 'token' device a new token (3.4). The old one
// keeps working until the new one is used; rotating again before that
// replaces the unused one.
func (s *Service) RotateSyncToken(ctx context.Context, d SyncDevice) (string, error) {
	if d.Auth != DeviceToken {
		return "", fault.New(403, "forbidden", "This device signs in another way")
	}
	token := newSyncToken()
	err := s.inTx(ctx, func(q *store.Queries) error {
		if err := q.DropNextSyncToken(ctx, d.ID); err != nil {
			return err
		}
		return q.AddSyncToken(ctx, store.AddSyncTokenParams{TokenHash: syncTokenHash(token), DeviceID: d.ID, State: tokenNext})
	})
	return token, err
}

// RegisterSyncDevice adds the device a phone app session or an app
// password speaks for (3.5). It ends with that credential.
func (s *Service) RegisterSyncDevice(ctx context.Context, userID int64, auth string, appPasswordID int64, sessionID, name, platform, client string) (SyncDevice, error) {
	name, err := checkDeviceFacts(name, platform, client)
	if err != nil {
		return SyncDevice{}, err
	}
	p := store.CreateSyncDeviceParams{UserID: userID, Name: name, Platform: platform, Client: client, Auth: auth}
	switch auth {
	case DevicePassword:
		p.AppPasswordID = &appPasswordID
	case DeviceApp:
		p.SessionID = &sessionID
	default:
		return SyncDevice{}, fault.New(403, "forbidden", "A sync token's device is made by the grant")
	}
	return s.createDevice(ctx, p)
}

// SyncDeviceFor is the device a request with a session or an app password
// names (X-Hearth-Device, 1.3): it must be one of the account's, made by
// that same credential; anything else is 401 device_revoked. The use is
// recorded.
func (s *Service) SyncDeviceFor(ctx context.Context, c Client, userID int64, deviceID string, auth string, appPasswordID int64, sessionID string) (SyncDevice, error) {
	id, ok := ParseDeviceID(deviceID)
	if !ok {
		return SyncDevice{}, ErrDeviceRevoked
	}
	d, err := s.syncDevice(ctx, id)
	if err != nil {
		return SyncDevice{}, err
	}
	if d.UserID != userID || d.Auth != auth || (auth == DevicePassword && d.appPasswordID != appPasswordID) ||
		(auth == DeviceApp && d.sessionID != sessionID) {
		return SyncDevice{}, ErrDeviceRevoked
	}
	_, d, err = s.deviceUser(ctx, c, d.ID, userID)
	return d, err
}

// RenameSyncDevice renames a device (PATCH /sync/device).
func (s *Service) RenameSyncDevice(ctx context.Context, d SyncDevice, name string) (SyncDevice, error) {
	name, err := cleanDeviceName(name)
	if err != nil {
		return SyncDevice{}, err
	}
	r, err := store.New(s.pool).RenameSyncDevice(ctx, store.RenameSyncDeviceParams{ID: d.ID, Name: name})
	if db.NotFound(err) {
		return SyncDevice{}, ErrDeviceRevoked
	}
	if err != nil {
		return SyncDevice{}, err
	}
	return deviceOf(r), nil
}

// RemoveSyncDevice removes one of a person's devices (the device list, or
// the device disconnecting itself): its token ends at once.
func (s *Service) RemoveSyncDevice(ctx context.Context, userID, id int64) error {
	row, err := s.user(ctx, userID)
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(q *store.Queries) error {
		name, err := q.DeleteSyncDevice(ctx, store.DeleteSyncDeviceParams{ID: id, UserID: userID})
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, q, actorOf(row), audit.SyncDeviceRemoved, target(row), map[string]any{"name": name})
	})
}

// EndSyncDevices removes every device of a person: "sign out everywhere",
// a disabled account, an administrator's password reset, a deletion. A
// password change alone does not (3.3, as for app passwords). The
// person's mail programs are devices too: they are told to sign in again
// at once (tellMailSigninsEnd), so a disabled or deleted person's app
// password stops opening their mailbox now, not when the mail server's
// memory of Hearth's last yes runs out.
func (s *Service) EndSyncDevices(ctx context.Context, userID int64) error {
	if _, err := store.New(s.pool).DeleteSyncDevicesOfUser(ctx, userID); err != nil {
		return err
	}
	s.tellMailSigninsEnd(ctx, userID)
	return nil
}

// OnMailSigninsEnd adds a listener of people whose mail programs must sign
// in again at once (internal/mailprov tells Hearth Mail, which otherwise
// reuses Hearth's yes for an app password for up to five minutes): one of
// their app passwords revoked, or EndSyncDevices. It runs after the change
// is saved and must not fail. Called at start-up only.
func (s *Service) OnMailSigninsEnd(f func(ctx context.Context, userID int64)) {
	s.mailEnded = append(s.mailEnded, f)
}

// tellMailSigninsEnd calls the listeners for one person.
func (s *Service) tellMailSigninsEnd(ctx context.Context, userID int64) {
	ctx = context.WithoutCancel(ctx)
	for _, f := range s.mailEnded {
		f(ctx, userID)
	}
}

// SyncDeviceInfo is one device as the person's list shows it (3.6).
type SyncDeviceInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Client   string `json:"client"`
	// Created and LastSeen are microseconds since 1970, as everywhere in
	// the sync API; LastSeen null while never used.
	Created     int64  `json:"created"`
	LastSeen    *int64 `json:"lastSeen"`
	LastAddress string `json:"lastAddress"`
	// Auth: token (its own sign-in), app (the phone app's) or password
	// (an app password).
	Auth string `json:"auth"`
}

// Info is the device as the list shows it.
func (d SyncDevice) Info() SyncDeviceInfo {
	out := SyncDeviceInfo{ID: d.APIID(), Name: d.Name, Platform: d.Platform, Client: d.Client, Created: d.Created.UnixMicro(),
		LastAddress: d.LastAddress, Auth: d.Auth}
	if d.LastSeen != nil {
		t := d.LastSeen.UnixMicro()
		out.LastSeen = &t
	}
	return out
}

// ListSyncDevices lists a person's devices, newest first. A phone app's
// device whose session has ended is removed on the way (it ended with
// the session, 3.5).
func (s *Service) ListSyncDevices(ctx context.Context, userID int64) ([]SyncDeviceInfo, error) {
	q := store.New(s.pool)
	rows, err := q.ListSyncDevices(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]SyncDeviceInfo, 0, len(rows))
	for _, r := range rows {
		d := deviceOf(r)
		// (A copy for looking back has none of that night's sessions, and
		// shows the devices there were.)
		if d.Auth == DeviceApp && !s.lookBack {
			alive, err := s.sessions.Alive(ctx, d.sessionID)
			if err != nil {
				return nil, err
			}
			if !alive {
				_, _ = q.DeleteSyncDevice(ctx, store.DeleteSyncDeviceParams{ID: d.ID, UserID: userID})
				continue
			}
		}
		if d.LastSeen == nil && d.Auth == DeviceToken && now().Sub(d.Created) > 24*time.Hour {
			continue // its token was never collected; the daily sweep removes it
		}
		out = append(out, d.Info())
	}
	return out, nil
}

// PruneSyncDevices removes devices unused past the idle limit and devices
// whose token was never collected a day after they were made (daily).
func (s *Service) PruneSyncDevices(ctx context.Context) (int64, error) {
	return store.New(s.pool).DeleteStaleSyncDevices(ctx, int32(max(s.syncIdleDays, 0)))
}

// InstanceID is the instance's id (docs/sync-api.md section 2): made with
// the database, kept by a restore, new on a rebuilt instance.
func (s *Service) InstanceID(ctx context.Context) (string, error) {
	return store.New(s.pool).InstanceID(ctx)
}

// rotationWindow is how long a replaced sync token keeps working after its
// successor's first use (docs/sync-api.md 3.4, R28).
const rotationWindow = 60 * time.Second

// SyncDeviceLive says whether a request made earlier for device d may
// still be answered: the device exists, the phone app's session it speaks
// for is alive, the account is enabled. An open
// wait and a sync token's event stream ask it every few seconds, so both
// end within 5 seconds of the device's end, by whatever cause (R36):
// unauthorized once the device is gone, as for any later request (R32).
func (s *Service) SyncDeviceLive(ctx context.Context, d SyncDevice) error {
	r, err := store.New(s.pool).GetSyncDevice(ctx, d.ID)
	if db.NotFound(err) || err == nil && r.UserID != d.UserID {
		return errSyncToken
	}
	if err != nil {
		return err
	}
	if d.Auth == DeviceApp {
		// The phone app's device ends with its session (3.5), which no
		// row holds to: a sign-out ends the device here.
		alive, err := s.sessions.Alive(ctx, d.sessionID)
		if err != nil {
			return err
		}
		if !alive {
			return errSyncToken
		}
	}
	row, err := s.user(ctx, d.UserID)
	if err != nil {
		return err
	}
	if row.DisabledAt != nil {
		return ErrAccountDisabled
	}
	return nil
}

// SetClock sets the time the token rotation's window is judged by (tests).
func (s *Service) SetClock(fn func() time.Time) { s.clock = fn }
