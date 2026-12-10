// Package mailapp is Hearth's mail, the Outlook of the suite: a person's
// mailboxes on any mail server, each signed in on its own, and everything
// Hearth does with them beyond showing mail: holding their push streams,
// counting unread mail, timed work (snooze, reminders, send later),
// invitations into Hearth Calendar, contacts, attachments from and into
// Files, and search.
//
// The mail stays on the mail servers. Every account is a jmap.Conn
// (internal/jmap): a JMAP server directly, or an IMAP and SMTP server
// through internal/imapjmap, so everything here speaks JMAP. The web app
// speaks JMAP too, through Hearth (proxy.go), which adds the account's
// sign-in: no token or password ever reaches the browser.
//
// Files:
//   - accounts.go: the account list, adding and removing mailboxes
//   - auth.go: an account's secret and its Authorization header
//   - oauth.go: signing in with the mail server's own page
//   - discover.go: finding a server from what someone typed
//   - conns.go: open connections, one per account
//   - proxy.go: the web app's JMAP, uploads and downloads
//   - watch.go: push, unread counts and new-mail events
//   - jobs.go: snooze, remind if no reply, send later
//   - invite.go: meeting invitations into Hearth Calendar
//   - groups.go: group mailboxes, the other accounts of a sign-in
//   - people.go, files.go, unsubscribe.go, search.go, first.go: the rest
package mailapp

import (
	"context"
	"crypto/tls"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/config"
	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/index/mailsrc"
	"hearth/internal/jmap"
	"hearth/internal/jobs"
	"hearth/internal/netguard"
	"hearth/internal/notifications"
	"hearth/internal/pim"
	"hearth/internal/secretbox"
	"hearth/internal/shares"
)

// Errors people see.
var (
	ErrNoAccount = fault.New(404, "no_mail_account", "This mailbox is not connected")
	// ErrNativeMailbox: the person's own Hearth Mail address is removed by
	// an admin only (hearth mail native remove).
	ErrNativeMailbox = fault.New(403, "native_mailbox", "Your own mailbox can only be removed by an admin")
	ErrNeedsSignIn   = fault.New(409, "not_connected", "Sign in to this mailbox again")
	ErrBadAddress    = fault.New(400, "bad_address", "Enter an email address or a server address")
	ErrNoIMAP        = fault.New(501, "imap_unavailable", "IMAP mailboxes are not available on this server")
)

// IMAPOpener opens an IMAP and SMTP account as a jmap.Conn (internal/imapjmap,
// wired in internal/app); nil until it is.
type IMAPOpener func(ctx context.Context, a MailAccount, s IMAPSettings, secret Secret, auth XOAuth2) (jmap.Conn, error)

// XOAuth2 hands out an IMAP account's OAuth access token (nil for
// password accounts); refresh asks for a new one after a refusal.
type XOAuth2 func(ctx context.Context, refresh bool) (string, error)

// Deps is what the mail service is built on.
type Deps struct {
	Pool   *pgxpool.Pool
	KV     valkey.Client
	Box    *secretbox.Box
	Hub    *events.Hub
	Notes  *notifications.Service
	Jobs   *jobs.Runner
	PIM    *pim.Service
	Files  *files.Service
	Shares *shares.Service
	Log    *slog.Logger
	Config config.Mailboxes
	// Origin is Hearth's own address (the OAuth redirect, links in mail).
	Origin string
}

// Service is the mail app's server side.
type Service struct {
	pool   *pgxpool.Pool
	kv     valkey.Client
	box    *secretbox.Box
	hub    *events.Hub
	notes  *notifications.Service
	jobs   *jobs.Runner
	pim    *pim.Service
	files  *files.Service
	shares *shares.Service
	log    *slog.Logger
	cfg    config.Mailboxes
	origin string
	// http reaches mail servers, OAuth endpoints and unsubscribe links,
	// through netguard: never Hearth's own network, but for the mail
	// servers the administrator listed (MAIL_PRIVATE_SERVERS).
	transport *http.Transport
	http      *http.Client

	imap    IMAPOpener
	imapTLS *tls.Config
	// index is mail's place in the content index (internal/index/
	// mailsrc); nil: this server has none (tests without one).
	index *mailsrc.Source
	// arrived is told of new mail worth a notification (OnArrival: the
	// Copilot's drafted replies); nil: nobody is.
	arrived func(ctx context.Context, userID, account int64, mails []NewMail)
	// sched records answers that arrive by mail (UseScheduling); nil:
	// they are applied from the mail's card only.
	sched Scheduling

	mu    sync.Mutex
	conns map[int64]*connEntry
	// watches ends each followed account's open push stream (watch.go
	// restartWatch).
	watches map[int64]context.CancelFunc
	// poke wakes the watcher when an account was added or renewed here,
	// so it is followed at once rather than at the next scan.
	poke chan struct{}
	// self names this instance on the group-change channel (groups.go
	// groupsChannel), so it does not act twice on its own notice.
	self string
	// policyV is the policy version, and policy the mail policy's answers
	// per mailbox at it (policy.go).
	policyV func(ctx context.Context) (int64, error)
	policy  policyCache
}

// New makes the Service.
func New(d Deps) *Service {
	// The open internet, and the mail servers the administrator listed
	// on the organisation's own network (MAIL_PRIVATE_SERVERS).
	dial := netguard.DialerWithHosts(10*time.Second, d.Config.AllowPrivate, d.Config.PrivateServers)
	tr := &http.Transport{DialContext: dial, TLSHandshakeTimeout: 10 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second, MaxIdleConnsPerHost: 8, IdleConnTimeout: 90 * time.Second, ForceAttemptHTTP2: true}
	return &Service{
		pool: d.Pool, kv: d.KV, box: d.Box, hub: d.Hub, notes: d.Notes, jobs: d.Jobs, pim: d.PIM, files: d.Files, shares: d.Shares,
		log: d.Log, cfg: d.Config, origin: d.Origin,
		transport: tr,
		http:      &http.Client{Transport: tr, Timeout: 30 * time.Second},
		conns:     map[int64]*connEntry{},
		watches:   map[int64]context.CancelFunc{},
		poke:      make(chan struct{}, 1),
		self:      randomToken(),
	}
}

// TrustIMAPForTests makes IMAP, SMTP and ManageSieve connections use this
// TLS configuration: tests only, to trust a throwaway server's own
// certificate. Nothing in the settings can reach it.
func (s *Service) TrustIMAPForTests(t *tls.Config) { s.imapTLS = t }

// SetIMAP wires the IMAP connector in.
func (s *Service) SetIMAP(o IMAPOpener) { s.imap = o }

// SetIndex wires the content index's mail source in.
func (s *Service) SetIndex(i *mailsrc.Source) { s.index = i }

// Index is the content index's mail source, nil when there is none.
func (s *Service) Index() *mailsrc.Source { return s.index }

// IMAPAvailable says whether IMAP accounts can be added.
func (s *Service) IMAPAvailable() bool { return s.imap != nil }

// LinkThreshold is the size above which files go out as share links.
func (s *Service) LinkThreshold() int64 { return s.cfg.LinkThreshold }

// User is who a request acts as: the mail app needs the id (accounts are
// per person), the name and addresses (invitations, signatures) and the
// Files user.
type User struct {
	ID       int64
	Username string
	Email    string
	Name     string
	Guest    bool
}

func (u User) files() files.User { return files.User{ID: u.ID, Username: u.Username, Guest: u.Guest} }

func (u User) pim() pim.User {
	return pim.User{ID: u.ID, Username: u.Username, Email: u.Email, DisplayName: u.Name}
}
