// Package digest is the weekly summary for admins: one mail a week with
// what needs their attention at the top (real problems only, each checked
// when the mail is made) and then a few plain figures per area, each with
// a link to its admin page. It is modelled on Hearth Mail's weekly digest, and
// built to avoid that digest's trap: an attention line is a fresh
// measurement taken when the mail is made, never an old report read back.
//
// Counts only, never content: no file names people chose, nothing asked
// of the Copilot, no mail.
//
// The admins choose whether it is sent, the day, hour and time zone, and
// who gets it (every admin, or a list of addresses); "send a preview"
// mails it at once to the admin who asked. An hourly job sends it at the
// chosen hour, once (digest_settings.last_sent_for), and catches up within
// a few hours if Hearth was down at that hour.
package digest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"slices"
	"strings"
	"time"
	// The image has no zone files; time zones come with the binary.
	_ "time/tzdata"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
	hmail "hearth/internal/mail"
	"hearth/internal/stats"
)

// Job kinds: the hourly look at whether the summary is due, and the daily
// figures the week's changes are worked out from.
const (
	kindWeekly = "digest.weekly"
	kindDaily  = "stats.daily"
)

// catchUp is how late a summary may still go out after its hour, when
// Hearth was down then (a deploy at the chosen hour).
const catchUp = 6 * time.Hour

// Recipients.
const (
	SendToAdmins    = "admins"
	SendToAddresses = "addresses"
)

// Errors the admin screen shows.
var (
	ErrNoMail      = fault.New(503, "mail_off", "Mail is not set up on this server, so the summary cannot be sent")
	ErrNoAddress   = fault.New(400, "no_address", "Your account has no email address to send the preview to")
	errBadZone     = fault.New(400, "bad_time_zone", "Unknown time zone")
	errNoAddresses = fault.New(400, "no_addresses", "Give at least one address, or send to all admins")
)

// Mailer sends one message (internal/mail; a nil *mail.Mailer is off).
type Mailer interface {
	Send(ctx context.Context, msg hmail.Message) error
	Enabled() bool
}

// Deps is what the summary is made from.
type Deps struct {
	Pool   *pgxpool.Pool
	Mailer Mailer
	Jobs   *jobs.Runner
	// Instance is the instance's name, from Theming.
	Instance func(ctx context.Context) string
	// Origin is Hearth's public address (https://hearth.example.org).
	Origin string
	Checks Checks
	Log    *slog.Logger
	// Now, for tests; time.Now otherwise.
	Now func() time.Time
}

// Service makes and sends the summary.
type Service struct{ d Deps }

// New makes the service. Register its jobs before the runner starts.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	d.Checks.defaults()
	return &Service{d: d}
}

// Register adds the hourly summary job and the daily figures job.
func (s *Service) Register() {
	s.d.Jobs.Register(jobs.Kind{Name: kindWeekly, Every: time.Hour, Timeout: 10 * time.Minute, MaxAttempts: 4,
		Handler: func(ctx context.Context, _ json.RawMessage) error { return s.SendIfDue(ctx) }})
	s.d.Jobs.Register(jobs.Kind{Name: kindDaily, Every: 24 * time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		return stats.RecordDay(ctx, s.d.Pool, s.d.Now())
	}})
}

// ------------------------------------------------------------- settings --

// SummarySettings are the admins' choices, one explicit value each.
type SummarySettings struct {
	Enabled bool `json:"enabled"`
	// Weekday: 0 Sunday to 6 Saturday.
	Weekday  int    `json:"weekday" minimum:"0" maximum:"6"`
	Hour     int    `json:"hour" minimum:"0" maximum:"23"`
	TimeZone string `json:"timeZone" minLength:"1" maxLength:"64" doc:"An IANA time zone, such as Europe/Berlin"`
	SendTo   string `json:"sendTo" enum:"admins,addresses" doc:"admins: every admin with an email address; addresses: the list"`
	// Addresses: used when SendTo is addresses.
	Addresses []string `json:"addresses" maxItems:"20"`
}

// SummaryView is the admin screen's data.
type SummaryView struct {
	Settings SummarySettings `json:"settings"`
	// Recipients is who gets the next summary.
	Recipients []string `json:"recipients"`
	// AdminsWithoutEmail get nothing (with SendTo admins).
	AdminsWithoutEmail int64 `json:"adminsWithoutEmail"`
	// NextRun is when the next one goes out (absent when switched off).
	NextRun *time.Time `json:"nextRun,omitempty"`
	// LastSent is the scheduled time of the last one sent.
	LastSent *time.Time `json:"lastSent,omitempty"`
	// MailEnabled: mail is set up, so it can be sent at all.
	MailEnabled bool `json:"mailEnabled"`
}

