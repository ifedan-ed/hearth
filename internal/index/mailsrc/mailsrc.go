// Package mailsrc is the content index's source for mail (internal/index,
// Source; docs/plans/one-index.md, step a): every message in the
// mailboxes of people who have not switched mail search off, as one
// document each, found by its words and its meaning beside files, notes
// and everything else, and opened in Mail.
//
// It replaced internal/mailindex, a separate index of mail by meaning
// only, with its own collection, its own embedding setting and its own
// indexing loop on a held database connection. Here mail uses what the
// index already has: its text store and word search, its one collection
// (a mailbox is the scope "mail:<account id>", a tenant of its own), the
// admin's one embedding model, and the "index" job lane.
//
// Mail lives on a mail server (Hearth Mail, or any JMAP or IMAP server),
// reached through the jmap.Conn that internal/mailapp opens. So:
//
//   - Changes: a job per mailbox ("index.mail") lists it newest first on
//     the first pass and reads Email/changes afterwards, all in one run, from the cursor
//     in mail_index_accounts. It only queues messages for the index and
//     forgets destroyed ones. mailapp's push watcher asks for it
//     (Changed); a sweep every ten minutes asks for every mailbox, which
//     bounds how stale a lost nudge can leave one.
//   - Reading: Load fetches one message's subject, correspondents and
//     text body and writes the text the index keeps (text.go), with the
//     names of its files. Each file worth reading is a document beside it
//     (files.go): the same mailbox, people and date, its link the message.
//   - Answering for a person: their areas are their own mailboxes that
//     are indexed, one statement on mail_accounts, and the same statement
//     is the check of every hit. A hit's title and date are shown from
//     the index's row, not fetched again: asking a mail server for thirty
//     messages on every search would break the search budget, and whose
//     the mailbox is, the thing the check decides, is Hearth's own to
//     know. A message deleted on the server leaves the index with the
//     next change read (seconds, by push).
//
// The Mail screen's own "by meaning" and "similar messages" are answered
// from the same index (Search, Similar below: index.Meaning and
// index.Similar narrowed to the chosen mailboxes).
package mailsrc

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/index"
	"hearth/internal/jmap"
	"hearth/internal/jobs"
)

// Kind is the kind of document this source has.
const Kind = "mail"

// Job kinds: kindFeed follows one mailbox; kindSweep asks for every
// indexed mailbox and clears away those no longer indexed.
const (
	kindFeed  = "index.mail"
	kindSweep = "index.mail-sweep"
)

// sweepEvery bounds how stale a mailbox can get when a nudge is lost
// (push down, a server restarted), and is how soon a new mailbox or a
// switch turned on is noticed without one.
const sweepEvery = 10 * time.Minute

// Account is one mail account to index and the Hearth user it belongs to.
type Account struct {
	UserID    int64
	AccountID int64
}

// Accounts is what the source needs from internal/mailapp.
type Accounts interface {
	// Indexed lists the accounts whose mail is indexed. An error changes
	// nothing: an outage must never look like "everybody switched off".
	Indexed(ctx context.Context) ([]Account, error)
	// Open is the account's Conn. The provider owns it (keeps, reuses and
	// closes it); the source never closes it.
	Open(ctx context.Context, accountID int64) (jmap.Conn, error)
}

// Source is the mail source.
type Source struct {
	pool     *pgxpool.Pool
	q        *store.Queries
	jobs     *jobs.Runner
	log      *slog.Logger
	accounts Accounts
	x        *index.Service
	// sent, when set, hears of each message the owner sent (OnSent).
	sent func(userID int64, to []string, at time.Time)
	// batches reads queued messages many to a request (batch.go).
	batches *batches
}

// New is the mail source. Call SetAccounts before the runner runs.
func New(pool *pgxpool.Pool, runner *jobs.Runner, log *slog.Logger) *Source {
	return &Source{pool: pool, q: store.New(pool), jobs: runner, log: log, batches: newBatches()}
}

