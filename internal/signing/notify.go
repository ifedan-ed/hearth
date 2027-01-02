package signing

// Telling people: mail to signers and to the sender (through the
// scheduler, so a failed delivery is retried), Hearth notifications to
// signers with accounts and to the sender, reminders, expiry, archive
// renewal and retention on the scheduler. When a request completes, every
// signer and the sender get the signed document and the signing record by
// mail (attached up to mailAttachLimit, else the link), and each delivery
// is recorded in the trail.

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
	hmail "hearth/internal/mail"
)

// Job kinds.
const (
	jobMail   = "signing.mail"
	jobRemind = "signing.remind"
	jobExpire = "signing.expire"
	jobSweep  = "signing.expiry_sweep"
)

// mailAttachLimit is the most the signed document and record may weigh
// together to travel as attachments; larger ones go as the link only (many
// mail servers refuse messages much over 10 MB once encoded).
const mailAttachLimit = 7 << 20

// mailJob is one mail: to a signer (Signer), or to the request's sender
// (Request, with About naming the signer it is about, if any).
type mailJob struct {
	Signer  int64  `json:"signer,omitempty"`
	Request int64  `json:"request,omitempty"`
	About   int64  `json:"about,omitempty"`
	What    string `json:"what"`
}

// tellSigner lets a signer know: invite, reminder, completed, declined,
// cancelled or expired. Mail goes out through the scheduler; a signer with
// an account also gets a notification.
func (s *Service) tellSigner(ctx context.Context, requestID int64, sg store.SignSigner, what string) {
	r, err := s.q.GetSignRequest(ctx, requestID)
	if err != nil {
		return
	}
	if what == "invite" || what == "reminder" {
		if stop, err := s.stopped(ctx, r.OwnerID, r.FileID); err != nil || stop {
			s.d.Log.WarnContext(ctx, "signing: signer not asked, the sender may no longer share the file", "request", requestID, "err", err)
			return
		}
	}
	if sg.UserID != nil {
		subject := map[string]string{
			"invite": "Please sign: " + r.Name, "reminder": "Reminder, please sign: " + r.Name,
			"completed": "Signed by everyone: " + r.Name, "declined": "Declined: " + r.Name,
			"cancelled": "Cancelled: " + r.Name, "expired": "Expired: " + r.Name,
		}[what]
		link := "/sign/" + s.linkToken(sg.ID)
		// The closing work, tried again, tells nobody twice.
		told := false
		if what == "completed" {
			told, _ = s.q.NotificationGiven(ctx, store.NotificationGivenParams{UserID: *sg.UserID, Subject: subject, LinkEnd: link})
		}
		if !told {
			if announce, err := s.d.Notes.Notify(ctx, nil, *sg.UserID, "signing", subject, link); err == nil {
				announce()
			}
		}
	}
	if sg.Email == "" || s.d.Mailer == nil || !s.d.Mailer.Enabled() || s.d.Jobs == nil {
		return
	}
	key := ""
	if what == "completed" {
		// The closing work, tried again, sends no second one while this waits.
		key = "completed-" + strconv.FormatInt(sg.ID, 10)
	}
	if _, err := s.d.Jobs.Enqueue(ctx, jobMail, key, mailJob{Signer: sg.ID, What: what}, time.Now()); err != nil {
		s.d.Log.WarnContext(ctx, "signing: mail not queued", "err", err)
	}
}

// tellOwner notifies the request's owner.
func (s *Service) tellOwner(ctx context.Context, requestID int64, what, who string) {
	r, err := s.q.GetSignRequest(ctx, requestID)
	if err != nil {
		return
	}
	subject := map[string]string{
		"signed": who + " signed " + r.Name, "completed": "Everyone signed " + r.Name, "paper": who + " asks to sign " + r.Name + " on paper",
		"declined": "Declined: " + r.Name, "expired": "Expired: " + r.Name, "cancelled": "Cancelled: " + r.Name,
	}[what]
	if subject == "" {
		return
	}
	if announce, err := s.d.Notes.Notify(ctx, nil, r.OwnerID, "signing", subject, "/pdf/signing/requests/"+strconv.FormatInt(r.ID, 10)); err == nil {
		announce()
	}
}

