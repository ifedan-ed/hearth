package users

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	hmail "hearth/internal/mail"
	"hearth/internal/notifications"
)

// Guests by address (docs/plans/sharing-and-sites.md, section 3): a
// member shares with an address that is no account, and the guest is
// made then, known by that address. A guest has no password anyone knows
// (auth's mailed code is their sign-in), sees only what is shared with
// them by name, and is switched off after GUEST_IDLE_DAYS without a
// sign-in, with the people who shared with them told.

// ErrPlaceholder refuses an address that cannot receive mail (mail.Placeholder):
// a guest there could never sign in, and Hearth never mails one.
var ErrPlaceholder = fault.Invalid("email_placeholder", "That address cannot receive mail")

// Invited is who an address turned out to be.
type Invited struct {
	User User
	// Made: the guest was made now (or switched back on), so the mail is
	// their first word of Hearth.
	Made bool
}

// InviteGuest finds the account with this address or makes a guest for
// it. A member with the address is that member (shared with as anyone
// else); a guest switched off for idling is switched back on, since
// someone shared with them again. One an admin disabled or deleted stays
// so: refused as a disabled member is. actor is the member sharing.
func (s *Service) InviteGuest(ctx context.Context, actor audit.Actor, address string) (Invited, error) {
	email, err := cleanEmail(strings.ToLower(address))
	if err != nil || email == nil {
		return Invited{}, fault.Invalid("email_invalid", "Not an email address")
	}
	if hmail.Placeholder(*email) {
		return Invited{}, ErrPlaceholder
	}
	q := store.New(s.pool)
	row, err := q.FindUserByLogin(ctx, *email)
	switch {
	case err == nil && row.Email != nil && strings.EqualFold(*row.Email, *email):
		idle := false
		if row.Kind == KindGuest && row.DisabledAt != nil && row.DeletedAt == nil {
			if idle, err = q.SwitchedOffIdle(ctx, row.ID); err != nil {
				return Invited{}, err
			}
		}
		if idle {
			if err := s.SetDisabled(ctx, actor, row.ID, false); err != nil {
				return Invited{}, err
			}
			u, err := s.Get(ctx, row.ID)
			return Invited{User: u, Made: true}, err
		}
		if row.DisabledAt != nil {
			return Invited{}, fault.Invalid("recipient_unknown", "Unknown recipient")
		}
		u, err := s.Get(ctx, row.ID)
		return Invited{User: u}, err
	case err != nil && !db.NotFound(err):
		return Invited{}, err
	}
	// No such address: a guest, named by it. Their password is random and
	// thrown away; the mailed code signs them in.
	secret := make([]byte, 24)
	if _, err := rand.Read(secret); err != nil {
		return Invited{}, err
	}
	for i := 0; ; i++ {
		u, err := s.Create(ctx, actor, NewUser{Username: guestUsername(*email, i), Email: *email,
			Password: base64.RawURLEncoding.EncodeToString(secret), Kind: KindGuest})
		if err == nil {
			return Invited{User: u, Made: true}, nil
		}
		if f, ok := err.(*fault.Error); !ok || f.Code != "username_taken" || i > 20 {
			return Invited{}, err
		}
	}
}

// guestUsername makes a username from an address: the address itself
// where it fits the username rule (^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$),
// other characters as '-', with a number after a taken one.
func guestUsername(email string, n int) string {
	b := []byte(email)
	for i, c := range b {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '@' || c == '-'
		if !ok || i == 0 && !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			b[i] = 'g'
			if i > 0 {
				b[i] = '-'
			}
		}
	}
	name := string(b)
	suffix := ""
	if n > 0 {
		suffix = "-" + strconv.Itoa(n+1)
	}
	if len(name)+len(suffix) > 64 {
		name = name[:64-len(suffix)]
	}
	return name + suffix
}

// SwitchOffIdleGuests switches off the guests with no sign-in for idle
// (since they were made, when they never signed in), and tells under the
// bell whoever shares with them. It answers how many; run daily by the
// scheduled jobs. idle 0 never switches anyone off.
func (s *Service) SwitchOffIdleGuests(ctx context.Context, idle time.Duration) (int, error) {
	if idle <= 0 {
		return 0, nil
	}
	q := store.New(s.pool)
	rows, err := q.IdleGuests(ctx, time.Now().Add(-idle))
	if err != nil {
		return 0, err
	}
	for _, g := range rows {
		// Under no name: how InviteGuest tells it from an admin's word
		// (SwitchedOffIdle).
		if err := s.SetDisabled(ctx, audit.Actor{}, g.ID, true); err != nil {
			return 0, err
		}
		sharers, err := q.SharersWithUser(ctx, &g.ID)
		if err != nil {
			return 0, err
		}
		name := g.Username
		if g.Email != nil {
			name = *g.Email
		}
		for _, uid := range sharers {
			if s.notes == nil {
				break
			}
			announce, err := s.notes.Notify(ctx, nil, uid, notifications.KindShare,
				"Guest "+name+" was switched off after "+strconv.Itoa(int(idle.Hours()/24))+" days unused", "/files/shared/by-you")
			if err == nil {
				announce()
			}
		}
	}
	return len(rows), nil
}
