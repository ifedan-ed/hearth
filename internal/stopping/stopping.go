// Package stopping is the one description of what a Hearth process waits
// for after SIGTERM (cmd/hearth serve), in the order it waits, and for
// which role. serve waits through Wait, so it cannot wait for anything
// this package does not name; whatever stops the process (Compose's
// stop_grace_period in deploy/docker-compose.yml, the Helm chart's
// terminationGracePeriodSeconds) is checked against Budget, never
// against a number copied by hand. A stop timeout shorter than Budget
// kills the process during its own shutdown: uploads Hearth was still
// willing to finish are cut, and the last flushes are lost.
//
// The order after SIGTERM: readiness off and event streams ended (at
// once), then up to SHUTDOWN_SECONDS for requests in flight (the HTTP
// grace, which the internal listener shares), then each step below one
// after another. Each bound is an upper limit: an idle process passes
// all of them in well under a second.
//
// The same table is written to budget.json beside this file (kept
// current by TestBudgetFileCurrent) and printed by `hearth stop-budget
// --json`, so tools outside Go (scripts/ci/chart-check.py) read the
// numbers instead of parsing code.
//
// A bound elsewhere that runs beside these steps must stay within them:
// a connection's linger after Shutdown (internal/linger's connLinger,
// 20 s) is covered only while it is no longer than ShortestAfterGrace
// (26 s, jobs).
package stopping

import (
	"context"
	"log/slog"
	"time"

	"hearth/internal/config"
	"hearth/internal/jobs"
)

// StepID names one step; the order of the constants is the order of the
// waits.
type StepID int

// The steps, in the order serve waits for them.
const (
	// MailSignOut: the mail followers end their IDLE and sign out (web).
	MailSignOut StepID = iota
	// JobsReleased: running jobs get their grace, then are released to
	// the next runner (jobs).
	JobsReleased
	// StatsFlush, SignalsFlush, ReadsFlush: the last flushes of the
	// request statistics, the search's signals and the reads' audit
	// (every role).
	StatsFlush
	SignalsFlush
	ReadsFlush
	stepCount
)

// Step is one wait after the HTTP grace.
type Step struct {
	ID   StepID
	Name string
	// Bound is the longest the step is waited for.
	Bound time.Duration
	// Web, Jobs: which halves wait for it (role "all" waits for both).
	Web, Jobs bool
	// Late is logged when the bound runs out ("" logs nothing).
	Late string
}

// Steps is the table, in order.
var Steps = [stepCount]Step{
	// An IMAP LOGOUT waits at most 5 s (internal/imapjmap).
	{ID: MailSignOut, Name: "mail sign-out", Bound: 10 * time.Second, Web: true,
		Late: "mail followers still signing out at shutdown"},
	// jobs.DefaultGrace plus the release itself.
	{ID: JobsReleased, Name: "jobs released", Bound: jobs.DefaultGrace + 3*time.Second, Jobs: true,
		Late: "jobs still running at shutdown; their leases run out within a minute"},
	// Each flush is bounded to 5 s by its own package.
	{ID: StatsFlush, Name: "statistics flush", Bound: 6 * time.Second, Web: true, Jobs: true},
	{ID: SignalsFlush, Name: "signals flush", Bound: 6 * time.Second, Web: true, Jobs: true},
	{ID: ReadsFlush, Name: "reads flush", Bound: 6 * time.Second, Web: true, Jobs: true},
}

// waits reports whether role waits for s.
func (s Step) waits(role config.Role) bool {
	return (s.Web && role.Web()) || (s.Jobs && role.Jobs())
}

// AfterGrace is the longest role's stop takes once the HTTP grace is
// over: web 28 s, jobs 26 s, all 36 s.
func AfterGrace(role config.Role) time.Duration {
	var d time.Duration
	for _, s := range Steps {
		if s.waits(role) {
			d += s.Bound
		}
	}
	return d
}

// Budget is the longest role's stop takes with the HTTP grace given. A
// stop timeout must be longer, by a margin for closing the connections
// and the process's exit.
func Budget(role config.Role, grace time.Duration) time.Duration {
	return grace + AfterGrace(role)
}

// Roles are the roles a deployment can run, for the tables printed.
var Roles = []config.Role{config.RoleWeb, config.RoleJobs, config.RoleAll}

// ShortestAfterGrace is the shortest AfterGrace of any role: the longest
// that anything running beside the steps after Shutdown may take.
func ShortestAfterGrace() time.Duration {
	d := AfterGrace(Roles[0])
	for _, r := range Roles[1:] {
		d = min(d, AfterGrace(r))
	}
	return d
}

// Done holds, for each step, the channel closed when it is over. A step
// the role does not wait for may be left nil.
type Done [stepCount]<-chan struct{}

// Wait waits for role's steps in order, each up to its bound, and logs
// those that ran out.
func Wait(ctx context.Context, log *slog.Logger, role config.Role, done Done) {
	for _, s := range Steps {
		if !s.waits(role) {
			continue
		}
		t := time.NewTimer(s.Bound)
		select {
		case <-done[s.ID]:
		case <-t.C:
			if s.Late != "" {
				log.WarnContext(ctx, s.Late)
			}
		}
		t.Stop()
	}
}
