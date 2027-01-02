package mailadmin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/audit"
	"hearth/internal/db/store"
	"hearth/internal/jobs"
	hmail "hearth/internal/mail"
	"hearth/internal/mailprov"
	"hearth/internal/notifications"
)

// The alarm for when mail stops (Administration, Mailboxes, Mail flow).
// Every minute Hearth asks the mail server how it is: whether it answers,
// what has waited too long in its queue, whether its certificate is about
// to end and whether its storage works. Trouble is told to every
// administrator, under the bell and by mail through Hearth's own outgoing
// mail (not Hearth Mail's), once when it begins and once when it is over:
// a trouble must last a little before it is told, and be gone a little
// before it is over, so a restart is no alarm and a wavering server no
// stream of them.

// MailAlarm is the alarm's switch and what is wrong now.
type MailAlarm struct {
	Enabled bool `json:"enabled"`
	// Mails: Hearth can send mail of its own; without it the alarm is
	// under the bell only.
	Mails    bool          `json:"mails"`
	Troubles []MailTrouble `json:"troubles"`
}

// MailTrouble is one thing wrong with the mail server.
type MailTrouble struct {
	Kind  string    `json:"kind" enum:"down,waiting,queue,certificate,store"`
	Text  string    `json:"text"`
	Since time.Time `json:"since"`
}

// The kinds of trouble. They end when the watch no longer sees them.
const (
	troubleDown        = "down"
	troubleWaiting     = "waiting"
	troubleQueue       = "queue"
	troubleCertificate = "certificate"
	troubleStore       = "store"
)

// troubleKinds: how long a trouble lasts before it is told and stays
// away before it is over, and the words for its end.
var troubleKinds = map[string]struct {
	begins, ends time.Duration
	over         string
}{
	troubleDown:        {4 * time.Minute, 2 * time.Minute, "Hearth Mail answers again"},
	troubleWaiting:     {0, 10 * time.Minute, "No mail is waiting too long any more"},
	troubleQueue:       {10 * time.Minute, 10 * time.Minute, "The number of messages waiting is back to normal"},
	troubleCertificate: {0, 0, "Hearth Mail's certificate is renewed"},
	troubleStore:       {4 * time.Minute, 10 * time.Minute, "Hearth Mail's storage works again"},
}

const (
	kindAlarm = "mail.alarm"
	// tooLong is how long a message may wait before it is trouble. A
	// server that asks to try again later takes the mail within the hour.
	tooLong = 2 * time.Hour
	// triesTooMany keeps out a message meant to go out later that had its
	// first tries only now: two hours of trying are more tries than this.
	triesTooMany = 4
	// manyWaiting is the least number of waiting messages that is trouble,
	// when it is also manyTimes what is usual here.
	manyWaiting = 50
	manyTimes   = 5
	// storeErrors is how many errors of its storage in one hour are
	// trouble: a lost connection now and then is not.
	storeErrors = 10
)

// alarmState is what the watch keeps between two looks.
type alarmState struct {
	Seen map[string]seen `json:"seen,omitempty"`
	// Usual is how many messages wait on an ordinary day.
	Usual float64 `json:"usual,omitempty"`
}

// seen is one trouble: since when, in what words, whether the
// administrators know, and since when it has been gone.
type seen struct {
	Since time.Time  `json:"since"`
	Text  string     `json:"text"`
	Told  bool       `json:"told,omitempty"`
	Gone  *time.Time `json:"gone,omitempty"`
}

// news is one thing to tell the administrators.
type news struct {
	text string
	over bool
}

// next is the state after a look at now that found these troubles (kind
// to words), and what to tell. blind: the server did not answer, so
// nothing is known about the other kinds, which stay as they were.
func (st alarmState) next(now time.Time, found map[string]string, blind bool) (alarmState, []news) {
	out := alarmState{Seen: map[string]seen{}, Usual: st.Usual}
	tell := []news{}
	for kind, rule := range troubleKinds {
		was, known := st.Seen[kind]
		text, here := found[kind]
		switch {
		case here:
			if !known {
				was = seen{Since: now}
			}
			was.Gone = nil
			// Told once: the words may change while it lasts (three
			// messages, then five), the message is not sent again.
			was.Text = text
			if !was.Told && now.Sub(was.Since) >= rule.begins {
				was.Told = true
				tell = append(tell, news{text: text})
			}
			out.Seen[kind] = was
		case !known:
		case blind && kind != troubleDown:
			out.Seen[kind] = was
		case was.Told:
			if was.Gone == nil {
				was.Gone = &now
			}
			if now.Sub(*was.Gone) >= rule.ends {
				tell = append(tell, news{text: rule.over, over: true})
				continue
			}
			out.Seen[kind] = was
		}
	}
	slices.SortFunc(tell, func(a, b news) int { return strings.Compare(a.text, b.text) })
	return out, tell
}

