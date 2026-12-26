// Package mailadmin is an organisation admin's day-to-day administration
// of Hearth Mail from inside Hearth (Administration, Mailboxes): the
// domains the mail server hosts with their DKIM and DNS state and the
// records they need, user mailboxes with quotas, passwords and aliases,
// group mailboxes and their members, and mailing lists.
//
// Everything is read and written live through the mail server's
// management API (mailprov.Client, the JMAP registry objects x:Domain,
// x:Account, x:MailingList, x:DkimSignature, x:Task): nothing of the
// server is copied into Hearth's database. Its sending limits and how
// people's mail goes out, directly or through a relay, are here too
// (limits.go, outgoing.go), and so is how mail flows: what waits to go
// out (waiting.go), what happened to a message (tracking.go), whether
// others accept a domain's mail (check.go), the addresses shut out
// (blocked.go), and the alarm when mail stops (alarm.go), whose switch
// and last sight are the one thing kept in Hearth's database.
//
// Hearth's own use of the server is guarded here, never left to the
// admin's care: a Hearth member's own mailbox (their native mailbox, or
// one Hearth made and keeps for a deleted member) keeps its password and
// is never deleted from this page, the account Hearth's API key belongs
// to is never touched, and a domain those mailboxes are on (or new
// members' domain) is never switched off or removed.
package mailadmin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/mail"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/mailprov"
	"hearth/internal/notifications"
)

// Deps is what the Service is built on.
type Deps struct {
	Pool *pgxpool.Pool
	// Client is Hearth Mail's management API; nil: not connected here
	// (MAIL_PROVISION_URL and its key unset).
	Client *mailprov.Client
	// Console says whether the mail server's own admin console opens
	// through Hearth (MAIL_CONSOLE_*; internal/mailconsole): the page
	// shows its button.
	Console bool
	Log     *slog.Logger
	// MembersChanged is told the addresses of the mailboxes that gained
	// or lost a group mailbox here (mailapp MembersChanged: their open
	// Mail screens follow at once); nil: nobody is.
	MembersChanged func(ctx context.Context, addresses []string)
	// MailboxRemoved is told the address of a mailbox removed here
	// (mailapp MailboxRemoved: the people who had it connected are signed
	// out of it, so Hearth stops signing in to it); nil: nobody is.
	MailboxRemoved func(ctx context.Context, address string)
	// Prov keeps Hearth's own records of members' mailboxes
	// (internal/mailprov): told when a member's mailbox is renamed.
	Prov *mailprov.Service
	// LinkThreshold is Hearth's own size in bytes above which mail sends
	// files as links (MAIL_LINK_THRESHOLD_MB): the mail server's largest
	// attachment may not be set below it (limits.go).
	LinkThreshold int64
	// Notes, Mailer and Origin tell the administrators when mail stops
	// (alarm.go): under the bell, and by Hearth's own outgoing mail (nil:
	// not set up) with a link to Origin.
	Notes  *notifications.Service
	Mailer notifications.Mailer
	Origin string
}

// Service administers the mail server for Administration, Mailboxes.
type Service struct {
	d Deps
	// resolver looks a domain's records up for its check (check.go); nil:
	// the machine's own.
	resolver *net.Resolver
}

// New makes the Service.
func New(d Deps) *Service { return &Service{d: d} }

// SetMailer gives the alarm another way to send mail (the tests').
func (s *Service) SetMailer(m notifications.Mailer) { s.d.Mailer = m }

// SetClient puts another connection to the mail server in place of this
// one, which it returns (the tests': a server that went away).
func (s *Service) SetClient(c *mailprov.Client) *mailprov.Client {
	was := s.d.Client
	s.d.Client = c
	return was
}

// SetResolver gives the domain check another DNS to ask (the tests').
func (s *Service) SetResolver(r *net.Resolver) { s.resolver = r }

