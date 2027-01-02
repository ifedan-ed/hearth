package mailapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/mail"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/jmap"
	"hearth/internal/users"
)

// Rules that save a sender's attachments into a folder of Files as their
// mail arrives ("save attachments from this sender to Documents/Invoices";
// docs/mail-integration.md, section 5). Made from the reader's "Save all"
// and listed in Mail settings.
//
// How they run: the watcher (watch.go check) sees each new message as it
// arrives; for one with attachments from a sender that has a rule on that
// mailbox, it queues a job (mail.saverule) on Hearth's scheduler, keyed by
// the message, so a message is saved once however often it is seen. The
// job copies the attachments with saveParts. Nothing is written to the
// message or the mail server: phones and other mail programs keep plain
// attachments. Mail that arrived while no Hearth instance was watching the
// mailbox (Hearth stopped) is saved when one does again (watchmark.go).

const jobSaveRule = "mail.saverule"

// SaveRule is one rule as Mail settings shows it.
type SaveRule struct {
	ID      int64  `json:"id"`
	Account int64  `json:"account"`
	Sender  string `json:"sender"`
	// Folder is the folder's path now; empty when the person can no
	// longer reach it (the rule then saves nothing).
	Folder string `json:"folder"`
}

// SaveRules lists the person's rules.
func (s *Service) SaveRules(ctx context.Context, u User) ([]SaveRule, error) {
	rows, err := store.New(s.pool).MailSaveRules(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	out := make([]SaveRule, 0, len(rows))
	for _, r := range rows {
		folder, _, err := s.files.PathOfID(ctx, u.files(), r.FolderID)
		if err != nil && !errors.Is(err, files.ErrNotFound) {
			return nil, err
		}
		out = append(out, SaveRule{ID: r.ID, Account: r.AccountID, Sender: r.Sender, Folder: folder})
	}
	return out, nil
}

// PutSaveRule saves attachments from sender, arriving in account, into
// folder from now on; a rule for the same mailbox and sender moves to
// the new folder.
func (s *Service) PutSaveRule(ctx context.Context, u User, account int64, sender, folder string) (SaveRule, error) {
	if _, err := s.Account(ctx, u, account); err != nil {
		return SaveRule{}, err
	}
	addr, err := mail.ParseAddress(strings.TrimSpace(sender))
	if err != nil || len(addr.Address) > 254 {
		return SaveRule{}, fault.Invalid("email_invalid", "Not an email address")
	}
	dir, err := s.files.Stat(ctx, u.files(), folder)
	if err != nil {
		return SaveRule{}, err
	}
	if !dir.IsDir {
		return SaveRule{}, fault.New(400, "not_folder", "Choose a folder")
	}
	r, err := store.New(s.pool).PutMailSaveRule(ctx, store.PutMailSaveRuleParams{UserID: u.ID, AccountID: account,
		Sender: strings.ToLower(addr.Address), FolderID: dir.ID})
	if err != nil {
		return SaveRule{}, err
	}
	return SaveRule{ID: r.ID, Account: r.AccountID, Sender: r.Sender, Folder: dir.Path}, nil
}

// DeleteSaveRule removes one of the person's rules.
func (s *Service) DeleteSaveRule(ctx context.Context, u User, id int64) error {
	n, err := store.New(s.pool).DeleteMailSaveRule(ctx, store.DeleteMailSaveRuleParams{ID: id, UserID: u.ID})
	if err != nil {
		return err
	}
	if n == 0 {
		return fault.NotFound
	}
	return nil
}

// queueSaves is the watcher's part: new messages with attachments from a
// sender with a rule on this mailbox get a job each. Read or not, any
// folder but Junk, Trash, Sent and Drafts; never one's own mail. One
// indexed query per batch of new mail with attachments, none otherwise.
func (s *Service) queueSaves(ctx context.Context, a MailAccount, created []jmap.Email, roles map[string]string, own map[string]bool) {
	skip := map[string]bool{"junk": true, "trash": true, "sent": true, "drafts": true}
	bySender := map[string][]string{}
	for _, e := range created {
		if !e.HasAttachment || len(e.From) == 0 || e.Keywords["$draft"] {
			continue
		}
		from := strings.ToLower(e.From[0].Email)
		if own[from] {
			continue
		}
		quiet := false
		for id, in := range e.MailboxIDs {
			if in && skip[roles[id]] {
				quiet = true
			}
		}
		if !quiet {
			bySender[from] = append(bySender[from], e.ID)
		}
	}
	if len(bySender) == 0 {
		return
	}
	senders := make([]string, 0, len(bySender))
	for k := range bySender {
		senders = append(senders, k)
	}
	rules, err := store.New(s.pool).MailSaveRulesFor(ctx, store.MailSaveRulesForParams{AccountID: a.ID, Senders: senders})
	if err != nil {
		s.log.WarnContext(ctx, "mail: save rules not read", "account", a.ID, "err", err)
		return
	}
	for _, r := range rules {
		for _, id := range bySender[r.Sender] {
			if _, err := s.jobs.Enqueue(ctx, jobSaveRule, jobKey(a.ID, jobSaveRule, id), jobPayload{Account: a.ID, EmailID: id, Rule: r.ID}, time.Now()); err != nil {
				s.log.WarnContext(ctx, "mail: save rule job not queued", "account", a.ID, "err", err)
			}
		}
	}
}

// saveDue is a rule's job for one message: the rule as it is now (gone:
// nothing to do), its folder as the person reaches it now, the message's
// sender checked again, then the copies.
func (s *Service) saveDue(ctx context.Context, a MailAccount, p jobPayload) error {
	q := store.New(s.pool)
	r, err := q.MailSaveRule(ctx, p.Rule)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if r.AccountID != a.ID || r.UserID != a.userID {
		return nil
	}
	owner, err := q.GetUser(ctx, r.UserID)
	if err != nil {
		return err
	}
	fu := files.User{ID: owner.ID, Username: owner.Username, Guest: owner.Kind == users.KindGuest}
	folder, _, err := s.files.PathOfID(ctx, fu, r.FolderID)
	if errors.Is(err, files.ErrNotFound) {
		s.notify(ctx, a, "Attachments from "+r.Sender+" not saved: their folder is gone", p.EmailID)
		return nil
	}
	if err != nil {
		return err
	}
	e, err := s.attachmentsOf(ctx, a, "", p.EmailID)
	if errors.Is(err, fault.NotFound) {
		return nil // deleted before the job ran
	}
	if err != nil {
		return err
	}
	if len(e.From) == 0 || !strings.EqualFold(e.From[0].Email, r.Sender) {
		return nil
	}
	parts := savable(e)
	if len(parts) == 0 {
		return nil
	}
	_, err = s.saveParts(ctx, a, "", fu, folder, parts)
	return err
}

// saveFailed tells the person that a rule's job failed for good: the
// attachments they count on are in the mail only.
func (s *Service) saveFailed(ctx context.Context, raw json.RawMessage, err error) {
	var p jobPayload
	_ = json.Unmarshal(raw, &p)
	a, aerr := s.accountByID(ctx, p.Account)
	if aerr != nil {
		return
	}
	if r, rerr := store.New(s.pool).MailSaveRule(ctx, p.Rule); rerr == nil {
		s.notify(ctx, a, "Attachments from "+r.Sender+" not saved ("+err.Error()+")", p.EmailID)
	}
}
