package mailadmin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"

	"hearth/internal/audit"
	"hearth/internal/fault"
	"hearth/internal/mailprov"
)

// Mail limits (Administration, Mailboxes, Limits): the one place an
// admin changes how much the mail server lets people send. The four
// values live in different settings objects of Hearth Mail (singletons of
// its registry); this page reads and writes them there, live, through
// the same management API as the rest of the page. Nothing is kept in
// Hearth: what the page shows is what the server holds, and a value the
// server does not answer (an older Hearth Mail without the setting, a
// rule an admin wrote in the server's own console instead of a number)
// is shown as unavailable, never as a guessed default.

// MailLimits are the four limits as the page shows them. A nil value is
// one the server did not give as a plain number.
type MailLimits struct {
	// DailyRecipients: how many recipients one mailbox may send to in a day.
	DailyRecipients *int64 `json:"dailyRecipients"`
	// RecipientsPerMessage: recipients one message may have.
	RecipientsPerMessage *int64 `json:"recipientsPerMessage"`
	// AttachmentMB: the largest total of attachments a message may carry
	// through JMAP (Hearth's own sending), in MB of 1,000,000 bytes as the
	// server counts it; a value that is not whole MB keeps its decimals.
	AttachmentMB *float64 `json:"attachmentMb"`
	// MessagesPerConnection: messages one SMTP connection may send.
	MessagesPerConnection *int64 `json:"messagesPerConnection"`
	// LinkThresholdMB: Hearth's own size above which files go out as
	// links (MAIL_LINK_THRESHOLD_MB), in the same MB as AttachmentMB: the
	// attachment limit may not be below it.
	LinkThresholdMB float64 `json:"linkThresholdMb"`
}

// MailLimitsChange is what Save sends: the values to write. A nil value
// is left as the server has it (one the page showed as unavailable and
// the admin did not fill in).
type MailLimitsChange struct {
	DailyRecipients       *int64   `json:"dailyRecipients,omitempty"`
	RecipientsPerMessage  *int64   `json:"recipientsPerMessage,omitempty"`
	AttachmentMB          *float64 `json:"attachmentMb,omitempty"`
	MessagesPerConnection *int64   `json:"messagesPerConnection,omitempty"`
}

// limitField is where one limit lives on the server: a singleton object
// of the registry and one of its properties, either a plain number or an
// expression (the server's {"match": rules, "else": value}) whose value
// this page sets as a plain number with no rules.
type limitField struct {
	object   string // the registry object, e.g. "x:MtaStageRcpt"
	property string
	expr     bool
}

// The fields of the four limits on Hearth Mail.
var (
	recipientsField = limitField{object: "x:MtaStageRcpt", property: "maxRecipients", expr: true}
	attachmentField = limitField{object: "x:Email", property: "maxAttachmentSize"}
	messagesField   = limitField{object: "x:MtaStageData", property: "maxMessages", expr: true}
	// dailyField is the server's default daily sending limit, counted
	// as Gmail counts it: every recipient of every message an account
	// submits in 24 hours (hearth-mail docs/integration.md, "The daily
	// sending limit"). An account's own override (x:Account quotas) is
	// not this page's. A Hearth Mail older than the limit answers without
	// it, and the page shows it as unavailable.
	dailyField = limitField{object: "x:Email", property: "maxDailyRecipients"}
)

// The ranges an admin may set. Each is wide enough for any organisation
// and narrow enough that a typing slip (an extra zero or three) is
// caught; the attachment's lower end is Hearth's link threshold.
const (
	maxDaily       = 1_000_000 // the server's own maximum
	maxRecipients  = 10000
	maxMessages    = 10000
	maxAttachMB    = 1000
	bytesPerMB     = 1_000_000
	attachDecimals = 10 // tenths of a MB
)

// mb is a byte count in MB, to one decimal (rounded up, so a minimum in
// MB is never below the bytes it stands for).
func mb(bytes int64) float64 {
	return math.Ceil(float64(bytes)*attachDecimals/bytesPerMB) / attachDecimals
}

