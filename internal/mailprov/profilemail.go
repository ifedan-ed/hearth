package mailprov

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"hearth/internal/auth"
	"hearth/internal/db/store"
	"hearth/internal/mailapp"
)

// The person's Hearth Mail mailboxes in the phone's configuration
// profile (internal/mobileconfig, internal/httpapi davaccounts.go): with
// mail in profiles switched on, the profile's download offers each
// mailbox the person has in Hearth that lives on Hearth Mail, and each
// chosen one becomes an Exchange ActiveSync account in the phone's own
// Mail app (push). Every mailbox the person owns (their native one and
// the ones an admin assigned to them, assign.go) is among them, up to
// ProfileMailboxMax ticked. Other mailboxes (Gmail and the like) are
// never offered: they stay in Hearth's web Mail.
//
// Which password an Exchange account carries:
//
//   - A mailbox the person owns signs in with the profile's own Hearth
//     app password, made with the Mail scope when such a mailbox is
//     chosen (ProfileScope), when both of these hold:
//     (a) Hearth's mail channel is configured (Deps.Channel), so Hearth
//     Mail can ask Hearth (POST /internal/mail/auth); and
//     (b) Hearth Mail checks the mailbox's domain with Hearth only
//     (x:Domain hearthAuthOnly, "Hearth App Passwords Only"), which it
//     allows only with the channel up and a build that asks Hearth.
//     Hearth accepts the owner's Mail password for every mailbox they
//     own (internal/mailapp owner.go). So the phone has one password for
//     all its mail, its calendars and contacts, shown and revoked in
//     Settings. The first such mailbox, the native one when it is
//     chosen, also carries the calendars and contacts (one account does:
//     mobileconfig.Exchange.Hearth).
//   - Otherwise, and for every other chosen mailbox (one linked with its
//     own password in web Mail: a shared mailbox, one found by the
//     account's address), the mailbox gets an app password of its own on
//     the mail server, made by the management key and tied to the
//     profile's Hearth app password (mail_device_passwords). For an owned
//     mailbox this is the stated rule until both conditions hold, so a
//     Hearth deployed before its mail server checks with Hearth never
//     hands out an account that cannot sign in; for the others Hearth's
//     sign-in check would refuse a Hearth password, by design.
//
// A mailbox the person does not own on a domain Hearth Mail checks with
// Hearth only is not offered at all: there a mailbox is used with its
// owner's Mail app password, and Hearth Mail refuses the management key
// making passwords for accounts on such a domain, by design
// (hearth-auth). An admin who wants it on that person's phone assigns it
// to them.
//
// The decision is made once, when the profile's link is made, and kept
// as the profile password's scope: the download gives an owned mailbox
// the Hearth password exactly when that password is a Mail one and the
// mailbox's domain is Hearth-checked.
//
// Revoking the profile's Hearth app password ends both kinds: Hearth
// refuses the owned mailboxes' next check (Hearth Mail remembers a yes
// for at most five minutes) and the sweep revokes the mailbox passwords
// on the mail server.

// ProfileMailbox is a mailbox the profile may carry.
type ProfileMailbox struct {
	// ID is the mail account's id in Hearth.
	ID      int64  `json:"id"`
	Address string `json:"address"`
	// Chosen: ticked at first (every mailbox offered, up to
	// ProfileMailboxMax).
	Chosen bool `json:"chosen"`
	// own: a mailbox the person owns (native, or assigned to them),
	// which may sign in with the profile's Hearth app password
	// (hearthChecked). Not sent: the app has no use for it, and the rule
	// stays here.
	own bool
}

// ProfileMailboxMax is the most mailboxes one profile carries (the
// profile operations' maxItems). Past it the rest are offered unticked:
// the person may swap them in, never carry more.
const ProfileMailboxMax = 20