// RegisterJobs gives the scheduler the watch over the mail server.
func (s *Service) RegisterJobs(r *jobs.Runner) {
	if s.d.Client == nil {
		return
	}
	r.Register(jobs.Kind{Name: kindAlarm, Every: time.Minute, Timeout: 50 * time.Second, MaxAttempts: 1, Handler: func(ctx context.Context, _ json.RawMessage) error {
		return s.Watch(ctx, time.Now())
	}})
}

// alarm reads the switch and what was last seen; on, and nothing, before
// the first look.
func (s *Service) alarm(ctx context.Context) (bool, alarmState, error) {
	var st alarmState
	row, err := store.New(s.d.Pool).MailAlarm(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, st, nil
	}
	if err != nil {
		return false, st, err
	}
	return row.Enabled, st, json.Unmarshal(row.State, &st)
}

// Alarm is the switch and what the watch sees wrong.
func (s *Service) Alarm(ctx context.Context) (MailAlarm, error) {
	if _, err := s.client(); err != nil {
		return MailAlarm{}, err
	}
	on, st, err := s.alarm(ctx)
	if err != nil {
		return MailAlarm{}, err
	}
	out := MailAlarm{Enabled: on, Mails: s.d.Mailer != nil && s.d.Mailer.Enabled(), Troubles: []MailTrouble{}}
	for kind, t := range st.Seen {
		if t.Told && t.Gone == nil {
			out.Troubles = append(out.Troubles, MailTrouble{Kind: kind, Text: t.Text, Since: t.Since})
		}
	}
	slices.SortFunc(out.Troubles, func(a, b MailTrouble) int { return a.Since.Compare(b.Since) })
	return out, nil
}

// SetAlarm switches the alarm on or off for every administrator.
func (s *Service) SetAlarm(ctx context.Context, actor audit.Actor, on bool) error {
	if _, err := s.client(); err != nil {
		return err
	}
	if err := store.New(s.d.Pool).SetMailAlarm(ctx, on); err != nil {
		return err
	}
	return s.record(ctx, actor, "alarm.set", "alarm", map[string]any{"enabled": on})
}

// Watch is one look at the mail server at now: what it finds is compared
// with what was seen before, kept, and told when it is news.
func (s *Service) Watch(ctx context.Context, now time.Time) error {
	on, st, err := s.alarm(ctx)
	if err != nil || !on {
		return err
	}
	found, waiting, blind := s.troubles(ctx, now, st.Usual)
	next, tell := st.next(now, found, blind)
	if !blind {
		next.Usual = usual(st.Usual, waiting)
	}
	before, err := json.Marshal(st)
	if err != nil {
		return err
	}
	after, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if !bytes.Equal(before, after) {
		// Kept before anything is told: told twice is worse than a
		// message lost to a server that stops right here.
		if err := store.New(s.d.Pool).KeepMailAlarm(ctx, after); err != nil {
			return err
		}
	}
	for _, n := range tell {
		s.tell(ctx, n)
	}
	return nil
}

// usual moves the ordinary number of waiting messages a little towards
// the number now, at a look a minute most of the way in a day; to one
// decimal, so a quiet server's stays the same.
func usual(was float64, now int) float64 {
	return math.Round((was+(float64(now)-was)/500)*10) / 10
}

// troubles are what is wrong with the server now, by kind, in the words
// the administrators read; how many messages wait; and whether the server
// did not answer.
func (s *Service) troubles(ctx context.Context, now time.Time, usual float64) (map[string]string, int, bool) {
	c := s.d.Client
	found := map[string]string{}
	down := func(err error) bool {
		if errors.Is(err, mailprov.ErrUnavailable) {
			if found[troubleStore] == "" {
				found[troubleDown] = "Hearth Mail does not answer: no mail comes in or goes out"
			}
			return true
		}
		if err != nil {
			s.d.Log.WarnContext(ctx, "mailadmin: the watch could not ask", "err", err)
		}
		return false
	}
	why, err := c.NotReady(ctx)
	if why != "" {
		found[troubleStore] = "Hearth Mail cannot work: " + strings.ToLower(why[:1]) + why[1:]
	}
	if down(err) {
		return found, 0, true
	}
	// The first of a long queue is enough: its length is a trouble of its
	// own.
	list, total, err := queue(ctx, c, waitingShown)
	if down(err) {
		return found, 0, true
	}
	late := 0
	for _, m := range list {
		if m.late(now) {
			late++
		}
	}
	switch {
	case late == 1:
		found[troubleWaiting] = "A message has waited more than 2 hours to go out"
	case late > 1:
		found[troubleWaiting] = fmt.Sprintf("%d messages have waited more than 2 hours to go out", late)
	}
	if total >= manyWaiting && float64(total) >= manyTimes*usual {
		found[troubleQueue] = fmt.Sprintf("%d messages are waiting to go out, far more than usual", total)
	}
	if text, err := s.certTrouble(ctx, c, now); down(err) {
		return found, total, true
	} else if text != "" {
		found[troubleCertificate] = text
	}
	if n, err := storageErrors(ctx, c, now); down(err) {
		return found, total, true
	} else if n >= storeErrors && found[troubleStore] == "" {
		found[troubleStore] = fmt.Sprintf("Hearth Mail's storage reports errors: %d in the last hour. Is its disk full?", n)
	}
	return found, total, false
}