// Limits reads the four limits from the server, each in its own request
// and all at once: one the server refuses (a field an older Hearth Mail
// lacks) leaves the other three readable, and the page waits for one
// round trip, not four.
func (s *Service) Limits(ctx context.Context) (MailLimits, error) {
	c, err := s.client()
	if err != nil {
		return MailLimits{}, err
	}
	out := MailLimits{LinkThresholdMB: mb(s.d.LinkThreshold)}
	fields := []limitField{dailyField, recipientsField, attachmentField, messagesField}
	vals := make([]*int64, len(fields))
	errs := make([]error, len(fields))
	var wg sync.WaitGroup
	for i, f := range fields {
		wg.Add(1)
		go func() {
			defer wg.Done()
			vals[i], errs[i] = readLimit(ctx, c, f)
		}()
	}
	wg.Wait()
	// The server away answers for the whole page (the same refusal as the
	// rest of Mailboxes); a single field it refuses or holds as a rule is
	// that field unavailable, logged so an admin's report can be traced.
	for i, e := range errs {
		if errors.Is(e, mailprov.ErrUnavailable) {
			return MailLimits{}, s.refusal(ctx, e)
		}
		if e != nil {
			s.d.Log.InfoContext(ctx, "mailadmin: a mail limit is unavailable", "object", fields[i].object, "property", fields[i].property, "err", e)
		}
	}
	out.DailyRecipients, out.RecipientsPerMessage, out.MessagesPerConnection = vals[0], vals[1], vals[3]
	if vals[2] != nil {
		v := float64(*vals[2]) / bytesPerMB
		out.AttachmentMB = &v
	}
	return out, nil
}

// errNotNumber: the server holds the field as something other than one
// plain number (rules, or an expression), which the page does not show.
var errNotNumber = errors.New("not a plain number")

// readLimit reads one field of a singleton: its value as a whole number,
// or an error when the server refuses or holds something else.
func readLimit(ctx context.Context, c *mailprov.Client, f limitField) (*int64, error) {
	var r struct{ List []map[string]json.RawMessage }
	if err := c.Call(ctx, f.object+"/get", map[string]any{"ids": []string{"singleton"}, "properties": []string{f.property}}, &r); err != nil {
		return nil, err
	}
	if len(r.List) != 1 {
		return nil, fmt.Errorf("%s: no singleton", f.object)
	}
	raw, ok := r.List[0][f.property]
	if !ok {
		return nil, fmt.Errorf("%s: no %s", f.object, f.property)
	}
	if !f.expr {
		var n int64
		if err := json.Unmarshal(raw, &n); err != nil {
			return nil, errNotNumber
		}
		return &n, nil
	}
	var e struct {
		Match map[string]json.RawMessage `json:"match"`
		Else  string                     `json:"else"`
	}
	if err := json.Unmarshal(raw, &e); err != nil || len(e.Match) > 0 {
		return nil, errNotNumber
	}
	n, err := strconv.ParseInt(strings.TrimSpace(e.Else), 10, 64)
	if err != nil {
		return nil, errNotNumber
	}
	return &n, nil
}

// limitValue is the JSON the server keeps for a field set to n.
func (f limitField) value(n int64) any {
	if f.expr {
		return map[string]any{"match": map[string]any{}, "else": strconv.FormatInt(n, 10)}
	}
	return n
}

