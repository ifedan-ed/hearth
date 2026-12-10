package signing

// The signing mails (docs/plans/pdf-forms-rules.md, part 2): every mail
// to a signer or a request's sender is a heading, the facts (document,
// sender, due date, the identity check), the sender's own message quoted
// and one button, in Hearth's one mail design (mail.Letter), as HTML and
// as plain text with the same words.
//
// The subject and the heading of each mail are the admins' to change
// (Administration, Signing, Mail wording) with placeholders from a fixed
// list. Their text and the values put in are both plain text: the
// letter's templates escape the whole, so neither a document's name nor
// an admin's wording can add markup or a link.

import (
	"context"
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	hmail "hearth/internal/mail"
)

// MailKind is one of the signing mails.
type MailKind string

// The mails: to signers, then to the request's sender.
const (
	MailInvite         MailKind = "invite"
	MailReminder       MailKind = "reminder"
	MailCompleted      MailKind = "completed"
	MailDeclined       MailKind = "declined"
	MailCancelled      MailKind = "cancelled"
	MailExpired        MailKind = "expired"
	MailOwnerCompleted MailKind = "owner_completed"
	MailOwnerDeclined  MailKind = "owner_declined"
	MailPaper          MailKind = "paper"
)

// Wording is a mail's subject and heading as an admin set them ("" each:
// Hearth's own).
type Wording struct {
	Subject string `json:"subject" maxLength:"200"`
	Heading string `json:"heading" maxLength:"1000"`
}

// MailText is one mail's wording as the admin screen shows it: the
// admin's, and Hearth's own beside it.
type MailText struct {
	Kind    MailKind `json:"kind"`
	Label   string   `json:"label"`
	Wording Wording  `json:"wording"`
	Default Wording  `json:"default"`
}

// mailDefaults are Hearth's own words, in the admin screen's order.
var mailDefaults = []struct {
	kind  MailKind
	label string
	w     Wording
}{
	{MailInvite, "Request to sign", Wording{"{sender} sent you {document} to sign", "{sender} sent you a document to review and sign"}},
	{MailReminder, "Reminder", Wording{"Reminder: {document} is waiting for your signature", "{sender} is still waiting for your signature"}},
	{MailCompleted, "Completed (to signers)", Wording{"Completed: {document}", "Everyone has signed {document}"}},
	{MailDeclined, "Declined (to signers)", Wording{"Declined: {document}", "The request to sign {document} was declined"}},
	{MailCancelled, "Cancelled", Wording{"Cancelled: {document}", "{sender} cancelled the request to sign {document}"}},
	{MailExpired, "Expired", Wording{"Expired: {document}", "The request to sign {document} expired"}},
	{MailOwnerCompleted, "Completed (to the sender)", Wording{"Completed: {document}", "Everyone has signed {document}"}},
	{MailOwnerDeclined, "Declined (to the sender)", Wording{"{signer} declined to sign {document}", "{signer} declined to sign {document}"}},
	{MailPaper, "Asked to sign on paper", Wording{"{signer} asks to sign {document} on paper", "{signer} asks to sign {document} on paper"}},
}

// placeholders are the only names the wording may use.
var placeholders = map[string]bool{"sender": true, "sender_email": true, "signer": true, "document": true, "due": true, "instance": true}