// late says whether a person's message has waited too long at now. The
// server's own reports and bounces wait for servers that never wanted
// them, and are nobody's trouble.
func (m WaitingMessage) late(now time.Time) bool {
	return !m.automatic && now.Sub(m.Since) >= tooLong && slices.ContainsFunc(m.Recipients, func(r WaitingRecipient) bool {
		return r.State == "waiting" && r.Tries >= triesTooMany
	})
}

// certTrouble is the certificate of the server's own name being about to
// end, in words; "" when it is not, or when the server holds none (its
// certificate is then somebody else's to renew).
func (s *Service) certTrouble(ctx context.Context, c *mailprov.Client, now time.Time) (string, error) {
	var r struct {
		List []struct {
			Name string `json:"defaultHostname"`
		}
	}
	if err := c.Call(ctx, "x:SystemSettings/get", map[string]any{"ids": []string{"singleton"}, "properties": []string{"defaultHostname"}}, &r); err != nil {
		return "", err
	}
	if len(r.List) != 1 {
		return "", nil
	}
	certs, err := certificates(ctx, c)
	if err != nil {
		return "", err
	}
	until, held := certUntil(certs, strings.ToLower(r.List[0].Name))
	switch {
	case !held || until.After(now.Add(certSoon)):
		return "", nil
	case until.Before(now):
		return "Hearth Mail's certificate for " + r.List[0].Name + " has ended: others may refuse to connect", nil
	}
	return "Hearth Mail's certificate for " + r.List[0].Name + " ends on " + until.Format("2 January 2006") + " and was not renewed", nil
}

// storageErrors is how many errors of its storage the server counted in
// its last hourly sample.
func storageErrors(ctx context.Context, c *mailprov.Client, now time.Time) (int64, error) {
	r, err := c.Batch(ctx,
		mailprov.Invocation{Method: "x:Metric/query", ID: "q", Args: map[string]any{"limit": 100, "filter": map[string]any{
			"metric":                        []string{"store.postgresql-error", "store.filesystem-error", "store.s3-error", "store.data-corruption"},
			"timestampIsGreaterThanOrEqual": now.Add(-65 * time.Minute).UTC().Format(time.RFC3339)}}},
		mailprov.Invocation{Method: "x:Metric/get", ID: "g", Args: map[string]any{
			"#ids": map[string]any{"resultOf": "q", "name": "x:Metric/query", "path": "/ids"}}},
	)
	if err != nil {
		return 0, err
	}
	var g struct {
		List []struct {
			Count int64 `json:"count"`
		}
	}
	if err := json.Unmarshal(r["g"], &g); err != nil {
		return 0, err
	}
	n := int64(0)
	for _, m := range g.List {
		n += m.Count
	}
	return n, nil
}

// alarmLink is where a notification leads.
const alarmLink = "/admin/mailboxes?tab=flow"

// tell puts one piece of news under every administrator's bell and in
// their mail.
func (s *Service) tell(ctx context.Context, n news) {
	q := store.New(s.d.Pool)
	if s.d.Notes != nil {
		ids, err := q.ActiveAdminIDs(ctx)
		if err != nil {
			s.d.Log.ErrorContext(ctx, "mailadmin: admins not found to tell", "err", err)
		}
		for _, id := range ids {
			announce, err := s.d.Notes.Notify(ctx, nil, id, notifications.KindServer, n.text, alarmLink)
			if err != nil {
				s.d.Log.ErrorContext(ctx, "mailadmin: admin not notified", "user", id, "err", err)
				continue
			}
			announce()
		}
	}
	if s.d.Mailer == nil || !s.d.Mailer.Enabled() {
		return
	}
	to, err := q.DigestAdminEmails(ctx)
	if err != nil {
		s.d.Log.ErrorContext(ctx, "mailadmin: admins not found to mail", "err", err)
		return
	}
	// All at once: with a slow outgoing server the first two would take the
	// whole time this look has.
	var wg sync.WaitGroup
	for _, addr := range to {
		wg.Go(func() {
			if err := s.d.Mailer.Send(ctx, hmail.MailAlarm(addr, n.text, s.d.Origin, n.over)); err != nil {
				s.d.Log.ErrorContext(ctx, "mailadmin: admin not mailed", "to", addr, "err", err)
			}
		})
	}
	wg.Wait()
}