// OnSent sets a function told, once a message, whom the mailbox's owner
// wrote to and when (the personal ranking counts whom a person mails:
// internal/signals). Mail is sent from the browser straight to the mail
// server, so the index reading the sent message is where Hearth sees it.
func (s *Source) OnSent(f func(userID int64, to []string, at time.Time)) { s.sent = f }

// SetAccounts gives the source its way to the mailboxes (internal/mailapp,
// which is built with the source, so it cannot be given at New).
func (s *Source) SetAccounts(a Accounts) { s.accounts = a }

// Kinds implements index.Source.
func (s *Source) Kinds() []string { return []string{Kind} }

// Scope is a mailbox's scope in the index.
func Scope(accountID int64) string { return "mail:" + strconv.FormatInt(accountID, 10) }

// Ref is a message's ref in the index, the form the Copilot's mail tools
// cite a message by: "<account id>:<email id>".
func Ref(accountID int64, emailID string) string {
	return strconv.FormatInt(accountID, 10) + ":" + emailID
}

// parseRef splits a ref into its account, its email id and, for a
// message's file, the part it is (files.go; "" for the message itself).
func parseRef(ref string) (acct int64, emailID, part string, ok bool) {
	a, rest, ok := strings.Cut(ref, ":")
	acct, err := strconv.ParseInt(a, 10, 64)
	emailID, part, _ = strings.Cut(rest, ":")
	return acct, emailID, part, ok && err == nil && emailID != ""
}

// Link is where a message opens in the web app (Mail reads ?open=).
func Link(accountID int64, emailID string) string {
	return "/mail?open=" + strconv.FormatInt(accountID, 10) + ":" + url.QueryEscape(emailID)
}

// feedJob is an index.mail job's payload.
type feedJob struct {
	Account int64 `json:"account"`
}

// Register implements index.Source: the mailbox job and the sweep.
func (s *Source) Register(x *index.Service) {
	s.x = x
	s.jobs.Register(jobs.Kind{Name: kindFeed, Lane: index.Lane, Forget: true, MaxAttempts: 3, Timeout: 30 * time.Minute, Handler: s.runFeed})
	s.jobs.Register(jobs.Kind{Name: kindSweep, Every: sweepEvery, Handler: s.sweep})
}

// Changed asks for a mailbox's changes to be read now: mailapp's push
// watcher heard that its mail changed. One statement; repeats while the
// job waits or runs are one job.
func (s *Source) Changed(ctx context.Context, accountID int64) error {
	return s.queueFeed(ctx, accountID, index.Now)
}

// Reload reads the list of indexed mailboxes now (a person switched mail
// search on or off, or added a mailbox), instead of at the next sweep.
func (s *Source) Reload(ctx context.Context) error {
	_, err := s.jobs.Enqueue(ctx, kindSweep, kindSweep+":now", nil, time.Now())
	return err
}

// queueFeed asks for a mailbox's job. Always as a person's own change:
// the job only lists and queues (cheap), and held back with the backlog
// under load it would hold back new mail too. What it queues of a first
// pass is the backlog's.
func (s *Source) queueFeed(ctx context.Context, accountID int64, prio int) error {
	_, err := s.jobs.EnqueueAt(ctx, kindFeed, strconv.FormatInt(accountID, 10), feedJob{Account: accountID}, time.Now(), prio)
	return err
}