// mailOwner queues a mail to the request's sender (about: the signer it
// concerns, 0 for none): paper (a signer asks to sign on paper),
// declined, completed (with the copies).
func (s *Service) mailOwner(ctx context.Context, requestID int64, what string, about int64) {
	if !s.mailOn() || s.d.Jobs == nil {
		return
	}
	if _, err := s.d.Jobs.Enqueue(ctx, jobMail, "", mailJob{Request: requestID, About: about, What: what}, time.Now()); err != nil {
		s.d.Log.WarnContext(ctx, "signing: mail not queued", "err", err)
	}
}

// sendMail writes and sends one mail job.
func (s *Service) sendMail(ctx context.Context, j mailJob) error {
	if j.Signer == 0 {
		return s.sendOwnerMail(ctx, j)
	}
	sg, err := s.q.GetSigner(ctx, j.Signer)
	if err != nil {
		return err
	}
	r, err := s.q.GetSignRequest(ctx, sg.RequestID)
	if err != nil {
		return err
	}
	owner, _ := s.userByID(ctx, r.OwnerID)
	kind := MailKind(j.What)
	switch kind {
	case MailInvite, MailReminder, MailCompleted, MailDeclined, MailCancelled, MailExpired:
	default:
		return nil
	}
	v, err := s.mailFor(ctx, kind, r, owner, sg, s.Link(sg.ID))
	if err != nil {
		return err
	}
	var files []hmail.Attachment
	if kind == MailCompleted {
		if files, err = s.copies(ctx, r.ID, r.Name); err != nil {
			return err
		}
		v.Note = attachedNote(files != nil)
	}
	msg, err := v.render(sg.Email)
	if err != nil {
		return err
	}
	msg.Attachments = append(files, msg.Attachments...) // the letter has its mark
	if err := s.d.Mailer.Send(ctx, msg); err != nil || kind != MailCompleted {
		return err
	}
	attached := files != nil
	id := sg.ID
	return s.recordEvent(ctx, r.ID, entry{signer: &id, kind: evCopySent, actor: "Hearth", detail: copyWords(sg.Email, attached)})
}

// sendOwnerMail writes and sends a mail to a request's sender.
func (s *Service) sendOwnerMail(ctx context.Context, j mailJob) error {
	r, err := s.q.GetSignRequest(ctx, j.Request)
	if err != nil {
		return err
	}
	owner, err := s.userByID(ctx, r.OwnerID)
	if err != nil || owner.Email == "" {
		return err
	}
	var sg store.SignSigner
	if j.About != 0 {
		if sg, err = s.q.GetSigner(ctx, j.About); err != nil {
			return err
		}
	}
	kind := map[string]MailKind{"paper": MailPaper, "declined": MailOwnerDeclined, "completed": MailOwnerCompleted}[j.What]
	if kind == "" {
		return nil
	}
	v, err := s.mailFor(ctx, kind, r, owner, sg, s.d.Origin+"/pdf/signing/requests/"+strconv.FormatInt(r.ID, 10))
	if err != nil {
		return err
	}
	var files []hmail.Attachment
	if kind == MailOwnerCompleted {
		if files, err = s.copies(ctx, r.ID, r.Name); err != nil {
			return err
		}
		v.Note = attachedNote(files != nil)
	}
	msg, err := v.render(owner.Email)
	if err != nil {
		return err
	}
	msg.Attachments = append(files, msg.Attachments...) // the letter has its mark
	if err := s.d.Mailer.Send(ctx, msg); err != nil || kind != MailOwnerCompleted {
		return err
	}
	attached := files != nil
	return s.recordEvent(ctx, r.ID, entry{kind: evCopySent, actor: "Hearth", detail: copyWords(owner.Email, attached)})
}