func (s *Service) row(ctx context.Context) (store.DigestSetting, error) {
	q := store.New(s.d.Pool)
	r, err := q.GetDigestSettings(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		// The migration writes the row; put it back if it went.
		if err := q.EnsureDigestSettings(ctx); err != nil {
			return r, err
		}
		r, err = q.GetDigestSettings(ctx)
	}
	return r, err
}

func settingsOf(r store.DigestSetting) SummarySettings {
	return SummarySettings{Enabled: r.Enabled, Weekday: int(r.Weekday), Hour: int(r.Hour), TimeZone: r.TimeZone, SendTo: r.SendTo,
		Addresses: append([]string{}, r.Addresses...)}
}

// Admin is the settings with who would get the summary and when.
func (s *Service) Admin(ctx context.Context) (SummaryView, error) {
	r, err := s.row(ctx)
	if err != nil {
		return SummaryView{}, err
	}
	set := settingsOf(r)
	v := SummaryView{Settings: set, MailEnabled: s.d.Mailer != nil && s.d.Mailer.Enabled(), LastSent: r.LastSentFor}
	if v.Recipients, err = s.recipients(ctx, set); err != nil {
		return SummaryView{}, err
	}
	if set.SendTo == SendToAdmins {
		if v.AdminsWithoutEmail, err = store.New(s.d.Pool).DigestAdminsWithoutEmail(ctx); err != nil {
			return SummaryView{}, err
		}
	}
	if set.Enabled {
		loc, err := time.LoadLocation(set.TimeZone)
		if err != nil {
			return SummaryView{}, err
		}
		next := NextRun(s.d.Now(), time.Weekday(set.Weekday), set.Hour, loc)
		v.NextRun = &next
	}
	return v, nil
}

// SetAdmin checks and saves the settings.
func (s *Service) SetAdmin(ctx context.Context, in SummarySettings) (SummaryView, error) {
	if _, err := time.LoadLocation(in.TimeZone); err != nil || in.TimeZone == "" || strings.EqualFold(in.TimeZone, "local") {
		return SummaryView{}, errBadZone
	}
	if in.Weekday < 0 || in.Weekday > 6 || in.Hour < 0 || in.Hour > 23 {
		return SummaryView{}, fault.New(400, "bad_time", "The day is 0 to 6 and the hour 0 to 23")
	}
	addrs := []string{}
	for _, a := range in.Addresses {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		p, err := mail.ParseAddress(a)
		if err != nil || p.Name != "" || strings.ContainsAny(a, "\r\n") {
			return SummaryView{}, fault.New(400, "bad_address", fmt.Sprintf("Not an email address: %q", a))
		}
		if !slices.Contains(addrs, strings.ToLower(p.Address)) {
			addrs = append(addrs, strings.ToLower(p.Address))
		}
	}
	if len(addrs) > 20 {
		return SummaryView{}, fault.New(400, "too_many", "At most 20 addresses")
	}
	switch in.SendTo {
	case SendToAdmins:
	case SendToAddresses:
		if len(addrs) == 0 {
			return SummaryView{}, errNoAddresses
		}
	default:
		return SummaryView{}, fault.New(400, "bad_send_to", "Send to admins or addresses")
	}
	if _, err := store.New(s.d.Pool).SetDigestSettings(ctx, store.SetDigestSettingsParams{Enabled: in.Enabled, Weekday: int32(in.Weekday),
		Hour: int32(in.Hour), TimeZone: in.TimeZone, SendTo: in.SendTo, Addresses: addrs}); err != nil {
		return SummaryView{}, err
	}
	return s.Admin(ctx)
}

// recipients is who gets the summary under set.
func (s *Service) recipients(ctx context.Context, set SummarySettings) ([]string, error) {
	if set.SendTo == SendToAddresses {
		return set.Addresses, nil
	}
	return store.New(s.d.Pool).DigestAdminEmails(ctx)
}

// ------------------------------------------------------------- schedule --

