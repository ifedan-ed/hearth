package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"strconv"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/kv"
)

// Signing in to a copy made for looking back (docs/look-back.md). The
// copy's database takes only audit entries, so what a sign-in otherwise
// marks there (a used code, a passkey's counter, the last sign-in) is
// kept in the copy's own Valkey or not at all. Administrators only, with
// their second step as always.

// errAdminsOnly refuses everyone else, after the password and the second
// step were right.
var errAdminsOnly = fault.New(403, "look_back_admins", "This is a copy for looking back. Only administrators can sign in.")

// OncePasswordTTL is how long a one-time password for a copy may wait to
// be used.
const OncePasswordTTL = 10 * time.Minute

// SetLookBack makes this service a copy's.
func (s *Service) SetLookBack() { s.lookBack = true }

func oncePasswordKey(uid int64) string {
	return kv.Prefix + "look-back-password:" + strconv.FormatInt(uid, 10)
}

func onceHash(pw string) string {
	h := sha256.Sum256([]byte(pw))
	return hex.EncodeToString(h[:])
}

// OncePassword makes a password that signs an administrator in to a copy
// once: for one whose only way in was the organisation's provider, which a
// copy cannot reach. Only the command line makes them (cmd/hearth
// backup.go). The account's second step is still asked.
func (s *Service) OncePassword(ctx context.Context, username string) (string, error) {
	if !s.lookBack {
		return "", fault.New(409, "not_look_back", "This is not a copy for looking back")
	}
	row, err := store.New(s.pool).FindUserByLogin(ctx, username)
	switch {
	case db.NotFound(err):
		return "", fmt.Errorf("no account %q", username)
	case err != nil:
		return "", err
	case !row.IsAdmin || row.DisabledAt != nil:
		return "", fmt.Errorf("%s was not an active administrator that night", row.Username)
	}
	pw := group(randomCode(10), 4)
	if err := s.kv.Do(ctx, s.kv.B().Set().Key(oncePasswordKey(row.ID)).Value(onceHash(pw)).Ex(OncePasswordTTL).Build()).Error(); err != nil {
		return "", err
	}
	return pw, s.record(ctx, audit.Actor{Name: "command line"}, audit.LookBackPassword, target(row), nil)
}

// takeOncePassword reports whether pw is the account's one-time password,
// and uses it up.
func (s *Service) takeOncePassword(ctx context.Context, uid int64, pw string) bool {
	if !s.lookBack {
		return false
	}
	held, err := s.kv.Do(ctx, s.kv.B().Get().Key(oncePasswordKey(uid)).Build()).ToString()
	if err != nil || subtle.ConstantTimeCompare([]byte(held), []byte(onceHash(pw))) != 1 {
		return false
	}
	n, err := s.kv.Do(ctx, s.kv.B().Del().Key(oncePasswordKey(uid)).Build()).AsInt64()
	return err == nil && n == 1
}

// once marks something used in the copy: true the first time.
func (s *Service) once(ctx context.Context, what string) (bool, error) {
	err := s.kv.Do(ctx, s.kv.B().Set().Key(kv.Prefix+"look-back-used:"+what).Value("1").Nx().Build()).Error()
	if valkey.IsValkeyNil(err) {
		return false, nil
	}
	return err == nil, err
}

// useTOTPStep marks an authenticator code's time step used: false when it
// was already.
func (s *Service) useTOTPStep(ctx context.Context, row store.User, step int64) (bool, error) {
	if s.lookBack {
		if step <= row.TotpLastStep {
			return false, nil
		}
		return s.once(ctx, fmt.Sprintf("totp:%d:%d", row.ID, step))
	}
	n, err := store.New(s.pool).UseTOTPStep(ctx, store.UseTOTPStepParams{ID: row.ID, Step: step})
	return n > 0, err
}

// useBackupCodeInCopy is useBackupCode in a copy: the code must be unused
// both that night and since.
func (s *Service) useBackupCodeInCopy(ctx context.Context, userID int64, code string) (bool, error) {
	unused, err := store.New(s.pool).BackupCodeUnused(ctx, store.BackupCodeUnusedParams{UserID: userID, HashV1: backupHashV1(code), HashV2: s.backupHash(userID, code)})
	if err != nil || !unused {
		return false, err
	}
	return s.once(ctx, "backup-code:"+hex.EncodeToString(s.backupHash(userID, code)))
}