// copies are the signed document and its record as attachments when
// they are small enough to travel by mail (nil otherwise: the mail's
// button opens them).
func (s *Service) copies(ctx context.Context, id int64, name string) ([]hmail.Attachment, error) {
	d, err := s.q.SignRequestDoc(ctx, id)
	if err != nil {
		return nil, err
	}
	rec, err := s.q.SignRequestRecord(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(d.Doc)+len(rec.Record) > mailAttachLimit || len(rec.Record) == 0 {
		return nil, nil
	}
	return []hmail.Attachment{
		{Name: mailedName(name, " (signed).pdf"), Type: "application/pdf", Data: d.Doc},
		{Name: mailedName(name, " (signing certificate).pdf"), Type: "application/pdf", Data: rec.Record},
	}, nil
}

// mailedName is a copy's name as an attachment: copyName's, without the
// quotation mark, which Files takes and a mail's file names do not
// (mail.Compose).
func mailedName(request, suffix string) string {
	return strings.ReplaceAll(copyName(request, suffix), `"`, "'")
}

// attachedNote is the line a completed mail carries about its copies.
func attachedNote(attached bool) string {
	if attached {
		return "The signed document and its signing certificate are attached."
	}
	return "The signed document and its signing certificate are too large to attach: the button opens them."
}

// copyWords is the trail's note of a copy mailed.
func copyWords(to string, attached bool) string {
	if attached {
		return "Signed document and signing certificate mailed to " + to + " as attachments"
	}
	return "Download link for the signed document and signing certificate mailed to " + to
}

// schedule sets a request's reminders and expiry on the scheduler.
func (s *Service) schedule(ctx context.Context, id int64, remindDays int, expires *time.Time) {
	if s.d.Jobs == nil {
		return
	}
	key := strconv.FormatInt(id, 10)
	if remindDays > 0 {
		_, _ = s.d.Jobs.Enqueue(ctx, jobRemind, key, map[string]int64{"request": id}, s.now().Add(time.Duration(remindDays)*24*time.Hour))
	}
	if expires != nil {
		_, _ = s.d.Jobs.Enqueue(ctx, jobExpire, key, nil, *expires)
	}
}

// JobKind is one scheduler kind (internal/jobs registers them).
type JobKind struct {
	Name    string
	Every   time.Duration
	Handler func(ctx context.Context, payload json.RawMessage) error
	// MaxAttempts and OnFail as jobs.Kind's (0 and nil: the defaults).
	MaxAttempts int
	OnFail      func(ctx context.Context, payload json.RawMessage, err error)
}

// JobKinds are the signing jobs: mail, reminders, expiry (at its time,
// and an hourly sweep for anything a lost job missed, which also finishes
// what was left unfinished), and the daily
// archive renewal and retention; and the retry of a request's closing work
// (finish.go).
func (s *Service) JobKinds() []JobKind {
	return []JobKind{
		{Name: jobMail, MaxAttempts: jobs.MailAttempts, Handler: func(ctx context.Context, raw json.RawMessage) error {
			var j mailJob
			if err := json.Unmarshal(raw, &j); err != nil {
				return err
			}
			return s.sendMail(ctx, j)
		}},
		{Name: jobRemind, Handler: func(ctx context.Context, raw json.RawMessage) error {
			var p struct {
				Request int64 `json:"request"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return err
			}
			r, err := s.q.GetSignRequest(ctx, p.Request)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if r.Status != "active" || r.RemindDays == 0 {
				return nil
			}
			// Not while the sender may not share the file; they may again
			// by the next.
			stop, err := s.stopped(ctx, r.OwnerID, r.FileID)
			if err == nil && !stop {
				err = s.remindPending(ctx, r.ID, "Hearth", Client{})
			}
			if err != nil {
				return err
			}
			s.schedule(ctx, r.ID, int(r.RemindDays), nil)
			return nil
		}},
		{Name: jobExpire, Handler: func(ctx context.Context, _ json.RawMessage) error { return s.Expire(ctx) }},
		{Name: jobSweep, Every: time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error { return s.Sweep(ctx) }},
		{Name: jobArchive, Every: 24 * time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error { return s.RenewArchives(ctx) }},
		{Name: jobRetention, Every: 24 * time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error { return s.ApplyRetention(ctx) }},
		s.finishKind(),
	}
}