// DeviceMailbox is a chosen mailbox with the password made for the
// profile, ready for an Exchange payload.
type DeviceMailbox struct {
	Host     string
	Address  string
	Password string
	// Hearth: this is the one account of the profile that carries the
	// calendars and contacts: the first owned mailbox whose Password is
	// the profile's own Hearth app password of the Mail scope (the rule
	// above). Only such an account can: Hearth Mail's bridge passes the
	// phone's password on to Hearth's CalDAV and CardDAV, which refuse a
	// password the mail server made (mobileconfig.Exchange.Hearth, at
	// most one). The other owned mailboxes carry the same password and
	// mail only.
	Hearth bool
}

// host is Hearth Mail's host name (MAIL_PROVISION_URL's): where the
// phones reach ActiveSync, and how its mailboxes are known.
func (s *Service) host() string { return Host(s.d.URL) }

// Host is the host name in Hearth Mail's address (MAIL_PROVISION_URL),
// lower case, or "" when there is none. It is the one server name a
// phone is given, by the Apple profile here and by Settings' Android
// setup (internal/httpapi settings.go), so both always name the same
// host.
func Host(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// onMailServer says whether a mail account is a mailbox of Hearth Mail's
// that signs in with a password (the only kind it can make app passwords
// for).
func (s *Service) onMailServer(a mailapp.MailAccount) bool {
	u, err := url.Parse(a.Server)
	return err == nil && a.Auth == "password" && strings.Contains(a.Username, "@") &&
		strings.EqualFold(u.Hostname(), s.host()) && s.host() != ""
}

// ProfileMailboxes lists the mailboxes a profile may carry for the
// person: every mailbox connected in their web Mail that lives on Hearth
// Mail (less one they do not own on a Hearth-checked domain, see above, or
// that they do not own and are signed out of: they have no way in left),
// all ticked: the native one first, then the others they own in their
// own order, then the rest. Past ProfileMailboxMax the rest come
// unticked. None when an admin switched mail in profiles off or Hearth
// Mail is not connected; with no settings saved yet it is on (the
// column's default, migration 00198).
func (s *Service) ProfileMailboxes(ctx context.Context, u mailapp.User) ([]ProfileMailbox, error) {
	row, ok, err := s.settings(ctx)
	if err != nil || (ok && !row.MailInProfile) || s.d.Client == nil {
		return nil, err
	}
	list, err := s.d.Mail.Accounts(ctx, u)
	if err != nil {
		return nil, err
	}
	owned, err := s.d.Mail.OwnAddresses(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	isOwn := make(map[string]bool, len(owned))
	for _, a := range owned {
		isOwn[a] = true
	}
	var native, own, rest []ProfileMailbox
	for _, a := range list {
		if !s.onMailServer(a) {
			continue
		}
		address := strings.ToLower(a.Username)
		m := ProfileMailbox{ID: a.ID, Address: address, own: isOwn[address]}
		if !m.own {
			if a.NeedsSignIn {
				continue
			}
			// Left out on a Hearth-checked domain (see above).
			_, domain, _ := strings.Cut(address, "@")
			only, err := s.domainHearthOnly(ctx, domain)
			if err != nil {
				return nil, err
			}
			if only {
				continue
			}
		}
		switch {
		case a.Native:
			native = append(native, m)
		case m.own || strings.EqualFold(address, u.Email):
			own = append(own, m)
		default:
			rest = append(rest, m)
		}
	}
	out := append(append(native, own...), rest...)
	for i := range out {
		out[i].Chosen = i < ProfileMailboxMax
	}
	return out, nil
}

// ErrNotOffered is a chosen mailbox that may not go into a profile.
var ErrNotOffered = errors.New("mailprov: that mailbox is not offered for profiles")

// ProfileScope checks the mailboxes chosen for a new profile and says
// which scope its Hearth app password needs: Mail when a mailbox the
// person owns is among them and signs in with Hearth's password
// (hearthChecked), else Files and DAV, as a profile without mail always
// had. A mailbox not offered is ErrNotOffered.
func (s *Service) ProfileScope(ctx context.Context, u mailapp.User, chosen []int64) (string, error) {
	if len(chosen) == 0 {
		return auth.ScopeDAV, nil
	}
	byID, err := s.offered(ctx, u)
	if err != nil {
		return "", err
	}
	scope := auth.ScopeDAV
	for _, id := range chosen {
		m, ok := byID[id]
		if !ok {
			return "", ErrNotOffered
		}
		if !m.own {
			continue
		}
		hearth, err := s.hearthChecked(ctx, m.Address)
		if err != nil {
			return "", err
		}
		if hearth {
			scope = auth.ScopeMail
		}
	}
	return scope, nil
}

// domainSwitchTTL is how long a domain's hearthAuthOnly answer is kept:
// a profile is made a few times a day per person, and an admin's switch
// is seen within a minute without a call to the mail server per profile.
const domainSwitchTTL = time.Minute

// domainSwitch is one remembered answer.
type domainSwitch struct {
	on bool
	at time.Time
}

// domainSwitches is the remembered answers by domain.
type domainSwitches struct {
	mu sync.Mutex
	m  map[string]domainSwitch
}

// hearthChecked says whether an owned mailbox's sign-in is checked by
// Hearth: the channel is configured here and Hearth Mail has
// hearthAuthOnly on for the address's domain (the rule above).
func (s *Service) hearthChecked(ctx context.Context, address string) (bool, error) {
	if !s.d.Channel {
		return false, nil
	}
	_, domain, _ := strings.Cut(strings.ToLower(address), "@")
	return s.domainHearthOnly(ctx, domain)
}

// domainHearthOnly says whether Hearth Mail has hearthAuthOnly on for a
// domain, remembered domainSwitchTTL; no without a mail server here.
func (s *Service) domainHearthOnly(ctx context.Context, domain string) (bool, error) {
	if s.d.Client == nil {
		return false, nil
	}
	s.checked.mu.Lock()
	d, ok := s.checked.m[domain]
	s.checked.mu.Unlock()
	if ok && time.Since(d.at) < domainSwitchTTL {
		return d.on, nil
	}
	on, err := s.d.Client.HearthAuthOnly(ctx, domain)
	if err != nil {
		return false, err
	}
	s.checked.mu.Lock()
	s.checked.m[domain] = domainSwitch{on: on, at: time.Now()}
	s.checked.mu.Unlock()
	return on, nil
}

// offered is ProfileMailboxes by id.
func (s *Service) offered(ctx context.Context, u mailapp.User) (map[int64]ProfileMailbox, error) {
	list, err := s.ProfileMailboxes(ctx, u)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]ProfileMailbox, len(list))
	for _, m := range list {
		byID[m.ID] = m
	}
	return byID, nil
}