// sweep queues every indexed mailbox's job and removes what the index
// holds of mailboxes that are no longer indexed (the account removed, or
// its owner switched mail search off, on another instance or while this
// one was down).
func (s *Source) sweep(ctx context.Context, _ json.RawMessage) error {
	if s.accounts == nil || !s.x.Enabled(ctx) {
		return nil
	}
	accts, err := s.accounts.Indexed(ctx)
	if err != nil {
		return err
	}
	want := map[int64]bool{}
	for _, a := range accts {
		want[a.AccountID] = true
		if err := s.queueFeed(ctx, a.AccountID, index.Now); err != nil {
			return err
		}
	}
	have, err := s.q.MailIndexAccountIDs(ctx)
	if err != nil {
		return err
	}
	for _, id := range have {
		if !want[id] {
			// Needing to sign in again is not "no longer indexed": the
			// account is left out of Indexed then, and its messages stay
			// until it is removed or switched off.
			if _, err := s.q.MailIndexable(ctx, id); err == nil {
				continue
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if err := s.ForgetAccount(ctx, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// runFeed follows one mailbox: the first pass, then its changes.
func (s *Source) runFeed(ctx context.Context, raw json.RawMessage) error {
	var j feedJob
	if err := json.Unmarshal(raw, &j); err != nil {
		return jobs.Permanent(err)
	}
	if s.accounts == nil || !s.x.Enabled(ctx) {
		return nil
	}
	owner, err := s.q.MailIndexable(ctx, j.Account)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.ForgetAccount(ctx, j.Account)
	}
	if err != nil {
		return err
	}
	if err := s.follow(ctx, Account{UserID: owner.UserID, AccountID: j.Account}, false); err != nil {
		if ctx.Err() == nil {
			msg := shortError(err)
			if errors.Is(err, jmap.ErrUnauthorized) {
				msg = "The mailbox needs signing in again."
			}
			if e := s.q.MailIndexSetError(ctx, store.MailIndexSetErrorParams{AccountID: j.Account, LastError: msg}); e != nil {
				s.log.WarnContext(ctx, "mail index: failure not recorded", "account", j.Account, "err", e)
			}
		}
		return err
	}
	return nil
}

// errRestart: the mailbox must be read from the start (the server no
// longer knows the state its changes were read from).
var errRestart = errors.New("mail index: read the mailbox again")

// follow brings the index's view of one mailbox up to date, in one run
// (a job cannot queue itself again while it runs: the job queue merges
// a job with its own key into the running one, and the request would go
// with it). again: this is the second try after the server forgot the
// state.
func (s *Source) follow(ctx context.Context, a Account, again bool) error {
	conn, err := s.accounts.Open(ctx, a.AccountID)
	if err != nil {
		return err
	}
	sess, err := conn.Session(ctx)
	if err != nil {
		return err
	}
	acct := sess.MailAccount()
	row, err := s.q.MailIndexAccount(ctx, a.AccountID)
	known := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if known && row.EmailState != "" && (row.JmapAccount != acct || row.Username != sess.Username) {
		// The account now names another mailbox: messages of the old one
		// must not answer searches any more.
		s.log.InfoContext(ctx, "mail index: the account names another mailbox; starting over", "account", a.AccountID)
		if err := s.ForgetAccount(ctx, a.AccountID); err != nil {
			return err
		}
		known = false
	}
	if !known || row.EmailState == "" {
		// The state before the first listing, so mail arriving during the
		// first pass shows up in Email/changes after it.
		state, err := emailState(ctx, conn, acct)
		if err != nil {
			return err
		}
		if err := s.q.MailIndexStart(ctx, store.MailIndexStartParams{AccountID: a.AccountID, UserID: a.UserID,
			JmapAccount: acct, Username: sess.Username, EmailState: state}); err != nil {
			return err
		}
		row = store.MailIndexAccount{EmailState: state}
	}
	if !row.BackfillDone {
		if err := s.firstPass(ctx, conn, acct, a.AccountID, row.Anchor); err != nil {
			return err
		}
	}
	err = s.changes(ctx, conn, acct, a.AccountID)
	if errors.Is(err, errRestart) && !again {
		// Only a full pass is right now: what was destroyed meanwhile is
		// unknown, so the mailbox is forgotten and read again from the
		// top.
		if err := s.ForgetAccount(ctx, a.AccountID); err != nil {
			return err
		}
		return s.follow(ctx, a, true)
	}
	return err
}

// firstPass lists the mailbox newest first, a page of ids at a time, and
// queues each page for the index (the newest hundred at once, the rest
// at the backlog's priority), resuming after anchor (a run stopped by a deploy carries on from its last page).
func (s *Source) firstPass(ctx context.Context, conn jmap.Conn, acct string, id int64, anchor string) error {
	if err := s.q.MailIndexSetState(ctx, store.MailIndexSetStateParams{AccountID: id, State: "backfilling"}); err != nil {
		return err
	}
	for {
		// The newest page of a mailbox just connected is found at once;
		// the rest comes at the backlog's pace.
		prio := index.Later
		if anchor == "" {
			prio = index.Now
		}
		ids, total, err := queryPage(ctx, conn, acct, anchor)
		if errors.Is(err, errAnchorGone) {
			// List again from the top: a message already indexed costs a
			// job that finds it unchanged, not a reading.
			anchor = ""
			continue
		}
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			break
		}
		s.batches.queued(id, ids)
		if err := s.x.Queue(ctx, refs(id, ids), prio); err != nil {
			return err
		}
		anchor = ids[len(ids)-1]
		if err := s.q.MailIndexBackfillPage(ctx, store.MailIndexBackfillPageParams{AccountID: id, Anchor: anchor, Total: int32(total)}); err != nil {
			return err
		}
		if len(ids) < pageSize {
			break
		}
	}
	return s.q.MailIndexBackfillDone(ctx, id)
}

// changes applies Email/changes since the stored state until up to date:
// new messages are queued as a person's own change (found within
// seconds), destroyed ones forgotten. An updated message changed its
// keywords or mailboxes only; a message's text never changes in JMAP.
func (s *Source) changes(ctx context.Context, conn jmap.Conn, acct string, id int64) error {
	if err := s.q.MailIndexSetState(ctx, store.MailIndexSetStateParams{AccountID: id, State: "syncing"}); err != nil {
		return err
	}
	for {
		row, err := s.q.MailIndexAccount(ctx, id)
		if err != nil {
			return err
		}
		ch, err := emailChanges(ctx, conn, acct, row.EmailState)
		if jmap.IsCannotCalculate(err) {
			s.log.InfoContext(ctx, "mail index: state too old; reading the mailbox again", "account", id)
			return errRestart
		}
		if err != nil {
			return err
		}
		if len(ch.Destroyed) > 0 {
			s.batches.drop(id, ch.Destroyed)
			gone := make([]string, len(ch.Destroyed))
			for i, e := range ch.Destroyed {
				gone[i] = Ref(id, e)
			}
			files, err := s.q.IndexMailAttachments(ctx, store.IndexMailAttachmentsParams{Scope: Scope(id), Emails: ch.Destroyed})
			if err != nil {
				return err
			}
			for _, f := range files {
				gone = append(gone, f.Ref)
			}
			if err := s.x.Forget(ctx, s.Kinds(), gone); err != nil {
				return err
			}
		}
		s.batches.queued(id, ch.Created)
		if err := s.x.Queue(ctx, refs(id, ch.Created), index.Now); err != nil {
			return err
		}
		if err := s.q.MailIndexSynced(ctx, store.MailIndexSyncedParams{AccountID: id, EmailState: ch.NewState,
			Delta: int32(len(ch.Created) - len(ch.Destroyed))}); err != nil {
			return err
		}
		if !ch.HasMoreChanges {
			return s.q.MailIndexSetState(ctx, store.MailIndexSetStateParams{AccountID: id, State: "idle"})
		}
	}
}

// refs are a mailbox's messages as the index names them.
func refs(accountID int64, emailIDs []string) []index.Ref {
	out := make([]index.Ref, len(emailIDs))
	for i, e := range emailIDs {
		out[i] = index.Ref{Kind: Kind, Ref: Ref(accountID, e)}
	}
	return out
}

// Load implements index.Source: one message, fetched from its server and
// written as the text the index keeps, or one of its files (files.go).
func (s *Source) Load(ctx context.Context, _, ref string) (index.Loaded, error) {
	id, emailID, part, ok := parseRef(ref)
	if !ok || s.accounts == nil {
		return index.Loaded{}, index.ErrGone
	}
	owner, err := s.q.MailIndexable(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		// The mailbox was removed or switched off since the job was
		// queued: never a row for what the index must not hold.
		return index.Loaded{}, index.ErrGone
	}
	if err != nil {
		return index.Loaded{}, err
	}
	e, ok := s.batches.read(id, emailID)
	if !ok {
		if e, err = s.fetch(ctx, id, emailID); err != nil {
			return index.Loaded{}, err
		}
	}
	files := filesOf(e)
	body, isHTML := e.Text()
	txt := text(mailText{Subject: e.Subject, From: addrs(e.From), To: addrs(e.To), Cc: addrs(e.Cc), Body: body, BodyIsHTML: isHTML, Files: names(files)})
	at, err := time.Parse(time.RFC3339, e.ReceivedAt)
	if err != nil {
		at = time.Now()
	}
	title := oneLine(e.Subject)
	if title == "" {
		title = "(no subject)"
	}
	if part != "" {
		return s.loadFile(id, ref, owner.Username+"/"+title, e, files, part, at)
	}
	// A message's text never changes, so its id is all that says what was
	// indexed; one with files says so too, as those indexed before files
	// were read must be read again.
	etag, with := emailID, []index.Ref(nil)
	if len(files) > 0 {
		etag += "+files"
		for _, f := range files {
			with = append(with, index.Ref{Kind: Kind, Ref: fileRef(id, emailID, f.PartID)})
		}
	}
	var first func()
	if to := sentTo(e, owner.Username); s.sent != nil && len(to) > 0 {
		first = func() { s.sent(owner.UserID, to, at) }
	}
	return index.Loaded{
		First: first,
		With:  with,
		Doc: index.Doc{Kind: Kind, Ref: ref, Scope: Scope(id), Title: title, Path: owner.Username + "/" + title, Mime: messageMime,
			People: people(e), Date: at, Size: int64(len(txt)),
			Etag: etag},
		Text: &txt,
	}, nil
}

// fetch reads a message from the server together with the other queued
// messages of its mailbox (batch.go), keeping them for their own jobs.
func (s *Source) fetch(ctx context.Context, account int64, emailID string) (jmap.Email, error) {
	conn, err := s.accounts.Open(ctx, account)
	if err != nil {
		return jmap.Email{}, err
	}
	sess, err := conn.Session(ctx)
	if err != nil {
		return jmap.Email{}, err
	}
	batch := s.batches.take(account, emailID)
	emails, err := getEmails(ctx, conn, sess.MailAccount(), batch)
	if err != nil {
		// The others were not read: wanted again, for their own jobs.
		s.batches.queued(account, batch[1:])
		return jmap.Email{}, err
	}
	s.batches.keep(account, emails)
	for _, e := range emails {
		if e.ID == emailID {
			return e, nil
		}
	}
	return jmap.Email{}, index.ErrGone
}

// sentTo are the people a message of the mailbox's own owner went to:
// its To and Cc addresses when its From is the mailbox's address (its
// user name, as mail accounts are named by their address), without that
// address itself; nil for mail received.
func sentTo(e jmap.Email, own string) []string {
	own = strings.ToLower(strings.TrimSpace(own))
	if len(e.From) == 0 || own == "" || strings.ToLower(strings.TrimSpace(e.From[0].Email)) != own {
		return nil
	}
	var out []string
	for _, list := range [][]jmap.Address{e.To, e.Cc} {
		for _, a := range list {
			if m := strings.ToLower(strings.TrimSpace(a.Email)); m != "" && m != own {
				out = append(out, m)
			}
		}
	}
	return out
}

// people are a message's correspondents' addresses, lower case, each
// once: what the search's person filter matches.
func people(e jmap.Email) []string {
	var out []string
	seen := map[string]bool{}
	for _, list := range [][]jmap.Address{e.From, e.To, e.Cc} {
		for _, a := range list {
			if m := strings.ToLower(strings.TrimSpace(a.Email)); m != "" && !seen[m] {
				seen[m] = true
				out = append(out, m)
			}
		}
	}
	return out
}

func addrs(in []jmap.Address) []textAddress {
	out := make([]textAddress, len(in))
	for i, a := range in {
		out[i] = textAddress{Name: a.Name, Email: a.Email}
	}
	return out
}

// Areas implements index.Source: the person's own mailboxes that are
// indexed, each a whole scope.
func (s *Source) Areas(ctx context.Context, v index.Viewer) ([]index.Area, error) {
	rows, err := s.q.MailIndexableOfUser(ctx, v.ID)
	if err != nil {
		return nil, err
	}
	out := make([]index.Area, len(rows))
	for i, r := range rows {
		out[i] = index.Area{Scope: Scope(r.ID)}
	}
	return out, nil
}

// Within implements index.Source: a folder is a place in Files, where no
// mail is; the area it gives matches nothing.
func (s *Source) Within(context.Context, index.Viewer, string) (index.Area, error) {
	return index.Area{Scope: "mail:none"}, nil
}

// Check implements index.Source: the messages in mailboxes that are the
// person's own and indexed now (the package comment says why the title
// and date come from the index's row).
func (s *Source) Check(ctx context.Context, v index.Viewer, docs []index.Candidate) (map[int64]index.Shown, error) {
	rows, err := s.q.MailIndexableOfUser(ctx, v.ID)
	if err != nil {
		return nil, err
	}
	mine := map[int64]bool{}
	for _, r := range rows {
		mine[r.ID] = true
	}
	type place struct {
		acct  int64
		email string
	}
	at := map[int64]place{}
	var ids []int64
	for _, d := range docs {
		if acct, email, _, ok := parseRef(d.Ref); ok {
			if mine[acct] {
				at[d.ID] = place{acct, email}
				ids = append(ids, d.ID)
			}
		}
	}
	out := map[int64]index.Shown{}
	if len(ids) == 0 {
		return out, nil
	}
	facts, err := s.q.IndexDocFacts(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, f := range facts {
		p := at[f.ID]
		out[f.ID] = index.Shown{Title: f.Title, Path: "/" + f.Path, Link: Link(p.acct, p.email),
			Cite: Ref(p.acct, p.email), Date: f.DocDate, Size: f.Size, Mime: f.Mime}
	}
	return out, nil
}

// Backfill implements index.Source: every indexed mailbox's job; with
// fromStart each is listed again from the top (unchanged messages keep
// their text).
func (s *Source) Backfill(ctx context.Context, fromStart bool) error {
	if s.accounts == nil {
		return nil
	}
	accts, err := s.accounts.Indexed(ctx)
	if err != nil {
		return err
	}
	for _, a := range accts {
		if fromStart {
			if err := s.q.MailIndexDeleteAccount(ctx, a.AccountID); err != nil {
				return err
			}
		}
		if err := s.queueFeed(ctx, a.AccountID, index.Now); err != nil {
			return err
		}
	}
	return nil
}

// Reconcile implements index.Source: nothing on a timer. A mailbox no
// longer indexed is cleared by the sweep, a destroyed message by the
// change reading, and a mailbox whose server forgot the state the
// changes were read from is forgotten whole and read again (follow).
func (s *Source) Reconcile(context.Context) error { return nil }

// ForgetAccount removes what the index holds of a mailbox and its cursor
// (the account was removed, or its owner switched mail search off).
func (s *Source) ForgetAccount(ctx context.Context, accountID int64) error {
	s.batches.forget(accountID)
	if err := s.x.ForgetScope(ctx, Scope(accountID)); err != nil {
		return err
	}
	return s.q.MailIndexDeleteAccount(ctx, accountID)
}

// ForgetUser removes what the index holds of all of a person's
// mailboxes (they switched mail search off, or the account was deleted).
func (s *Source) ForgetUser(ctx context.Context, userID int64) error {
	rows, err := s.q.MailIndexAccountsOfUser(ctx, userID)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if err := s.ForgetAccount(ctx, r.AccountID); err != nil {
			return err
		}
	}
	return nil
}

func shortError(err error) string {
	msg := err.Error()
	if len(msg) > 300 {
		msg = strings.ToValidUTF8(msg[:300], "") // the cut may split a letter
	}
	return msg
}