// NextRun is the first time strictly after now that falls on weekday at
// hour:00 in loc. Days are stepped in loc, so a change of daylight saving
// time keeps the hour.
func NextRun(now time.Time, weekday time.Weekday, hour int, loc *time.Location) time.Time {
	l := now.In(loc)
	for i := 0; i <= 7; i++ {
		d := time.Date(l.Year(), l.Month(), l.Day()+i, hour, 0, 0, 0, loc)
		if d.Weekday() == weekday && d.After(now) {
			return d
		}
	}
	// Not reached: within eight days the weekday comes round.
	return time.Date(l.Year(), l.Month(), l.Day()+7, hour, 0, 0, 0, loc)
}

// lastRun is the latest scheduled time at or before now.
func lastRun(now time.Time, weekday time.Weekday, hour int, loc *time.Location) time.Time {
	l := now.In(loc)
	for i := 0; i <= 7; i++ {
		d := time.Date(l.Year(), l.Month(), l.Day()-i, hour, 0, 0, 0, loc)
		if d.Weekday() == weekday && !d.After(now) {
			return d
		}
	}
	return time.Date(l.Year(), l.Month(), l.Day()-7, hour, 0, 0, 0, loc)
}

// SendIfDue sends the summary when its time has come (within catchUp
// after it) and it was not sent for that time yet. The hourly job calls
// it; an error is retried by the job runner.
func (s *Service) SendIfDue(ctx context.Context) error {
	r, err := s.row(ctx)
	if err != nil {
		return err
	}
	set := settingsOf(r)
	if !set.Enabled || s.d.Mailer == nil || !s.d.Mailer.Enabled() {
		return nil
	}
	loc, err := time.LoadLocation(set.TimeZone)
	if err != nil {
		return jobs.Permanent(err)
	}
	now := s.d.Now()
	slot := lastRun(now, time.Weekday(set.Weekday), set.Hour, loc)
	if now.Sub(slot) > catchUp || (r.LastSentFor != nil && !r.LastSentFor.Before(slot)) {
		return nil
	}
	to, err := s.recipients(ctx, set)
	if err != nil {
		return err
	}
	if len(to) == 0 {
		s.d.Log.WarnContext(ctx, "digest: no admin has an email address; the weekly summary was not sent")
		return store.New(s.d.Pool).DigestMarkSent(ctx, &slot)
	}
	// Today's figures, so next week's change starts from here as well.
	if err := stats.RecordDay(ctx, s.d.Pool, now); err != nil {
		return err
	}
	rep, err := s.Build(ctx, slot.Add(-7*24*time.Hour), slot, loc, false)
	if err != nil {
		return err
	}
	if err := s.send(ctx, rep, to); err != nil {
		return err
	}
	return store.New(s.d.Pool).DigestMarkSent(ctx, &slot)
}

// Preview builds the summary of the seven days up to now and sends it to
// one address at once, marked as a preview; it changes nothing else.
func (s *Service) Preview(ctx context.Context, to string) error {
	if s.d.Mailer == nil || !s.d.Mailer.Enabled() {
		return ErrNoMail
	}
	if to == "" {
		return ErrNoAddress
	}
	r, err := s.row(ctx)
	if err != nil {
		return err
	}
	loc, err := time.LoadLocation(r.TimeZone)
	if err != nil {
		return err
	}
	now := s.d.Now()
	rep, err := s.Build(ctx, now.Add(-7*24*time.Hour), now, loc, true)
	if err != nil {
		return err
	}
	return s.send(ctx, rep, []string{to})
}

// send mails rep to each address on its own (no address sees another).
// It fails only when nobody got it, so a retry does not mail twice those
// who did; a partial failure is logged.
func (s *Service) send(ctx context.Context, rep *Report, to []string) error {
	msg, err := Render(rep)
	if err != nil {
		return err
	}
	var failed []string
	var last error
	for _, addr := range to {
		m := msg
		m.To = addr
		if err := s.d.Mailer.Send(ctx, m); err != nil {
			failed = append(failed, addr)
			// An address refused for good ends the job only when no
			// other could still get it.
			if last == nil || hmail.IsRefused(last) {
				last = err
			}
		}
	}
	switch {
	case len(failed) == len(to):
		return fmt.Errorf("digest: not sent: %w", last)
	case len(failed) > 0:
		s.d.Log.ErrorContext(ctx, "digest: the weekly summary did not reach every recipient", "failed", len(failed), "err", last)
	}
	return nil
}
