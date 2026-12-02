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
	"fmt"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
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
	if sg.UserID != nil {
		subject := map[string]string{
			"invite": "Please sign: " + r.Name, "reminder": "Reminder, please sign: " + r.Name,
			"completed": "Signed by everyone: " + r.Name, "declined": "Declined: " + r.Name,
			"cancelled": "Cancelled: " + r.Name, "expired": "Expired: " + r.Name,
		}[what]
		if announce, err := s.d.Notes.Notify(ctx, nil, *sg.UserID, "signing", subject, "/sign/"+s.linkToken(sg.ID)); err == nil {
			announce()
		}
	}
	if sg.Email == "" || s.d.Mailer == nil || !s.d.Mailer.Enabled() || s.d.Jobs == nil {
		return
	}
	if _, err := s.d.Jobs.Enqueue(ctx, jobMail, "", mailJob{Signer: sg.ID, What: what}, time.Now()); err != nil {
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
	link := s.Link(sg.ID)
	msg := hmail.Message{To: sg.Email}
	switch j.What {
	case "invite", "reminder":
		msg.Subject = owner.name() + " asks you to sign " + r.Name
		if j.What == "reminder" {
			msg.Subject = "Reminder: " + msg.Subject
		}
		body := fmt.Sprintf("Hello %s,\n\n%s asks you to sign \"%s\".\n", sg.Name, owner.name(), r.Name)
		if r.Message != "" {
			body += "\n" + r.Message + "\n"
		}
		body += "\nRead and sign it here:\n" + link + "\n"
		switch sg.VerifyMethod {
		case VerifyEmailCode:
			body += "\nThe page sends a code to this address before it opens the document.\n"
		case VerifyAccount:
			body += "\nYou will be asked to sign in to Hearth first.\n"
		}
		if r.ExpiresAt != nil {
			body += "\nThe request closes on " + r.ExpiresAt.UTC().Format("2 January 2006") + ".\n"
		}
		msg.Text = body + "\nThe link is yours alone; do not pass it on.\n"
	case "completed":
		msg.Subject = "Signed by everyone: " + r.Name
		msg.Text = fmt.Sprintf("Hello %s,\n\nEveryone has signed \"%s\".\n", sg.Name, r.Name)
		attached, err := s.attachCopies(ctx, &msg, r.ID, r.Name)
		if err != nil {
			return err
		}
		if !attached {
			msg.Text += "\nThe signed document and its signing certificate can be downloaded here:\n" + link + "\n"
		}
		if err := s.d.Mailer.Send(ctx, finish(msg)); err != nil {
			return err
		}
		id := sg.ID
		return s.recordEvent(ctx, r.ID, entry{signer: &id, kind: evCopySent, actor: "Hearth", detail: copyWords(sg.Email, attached)})
	case "declined", "cancelled", "expired":
		word := map[string]string{"declined": "was declined", "cancelled": "was cancelled by " + owner.name(), "expired": "has expired"}[j.What]
		msg.Subject = strings.ToUpper(j.What[:1]) + j.What[1:] + ": " + r.Name
		msg.Text = fmt.Sprintf("Hello %s,\n\nThe request to sign \"%s\" %s. Nothing more is needed from you.\n", sg.Name, r.Name, word)
	default:
		return nil
	}
	return s.d.Mailer.Send(ctx, finish(msg))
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
	view := s.d.Origin + "/pdf/signing/requests/" + strconv.FormatInt(r.ID, 10)
	msg := hmail.Message{To: owner.Email}
	switch j.What {
	case "paper":
		msg.Subject = sg.Name + " asks to sign " + r.Name + " on paper"
		msg.Text = fmt.Sprintf("%s asks to sign \"%s\" on paper instead of electronically. The request stays open.\n\n%s\n", who(sg), r.Name, view)
	case "declined":
		msg.Subject = "Declined: " + r.Name
		msg.Text = fmt.Sprintf("%s declined to sign \"%s\". The request is closed.\n", who(sg), r.Name)
		if sg.DeclinedReason != "" {
			msg.Text += "\nTheir reason: " + sg.DeclinedReason + "\n"
		}
		msg.Text += "\n" + view + "\n"
	case "completed":
		msg.Subject = "Signed by everyone: " + r.Name
		msg.Text = fmt.Sprintf("Everyone has signed \"%s\". The signed document and its signing certificate are in your files:\n%s\n%s\n",
			r.Name, r.ResultPath, r.CertificatePath)
		attached, err := s.attachCopies(ctx, &msg, r.ID, r.Name)
		if err != nil {
			return err
		}
		if err := s.d.Mailer.Send(ctx, finish(msg)); err != nil {
			return err
		}
		return s.recordEvent(ctx, r.ID, entry{kind: evCopySent, actor: "Hearth", detail: copyWords(owner.Email, attached)})
	default:
		return nil
	}
	return s.d.Mailer.Send(ctx, finish(msg))
}

// attachCopies attaches the signed document and the record to msg when
// they are small enough to travel by mail.
func (s *Service) attachCopies(ctx context.Context, msg *hmail.Message, id int64, name string) (bool, error) {
	d, err := s.q.SignRequestDoc(ctx, id)
	if err != nil {
		return false, err
	}
	rec, err := s.q.SignRequestRecord(ctx, id)
	if err != nil {
		return false, err
	}
	if len(d.Doc)+len(rec.Record) > mailAttachLimit || len(rec.Record) == 0 {
		return false, nil
	}
	msg.Attachments = []hmail.Attachment{
		{Name: name + " (signed).pdf", Type: "application/pdf", Data: d.Doc},
		{Name: name + " (signing certificate).pdf", Type: "application/pdf", Data: rec.Record},
	}
	msg.Text += "\nThe signed document and its signing certificate are attached.\n"
	return true, nil
}

// copyWords is the trail's note of a copy mailed.
func copyWords(to string, attached bool) string {
	if attached {
		return "Signed document and signing certificate mailed to " + to + " as attachments"
	}
	return "Download link for the signed document and signing certificate mailed to " + to
}

// finish adds Hearth's signature to a mail.
func finish(m hmail.Message) hmail.Message {
	m.Text += "\n-- \nHearth\n"
	return m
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
// and an hourly sweep for anything a lost job missed), and the daily
// archive renewal and retention; and the retry of a request's closing work
// (finish.go).
func (s *Service) JobKinds() []JobKind {
	return []JobKind{
		{Name: jobMail, Handler: func(ctx context.Context, raw json.RawMessage) error {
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
			if err != nil || r.Status != "active" || r.RemindDays == 0 {
				return nil
			}
			if err := s.remindPending(ctx, r.ID, "Hearth", Client{}); err != nil {
				return err
			}
			s.schedule(ctx, r.ID, int(r.RemindDays), nil)
			return nil
		}},
		{Name: jobExpire, Handler: func(ctx context.Context, _ json.RawMessage) error { return s.Expire(ctx) }},
		{Name: jobSweep, Every: time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error { return s.Expire(ctx) }},
		{Name: jobArchive, Every: 24 * time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error { return s.RenewArchives(ctx) }},
		{Name: jobRetention, Every: 24 * time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error { return s.ApplyRetention(ctx) }},
		s.finishKind(),
	}
}