// checkLimits refuses a value out of its range, naming the field in plain
// words. linkThreshold is Hearth's link size in bytes: files up to it go
// attached, so the attachment limit may not be below it.
func checkLimits(in MailLimitsChange, linkThreshold int64) error {
	count := func(p *int64, field, name string, max int64) error {
		if p != nil && (*p < 1 || *p > max) {
			return fault.Invalid(field, fmt.Sprintf("%s: from 1 to %d", name, max))
		}
		return nil
	}
	if err := count(in.DailyRecipients, "dailyRecipients", "Recipients a day", maxDaily); err != nil {
		return err
	}
	if err := count(in.RecipientsPerMessage, "recipientsPerMessage", "Recipients per message", maxRecipients); err != nil {
		return err
	}
	if err := count(in.MessagesPerConnection, "messagesPerConnection", "Messages per SMTP connection", maxMessages); err != nil {
		return err
	}
	if a := in.AttachmentMB; a != nil {
		low := mb(linkThreshold)
		if math.IsNaN(*a) || *a > maxAttachMB {
			return fault.Invalid("attachmentMb", fmt.Sprintf("Largest attachment: at most %d MB", maxAttachMB))
		}
		if int64(math.Round(*a*bytesPerMB)) < linkThreshold {
			return fault.Invalid("attachmentMb", fmt.Sprintf("Largest attachment: at least %s MB, the size above which files are sent as links",
				strconv.FormatFloat(low, 'f', -1, 64)))
		}
	}
	return nil
}

// SetLimits writes the values given, all in one request to the server,
// after checking their ranges; the server applies them at once (its
// settings reload, which it reports). The audit log keeps the values
// written.
func (s *Service) SetLimits(ctx context.Context, actor audit.Actor, in MailLimitsChange) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	if err := checkLimits(in, s.d.LinkThreshold); err != nil {
		return err
	}
	// A daily limit on a server without one is refused before anything
	// is written: the server runs a request's calls one by one and keeps
	// those before a failed one, so finding out at the write would leave
	// the other values half saved.
	if in.DailyRecipients != nil {
		if _, err := readLimit(ctx, c, dailyField); errors.Is(err, mailprov.ErrUnavailable) {
			return s.refusal(ctx, err)
		} else if err != nil && !errors.Is(err, errNotNumber) {
			return errNoDaily
		}
	}
	// The writes, by object (one update each), in one request.
	byObject := map[string]map[string]any{}
	details := map[string]any{}
	put := func(f limitField, n int64, name string) {
		if byObject[f.object] == nil {
			byObject[f.object] = map[string]any{}
		}
		byObject[f.object][f.property] = f.value(n)
		details[name] = n
	}
	if in.DailyRecipients != nil {
		put(dailyField, *in.DailyRecipients, "dailyRecipients")
	}
	if in.RecipientsPerMessage != nil {
		put(recipientsField, *in.RecipientsPerMessage, "recipientsPerMessage")
	}
	if in.AttachmentMB != nil {
		put(attachmentField, int64(math.Round(*in.AttachmentMB*bytesPerMB)), "attachmentBytes")
	}
	if in.MessagesPerConnection != nil {
		put(messagesField, *in.MessagesPerConnection, "messagesPerConnection")
	}
	if len(byObject) == 0 {
		return nil
	}
	calls := []mailprov.Invocation{}
	for obj, patch := range byObject {
		calls = append(calls, mailprov.Invocation{Method: obj + "/set", ID: obj, Args: map[string]any{"update": map[string]any{"singleton": patch}}})
	}
	r, err := c.Batch(ctx, calls...)
	if err != nil {
		return s.refusal(ctx, err)
	}
	if why := notApplied(r); why != "" {
		_ = s.record(ctx, actor, "limits.set", "limits", details)
		return fault.New(502, "mail_not_applied", why)
	}
	return s.record(ctx, actor, "limits.set", "limits", details)
}

// notApplied is why settings the server saved are not running, "" when
// they are: the server says it with each write (one node away, a value it
// could not build), and the admin sees its sentence.
func notApplied(answers map[string]json.RawMessage) string {
	for _, raw := range answers {
		var a struct {
			Reload *struct {
				Applied     bool   `json:"applied"`
				Description string `json:"description"`
			} `json:"x:settingsReload"`
		}
		if json.Unmarshal(raw, &a) == nil && a.Reload != nil && !a.Reload.Applied {
			return a.Reload.Description
		}
	}
	return ""
}

var errNoDaily = fault.Conflict("mail_no_daily_limit", "This Hearth Mail has no daily sending limit")