// PlaceholderNames lists them for the admin screen.
func PlaceholderNames() []string {
	out := make([]string, 0, len(placeholders))
	for k := range placeholders {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var placeholder = regexp.MustCompile(`\{([^{}]*)\}`)

// checkWording refuses wording with a placeholder not on the list, a
// line break in a subject, or a mail not known.
func checkWording(all map[MailKind]Wording) error {
	known := map[MailKind]bool{}
	for _, d := range mailDefaults {
		known[d.kind] = true
	}
	for k, w := range all {
		if !known[k] {
			return fault.Invalid("bad_wording", "Unknown mail "+string(k))
		}
		if strings.ContainsAny(w.Subject, "\r\n") {
			return fault.Invalid("bad_wording", "A subject is one line")
		}
		for _, s := range []string{w.Subject, w.Heading} {
			for _, m := range placeholder.FindAllStringSubmatch(s, -1) {
				if !placeholders[m[1]] {
					return fault.Invalid("bad_wording", "Unknown placeholder {"+m[1]+"}")
				}
			}
		}
	}
	return nil
}

// fill puts values in for the placeholders of s (plain text in, plain
// text out: escaping is the template's).
func fill(s string, v map[string]string) string {
	return placeholder.ReplaceAllStringFunc(s, func(m string) string {
		if val, ok := v[m[1:len(m)-1]]; ok {
			return val
		}
		return m
	})
}

// wordingOf is the admins' wording as stored (an empty or broken value
// reads as none).
func wordingOf(raw []byte) map[MailKind]Wording {
	out := map[MailKind]Wording{}
	_ = json.Unmarshal(raw, &out)
	return out
}

// words is mail k's subject and heading: the admins' where set, Hearth's
// own otherwise.
func words(k MailKind, admin map[MailKind]Wording) Wording {
	var w Wording
	for _, d := range mailDefaults {
		if d.kind == k {
			w = d.w
		}
	}
	if a, ok := admin[k]; ok {
		if strings.TrimSpace(a.Subject) != "" {
			w.Subject = a.Subject
		}
		if strings.TrimSpace(a.Heading) != "" {
			w.Heading = a.Heading
		}
	}
	return w
}

// fact is one line of a mail's facts: a label and its value.
type fact struct{ Label, Value string }

// mailView is everything a signing mail says.
type mailView struct {
	// Instance is the instance's name, Site Hearth's address.
	Instance, Site   string
	Subject, Heading string
	// Lead is one more sentence under the heading ("" none).
	Lead string
	// Message is the sender's own note, From its writer.
	Message, From string
	Facts         []fact
	// Button and URL are the one call to action ("" none).
	Button, URL string
	// Note is a muted line under the button (attachments, a reminder).
	Note string
	// Safety: the link is the signer's own; say so.
	Safety bool
	Footer string
}

// letter is v in Hearth's mail design.
func (v mailView) letter() hmail.Letter {
	l := hmail.Letter{Subject: v.Subject, Heading: v.Heading, Lead: v.Lead, Quote: v.Message, Button: v.Button, URL: v.URL,
		Note: v.Note, Why: v.Footer, Site: v.Site}
	if v.Message != "" {
		l.QuoteFrom = "Message from " + v.From
	}
	for _, f := range v.Facts {
		l.Facts = append(l.Facts, hmail.Fact{Label: f.Label, Value: f.Value})
	}
	if v.Safety {
		l.Why += " This link is yours alone: please do not forward this mail."
	}
	return l
}

// render writes v as a mail to to.
func (v mailView) render(to string) (hmail.Message, error) { return v.letter().Message(to) }

// oneLine keeps a header on one line.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// about is what a mail states about its request, apart from where it
// came from: mailFor reads it from the request, PreviewMail makes it up.
type about struct {
	Document, Sender, SenderEmail, Message string
	// Due is the request's end in words ("" none), DaysLeft the whole
	// days to it; RemindDays how often reminders go.
	Due                  string
	DaysLeft, RemindDays int
	// Verify is the signer's identity check (VerifyLink, ...).
	Verify string
	// Signer is who the sender's mail is about, Reason their reason to
	// decline; Result and Certificate where the signed files are.
	Signer, Reason, Result, Certificate string
}

// compose is mail k from what a: the wording (the admins' where set)
// with the placeholders filled, the lead, the facts and the button to
// link (none for the closing mails to signers).
func (v mailView) compose(k MailKind, admin map[MailKind]Wording, a about, link string) mailView {
	vals := map[string]string{"sender": a.Sender, "sender_email": a.SenderEmail, "signer": a.Signer, "document": a.Document, "due": a.Due, "instance": v.Instance}
	w := words(k, admin)
	v.Subject, v.Heading = fill(w.Subject, vals), fill(w.Heading, vals)
	from := a.Sender
	if a.SenderEmail != "" {
		from += " (" + a.SenderEmail + ")"
	}
	v.Footer = "Sent for " + a.Sender + "."
	switch k {
	case MailInvite, MailReminder:
		v.Message, v.From = strings.TrimSpace(a.Message), a.Sender
		v.Facts = append(v.Facts, fact{"Document", a.Document}, fact{"From", from})
		if a.Due != "" {
			by := a.Due
			if k == MailReminder && a.DaysLeft > 0 {
				by += " (" + plural(a.DaysLeft, "day") + " left)"
			}
			v.Facts = append(v.Facts, fact{"Sign by", by})
		}
		if k == MailInvite && a.RemindDays > 0 {
			v.Facts = append(v.Facts, fact{"Reminders", "Every " + plural(a.RemindDays, "day") + " until signed"})
		}
		switch a.Verify {
		case VerifyEmailCode:
			v.Facts = append(v.Facts, fact{"Identity check", "A code is sent to this address before the document opens"})
		case VerifyAccount:
			v.Facts = append(v.Facts, fact{"Identity check", "Sign in to " + v.Instance + " first"})
		}
		v.Button, v.URL, v.Safety = "Review and sign", link, true
	case MailCompleted:
		v.Facts = append(v.Facts, fact{"Document", a.Document}, fact{"From", from})
		v.Button, v.URL = "Open the signed document", link
	case MailCancelled, MailExpired, MailDeclined:
		v.Lead = "Nothing more is needed from you."
		v.Facts = append(v.Facts, fact{"Document", a.Document}, fact{"From", from})
	case MailOwnerCompleted:
		v.Lead = "The signed document and its signing certificate are in your files."
		v.Facts = append(v.Facts, fact{"Signed document", a.Result}, fact{"Signing certificate", a.Certificate})
		v.Button, v.URL = "View the request", link
	case MailOwnerDeclined:
		v.Lead = "The request is closed."
		v.Facts = append(v.Facts, fact{"Document", a.Document}, fact{"Declined by", a.Signer})
		if a.Reason != "" {
			v.Facts = append(v.Facts, fact{"Reason", a.Reason})
		}
		v.Button, v.URL = "View the request", link
	case MailPaper:
		v.Lead = "They ask to sign on paper instead of electronically. The request stays open."
		v.Facts = append(v.Facts, fact{"Document", a.Document}, fact{"Signer", a.Signer})
		v.Button, v.URL = "View the request", link
	}
	return v
}

// mailFor is mail k about request r from its sender owner, to or about
// signer sg (zero for none), with its button to link.
func (s *Service) mailFor(ctx context.Context, k MailKind, r store.GetSignRequestRow, owner User, sg store.SignSigner, link string) (mailView, error) {
	set, err := s.settings(ctx)
	if err != nil {
		return mailView{}, err
	}
	a := about{Document: r.Name, Sender: owner.name(), SenderEmail: owner.Email, Message: r.Message, RemindDays: int(r.RemindDays),
		Verify: sg.VerifyMethod, Reason: sg.DeclinedReason, Result: r.ResultPath, Certificate: r.CertificatePath}
	if k == MailOwnerDeclined || k == MailPaper {
		a.Signer = who(sg)
	} else {
		a.Signer = sg.Name
	}
	if r.ExpiresAt != nil {
		a.Due = r.ExpiresAt.UTC().Format("2 January 2006")
		a.DaysLeft = int(math.Ceil(r.ExpiresAt.Sub(s.now()).Hours() / 24))
	}
	return s.look(ctx).compose(k, wordingOf(set.MailWording), a, link), nil
}

// look is the instance's name and Hearth's address for a mail.
func (s *Service) look(ctx context.Context) mailView {
	name := "Hearth"
	if s.d.Instance != nil {
		name = s.d.Instance(ctx)
	}
	return mailView{Instance: name, Site: s.d.Origin}
}

// plural is n with its noun, "1 day" or "3 days".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// cleanWording checks the admins' wording and keeps only what differs
// from nothing (trimmed; a mail with neither value left out), as stored.
func cleanWording(in map[MailKind]Wording) ([]byte, error) {
	out := map[MailKind]Wording{}
	for k, w := range in {
		w = Wording{Subject: oneLine(w.Subject), Heading: strings.TrimSpace(w.Heading)}
		if w.Subject != "" || w.Heading != "" {
			out[k] = w
		}
	}
	if err := checkWording(out); err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

// PreviewMail is mail k with wording w (Hearth's own where empty) and
// sample values: what Administration, Signing shows before saving. The
// HTML part as a page (the mark inside it, since a page has no cid:
// parts), or the text part when text is true, exactly as mailed.
func (s *Service) PreviewMail(ctx context.Context, k MailKind, w Wording, text bool) (subject, body string, err error) {
	sample, err := s.sampleMail(ctx, k, w)
	if err != nil {
		return "", "", err
	}
	l := sample.letter()
	if text {
		t, _, err := l.Render()
		return oneLine(l.Subject), t, err
	}
	h, err := l.Page(false)
	return oneLine(l.Subject), h, err
}

// PreviewMailPage is the same sample mail's HTML for the admin preview's
// frame: it looks as the mail does, but its button and links lead
// nowhere (Letter.Page, inert), since the sample link is no real request
// and a preview is to be read, not pressed.
func (s *Service) PreviewMailPage(ctx context.Context, k MailKind, w Wording) (string, error) {
	sample, err := s.sampleMail(ctx, k, w)
	if err != nil {
		return "", err
	}
	return sample.letter().Page(true)
}

// sampleMail is mail k with wording w and the previews' sample values.
func (s *Service) sampleMail(ctx context.Context, k MailKind, w Wording) (mailView, error) {
	if err := checkWording(map[MailKind]Wording{k: w}); err != nil {
		return mailView{}, err
	}
	due := s.now().AddDate(0, 0, 10).UTC()
	a := about{Document: "Service agreement", Sender: "Alex Morgan", SenderEmail: "alex@example.org",
		Message: "Hello Sam,\nHere is the agreement we discussed. Page 3 has the dates.", Due: due.Format("2 January 2006"), DaysLeft: 10,
		RemindDays: 3, Verify: VerifyEmailCode, Signer: "Sam Okafor", Reason: "The dates on page 3 are wrong.",
		Result: "/Signing/Service agreement (signed).pdf", Certificate: "/Signing/Service agreement (signing certificate).pdf"}
	if k == MailOwnerDeclined || k == MailPaper {
		a.Signer = "Sam Okafor <sam@example.org>"
	}
	sample := s.look(ctx).compose(k, map[MailKind]Wording{k: w}, a, s.d.Origin+"/sign/sample")
	if k == MailCompleted || k == MailOwnerCompleted {
		sample.Note = attachedNote(true)
	}
	return sample, nil
}