// ProfilePassword is the profile's own Hearth app password, as the
// download has it.
type ProfilePassword struct {
	ID     int64
	Scope  string
	Secret string
}

// DeviceMailboxes gives each chosen mailbox of one profile its password,
// in the order chosen: the profile's Hearth app password for every owned
// mailbox on a Hearth-checked domain when ProfileScope made it a Mail
// one, and for every other mailbox an app password made now on the mail
// server and recorded so it goes when the profile's access goes. A mailbox
// not offered (another kind, switched off since), or not theirs and no
// longer open to the password they connected it with, refuses the whole
// profile.
func (s *Service) DeviceMailboxes(ctx context.Context, u mailapp.User, ap ProfilePassword, chosen []int64, device string) ([]DeviceMailbox, error) {
	if len(chosen) == 0 {
		return nil, nil
	}
	byID, err := s.offered(ctx, u)
	if err != nil {
		return nil, err
	}
	// Every mailbox is checked before any password is made, so a refused
	// profile leaves nothing behind on the mail server.
	for _, id := range chosen {
		m, ok := byID[id]
		if !ok {
			return nil, ErrNotOffered
		}
		if m.own {
			continue
		}
		if err := s.d.Mail.SignedIn(ctx, u, id); errors.Is(err, mailapp.ErrNeedsSignIn) {
			return nil, ErrNotOffered
		} else if err != nil {
			return nil, err
		}
	}
	q := store.New(s.d.Pool)
	var out []DeviceMailbox
	// carried: one account carries the calendars and contacts already.
	carried := false
	for _, id := range chosen {
		m := byID[id]
		if m.own && ap.Scope == auth.ScopeMail {
			hearth, err := s.hearthChecked(ctx, m.Address)
			if err != nil {
				return nil, err
			}
			if hearth {
				out = append(out, DeviceMailbox{Host: s.host(), Address: m.Address, Password: ap.Secret, Hearth: !carried})
				carried = true
				continue
			}
		}
		local, domain, _ := strings.Cut(m.Address, "@")
		remote, err := s.d.Client.AccountByAddress(ctx, local, domain)
		if err != nil {
			return nil, err
		}
		if remote == "" {
			return nil, fmt.Errorf("mailprov: %s is not on Hearth Mail", m.Address)
		}
		name := "Phone profile (" + device + ")"
		if r := []rune(name); len(r) > 64 {
			name = string(r[:64])
		}
		pw, err := s.d.Client.CreateAppPassword(ctx, remote, name)
		if err != nil {
			return nil, err
		}
		record, err := q.AddMailDevicePassword(ctx, store.AddMailDevicePasswordParams{
			AccountID: id, UserID: u.ID, AppPasswordID: ap.ID, Address: m.Address, RemoteAccount: remote, CredentialID: pw.ID,
		})
		if err != nil || record.AppPasswordID == nil {
			// Finish revocation even if the caller left. A stale connection
			// left a detached row for the sweep if the server is away.
			cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer stop()
			if err != nil {
				// Nothing was recorded for the sweep.
				_ = s.d.Client.RevokeAppPassword(cleanup, remote, pw.ID)
				return nil, err
			}
			if err := s.revokeDevicePasswords(cleanup, record); err != nil {
				s.Kick(cleanup)
			}
			return nil, ErrNotOffered
		}
		out = append(out, DeviceMailbox{Host: s.host(), Address: m.Address, Password: pw.Secret})
	}
	return out, nil
}

