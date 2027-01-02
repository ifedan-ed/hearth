package conferences

import (
	"context"
	"errors"
	"log/slog"

	api "hearth/internal/conferenceapi"
	"hearth/internal/db/store"
)

// Notifier puts a notice under an organiser's bell (in the server,
// notifications.Service.Notify followed by its announce). It is called
// after the command's state is written, never inside a provider request
// or a transaction.
type Notifier func(ctx context.Context, ownerID int64, subject, link string) error

// accountsLink is where an organiser reconnects or replaces the account.
const accountsLink = "/settings/meetings"

// errExhausted stands for a create that crashed or timed out too often
// to know whether the provider made the meeting; errExpired for a link
// that stayed expired through every retry before it was ever sent.
var (
	errExhausted = errors.New("meeting request retried too often")
	errExpired   = errors.New("meeting link expired before the meeting was set up")
)

// failure is why a command ended without a guest link. A nil cause is
// a superseded or removed meeting, which nobody needs to hear about.
type failure struct {
	cause error
	title string
}

// SetNotices makes a permanent failure visible: logged with its cause and
// told to the organiser, so a booking confirmed to a guest does not stay
// without its meeting unnoticed. Set once at start, before Work.
func (s *Service) SetNotices(log *slog.Logger, notify Notifier) {
	s.log, s.notify = log, notify
}

// reportFailure logs and tells the organiser when a live meeting's
// command left it Failed or Uncertain (done: the row as written), once per
// command: the row then waits for an edit, which starts a new one.
// Retirements, retries still due, revisions superseded during the request
// and retries given up all follow the written state. The log carries the
// provider's fixed error, never a join URL, remote ID or token.
func (s *Service) reportFailure(ctx context.Context, job store.ConferenceOccurrence, done store.ConferenceCompleteRow, f failure) {
	if done.Retired || f.cause == nil || (done.State != string(Failed) && done.State != string(Uncertain)) {
		return
	}
	if s.log != nil {
		s.log.WarnContext(ctx, "conferences: meeting not created", "meeting", job.MeetingID,
			"owner", job.OwnerID, "provider", job.Provider, "result", done.State, "attempts", job.Attempts, "err", f.cause)
	}
	if s.notify == nil {
		return
	}
	if err := s.notify(ctx, job.OwnerID, failureSubject(api.Provider(job.Provider), f, done.State), accountsLink); err != nil && s.log != nil {
		s.log.WarnContext(ctx, "conferences: organiser not told", "meeting", job.MeetingID, "err", err)
	}
}

// failureSubject is the notice's one line: which service, which meeting,
// and what to do about it.
func failureSubject(p api.Provider, f failure, result string) string {
	what := "a meeting"
	if f.title != "" {
		what = "“" + truncate(f.title, 120) + "”"
	}
	if result == string(Uncertain) {
		return providerName(p) + " may not have set up the meeting for " + what + ". Check it in " + providerName(p) + " and in Settings, Meeting accounts."
	}
	return providerName(p) + " could not set up the meeting for " + what + ". Check the account in Settings, Meeting accounts."
}

// providerName is the service's name as people know it.
func providerName(p api.Provider) string {
	switch p {
	case api.GoogleMeet:
		return "Google Meet"
	case api.Zoom:
		return "Zoom"
	case api.Teams:
		return "Microsoft Teams"
	case api.Webex:
		return "Webex"
	}
	return "The meeting service"
}

// truncate shortens s to at most n runes.
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
