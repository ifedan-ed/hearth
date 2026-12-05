package mailprov

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/mailapp"
)

// The person's Hearth Mail mailboxes in the phone's configuration
// profile (internal/mobileconfig, internal/httpapi davaccounts.go): with
// mail in profiles switched on, the profile's download offers each
// mailbox the person has in Hearth that lives on Hearth Mail, and each
// chosen one becomes an Exchange ActiveSync account in the phone's own
// Mail app (push). A chosen mailbox gets an app password of its own on
// the mail server, made for that profile by the management key and tied
// to the profile's Hearth app password (mail_device_passwords): when that
// goes, the sweep revokes the mailbox passwords too. Other mailboxes
// (Gmail and the like) are never offered: they stay in Hearth's web Mail.

// ProfileMailbox is a mailbox the profile may carry.
type ProfileMailbox struct {
	// ID is the mail account's id in Hearth.
	ID      int64  `json:"id"`
	Address string `json:"address"`
	// Chosen: ticked at first (the person's own mailbox).
	Chosen bool `json:"chosen"`
}

// DeviceMailbox is a chosen mailbox with the password made for the
// profile, ready for an Exchange payload.
type DeviceMailbox struct {
	Host     string
	Address  string
	Password string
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
// person; none when mail in profiles is off or Hearth Mail is not
// connected. The person's own mailbox (the native one, else the one at
// their account's address) comes chosen.
func (s *Service) ProfileMailboxes(ctx context.Context, u mailapp.User) ([]ProfileMailbox, error) {
	row, ok, err := s.settings(ctx)
	if err != nil || !ok || !row.MailInProfile || s.d.Client == nil {
		return nil, err
	}
	list, err := s.d.Mail.Accounts(ctx, u)
	if err != nil {
		return nil, err
	}
	out := []ProfileMailbox{}
	native := false
	for _, a := range list {
		if s.onMailServer(a) {
			out = append(out, ProfileMailbox{ID: a.ID, Address: strings.ToLower(a.Username), Chosen: a.Native})
			native = native || a.Native
		}
	}
	if !native {
		for i := range out {
			if strings.EqualFold(out[i].Address, u.Email) {
				out[i].Chosen = true
			}
		}
	}
	return out, nil
}

// errNotOffered is a chosen mailbox that may not go into a profile.
var errNotOffered = errors.New("mailprov: that mailbox is not offered for profiles")

// DeviceMailboxes makes, for one profile (its Hearth app password apID
// and the device's name), an app password on each chosen mailbox, and
// records them so they go when the profile's access goes. A mailbox not
// offered (another kind, switched off since) refuses the whole profile.
func (s *Service) DeviceMailboxes(ctx context.Context, u mailapp.User, apID int64, chosen []int64, device string) ([]DeviceMailbox, error) {
	if len(chosen) == 0 {
		return nil, nil
	}
	offered, err := s.ProfileMailboxes(ctx, u)
	if err != nil {
		return nil, err
	}
	byID := map[int64]ProfileMailbox{}
	for _, m := range offered {
		byID[m.ID] = m
	}
	q := store.New(s.d.Pool)
	var out []DeviceMailbox
	for _, id := range chosen {
		m, ok := byID[id]
		if !ok {
			return nil, errNotOffered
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
		if _, err := q.AddMailDevicePassword(ctx, store.AddMailDevicePasswordParams{AppPasswordID: &apID, Address: m.Address,
			RemoteAccount: remote, CredentialID: pw.ID}); err != nil {
			// Not recorded: nothing would ever revoke it, so it goes now.
			_ = s.d.Client.RevokeAppPassword(ctx, remote, pw.ID)
			return nil, err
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
	for _, g := range gone {
		if err := s.d.Client.RevokeAppPassword(ctx, g.RemoteAccount, g.CredentialID); err != nil {
			return err // tried again on the next round
		}
		if err := q.DeleteMailDevicePassword(ctx, g.ID); err != nil {
			return err
		}
	}
	return nil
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