// SweepDevicePasswords revokes, on the mail server, the mailbox passwords
// of profiles whose Hearth app password is gone, and forgets them. Run
// every five minutes, and at once after a revoke in the app (Kick).
func (s *Service) SweepDevicePasswords(ctx context.Context) error {
	if s.d.Client == nil {
		return nil
	}
	q := store.New(s.d.Pool)
	gone, err := q.GoneMailDevicePasswords(ctx)
	if err != nil {
		return err
	}
	return s.revokeDevicePasswords(ctx, gone...)
}

// revokeDevicePasswords forgets a detached row only after the server
// confirms the credential is gone, or its whole account is. The next sweep
// picks up any left; one the server refuses never holds back the others.
func (s *Service) revokeDevicePasswords(ctx context.Context, gone ...store.MailDevicePassword) error {
	q := store.New(s.d.Pool)
	var firstErr error
	for _, g := range gone {
		err := s.d.Client.RevokeAppPassword(ctx, g.RemoteAccount, g.CredentialID)
		if errors.Is(err, ErrUnavailable) || ctx.Err() != nil {
			return err // tried again on the next round
		}
		if err != nil {
			if _, there, look := s.d.Client.Account(ctx, g.RemoteAccount); look == nil && !there {
				err = nil // the mailbox was deleted, and its passwords with it
			}
		}
		if err == nil {
			err = q.DeleteMailDevicePassword(ctx, g.ID)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Kick runs the sweep now (after an app password was revoked), so the
// mailbox passwords stop at once.
func (s *Service) Kick(ctx context.Context) {
	if s.d.Jobs == nil {
		return
	}
	if _, err := s.d.Jobs.Enqueue(ctx, kindDeviceSweep, "", nil, time.Now()); err != nil {
		s.d.Log.WarnContext(ctx, "mailprov: the sweep was not queued", "err", err)
	}
}