var (
	errNotConnected = fault.New(409, "mail_not_connected", "Hearth Mail is not connected to this server")
	errUnavailable  = fault.New(502, "mail_unavailable", "Hearth Mail did not answer")
	errServer       = fault.New(502, "mail_error", "Hearth Mail refused the request")
	errTaken        = fault.Conflict("mail_taken", "Already taken")
	errInUse        = fault.Conflict("mail_in_use", "Still in use on the mail server")
	errLocal        = fault.Invalid("name", "Use lower-case letters, digits, dots, hyphens and underscores")
	errNotFound     = fault.New(404, "not_found", "Not on the mail server")
)

// client is the connected management API, or the refusal to use when
// there is none.
func (s *Service) client() (*mailprov.Client, error) {
	if s.d.Client == nil {
		return nil, errNotConnected
	}
	return s.d.Client, nil
}

// refusal turns the mail server's answer into what the admin sees: a
// taken name, the server's own sentence for a value it refused ("Password
// must be at least 8 characters long."), an object still linked, or the
// server being away. Anything else is logged and named as a refusal.
func (s *Service) refusal(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if _, ok := fault.As(err); ok {
		return err
	}
	if errors.Is(err, mailprov.ErrUnavailable) {
		s.d.Log.WarnContext(ctx, "mailadmin: the mail server did not answer", "err", err)
		return errUnavailable
	}
	var se *mailprov.SetError
	if errors.As(err, &se) {
		switch se.Type {
		case "primaryKeyViolation":
			return errTaken
		case "objectIsLinked":
			return errInUse
		case "notFound":
			return errNotFound
		case "invalidProperties", "invalidPatch":
			if se.Description != "" {
				return fault.Invalid("mail_refused", se.Description)
			}
		}
	}
	s.d.Log.WarnContext(ctx, "mailadmin: the mail server refused", "err", err)
	return errServer
}

// record writes one change to the audit log: the operation and what it
// was done to (a domain or an address), with any details.
func (s *Service) record(ctx context.Context, actor audit.Actor, op, name string, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	details["op"] = op
	return db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		return audit.Record(ctx, q, actor, audit.MailAdminChanged, audit.Target{Type: "mail", Name: name}, details)
	})
}

// localRe is the part of an address before the @ that Hearth makes:
// lower-case letters, digits and . _ + -, starting and ending with a
// letter or digit. The server itself takes more than this (spaces, "!"),
// which mail elsewhere would refuse.
var localRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._+-]{0,62}[a-z0-9])?$`)

// localPart checks and lower-cases a local part.
func localPart(name string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !localRe.MatchString(name) || strings.Contains(name, "..") {
		return "", errLocal
	}
	return name, nil
}

// splitAddress is an address's local part and domain, lower case.
func splitAddress(addr string) (string, string, error) {
	addr = strings.ToLower(strings.TrimSpace(addr))
	at := strings.LastIndexByte(addr, '@')
	if at <= 0 || at == len(addr)-1 {
		return "", "", fault.Invalid("address", fmt.Sprintf("Not an address: %s", addr))
	}
	local, err := localPart(addr[:at])
	if err != nil {
		return "", "", fault.Invalid("address", fmt.Sprintf("Not an address: %s", addr))
	}
	return local, addr[at+1:], nil
}

// recipient checks one mailing list recipient: any deliverable address,
// here or elsewhere, kept as the bare address in lower case.
func recipient(addr string) (string, error) {
	a, err := mail.ParseAddress(strings.TrimSpace(addr))
	if err != nil || a.Name != "" || !strings.Contains(a.Address, ".") {
		return "", fault.Invalid("recipients", fmt.Sprintf("Not an address: %s", strings.TrimSpace(addr)))
	}
	return strings.ToLower(a.Address), nil
}

// quotaMap is an account's quotas as the server keeps them: the disk
// quota only, none for 0 (the server's own default).
func quotaMap(mb int64) map[string]any {
	if mb <= 0 {
		return map[string]any{}
	}
	return map[string]any{"maxDiskQuota": mb << 20}
}

// description is a name as the server keeps it: none (null) for an empty
// one, which it refuses as a value.
func description(name string) any {
	if name = strings.TrimSpace(name); name != "" {
		return name
	}
	return nil
}
