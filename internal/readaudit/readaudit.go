// Package readaudit is the organisation's audit of reads (docs/plans/
// organisations.md, O6): who opened or downloaded which file, which
// message they opened through Hearth, which contact or event they looked
// at, for the people a security policy with "Audit reads" covers. Off by
// default: it is personal data about staff.
//
// A read is noted in memory only (Note: no statement, no wait, never a
// failure on the request's path) and the gathered reads are written every
// few seconds in one statement (Flush), which keeps only the reads of
// people a policy covers, so the policy is judged once per batch in SQL
// and never per read. While no policy audits reads nothing is gathered at
// all (the switch is read again at every flush after a policy change).
//
// The same package keeps how long audit entries are kept (the log's and
// the reads'), prunes what is older in a timed job and records that it
// did, exports both as CSV or JSON Lines, a page at a time, and runs the
// log's hash chain (internal/audit chain.go): the sealing job, a seal
// before every export and prune, and the admins' Verify.
package readaudit

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
)

// Kinds of things read, and what was done.
const (
	KindFile    = "file"
	KindMail    = "mail"
	KindContact = "contact"
	KindEvent   = "event"

	Opened     = "opened"
	Downloaded = "downloaded"
)

// flushEvery is how often gathered reads are written; maxPending bounds
// memory between flushes (a sync client downloading a whole tree).
const (
	flushEvery = 2 * time.Second
	maxPending = 50_000
	kindPrune  = "audit.prune"
	kindSeal   = "audit.seal"
)

// key is one read as gathered: the same read twice between flushes (a
// viewer asking for a file in ranges) is kept once, at its first time.
type key struct {
	user                 int64
	kind, target, action string
}

type read struct {
	at       time.Time
	name, ip string
}

// Service gathers, writes, lists, exports and prunes.
type Service struct {
	pool  *pgxpool.Pool
	chain *audit.Chain
	q     *store.Queries
	log   *slog.Logger
	// version is the policy version (the sessions' one): the switch is
	// read again after it changes. nil: at every flush.
	version func(ctx context.Context) (int64, error)
	now     func() time.Time

	on atomic.Bool
	// everyone: every member's reads are kept, whatever the policies say
	// (Everyone).
	everyone bool
	// swMu guards seenV and primed (Run's ticker and Refresh).
	swMu   sync.Mutex
	seenV  int64
	primed bool

	mu      sync.Mutex
	pending map[key]read
}

// New makes the Service; version is the policy version.
func New(pool *pgxpool.Pool, log *slog.Logger, version func(ctx context.Context) (int64, error)) *Service {
	return &Service{pool: pool, chain: audit.NewChain(pool, log), q: store.New(pool), log: log, version: version, now: time.Now, pending: map[key]read{}}
}

// Note records that userID did action to a thing (its kind, its id there,
// the name the reader saw). Memory only; dropped while no policy audits
// reads. The address comes from the request's origin.
func (s *Service) Note(ctx context.Context, userID int64, kind, target, name, action string) {
	if s == nil || userID == 0 || target == "" || !s.on.Load() {
		return
	}
	k := key{userID, kind, trim(target, len(target)), action}
	s.mu.Lock()
	if _, have := s.pending[k]; !have && len(s.pending) < maxPending {
		s.pending[k] = read{at: s.now(), name: trim(name, 500), ip: audit.OriginOf(ctx).IP}
	}
	s.mu.Unlock()
}

// File is Note for a file by its id.
func (s *Service) File(ctx context.Context, userID, fileID int64, name, action string) {
	if fileID != 0 {
		s.Note(ctx, userID, KindFile, strconv.FormatInt(fileID, 10), name, action)
	}
}

// trim is s as the log takes it: at most n bytes, without what Postgres
// refuses in a text (a letter cut in two, a NUL), which would fail the one
// statement that holds everybody's reads.
func trim(s string, n int) string {
	if len(s) > n {
		s = s[:n]
	}
	return strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", "")
}

// Run reads the switch, then flushes every few seconds until ctx ends,
// and once more.
func (s *Service) Run(ctx context.Context) {
	if s == nil {
		return
	}
	s.refresh(ctx)
	t := time.NewTicker(flushEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			s.Flush(last)
			cancel()
			return
		case <-t.C:
			s.Flush(ctx)
			s.refresh(ctx)
		}
	}
}

// Everyone keeps the reads of every member from now on, whatever the
// policies say: a copy for looking back (docs/look-back.md) says who
// looked at what in it. Called before Run.
func (s *Service) Everyone() {
	s.everyone = true
	s.on.Store(true)
}

// refresh reads whether any policy audits reads, when the policy version
// moved (or always without one).
func (s *Service) refresh(ctx context.Context) {
	if s.everyone {
		return
	}
	s.swMu.Lock()
	defer s.swMu.Unlock()
	if s.version != nil {
		v, err := s.version(ctx)
		if err != nil {
			return
		}
		if s.primed && v == s.seenV {
			return
		}
		s.seenV, s.primed = v, true
	}
	on, err := s.q.AuditReadsOn(ctx)
	if err != nil {
		s.log.WarnContext(ctx, "readaudit: switch not read", "err", err)
		return
	}
	s.on.Store(on)
}

// Refresh reads the switch now (tests; a saved policy reaches the
// recorder within a flush otherwise).
func (s *Service) Refresh(ctx context.Context) {
	s.swMu.Lock()
	s.primed = false
	s.swMu.Unlock()
	s.refresh(ctx)
}

// Flush writes what gathered, in one statement; only the reads of people
// a policy covers are kept. A failed write is logged and its reads lost.
func (s *Service) Flush(ctx context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	batch := s.pending
	s.pending = map[key]read{}
	s.mu.Unlock()
	if len(batch) == 0 {
		return
	}
	p := store.AddReadsParams{Everyone: s.everyone}
	for k, r := range batch {
		p.Ats, p.Users, p.Kinds, p.Targets = append(p.Ats, r.at), append(p.Users, k.user), append(p.Kinds, k.kind), append(p.Targets, k.target)
		p.Names, p.Actions, p.Ips = append(p.Names, r.name), append(p.Actions, k.action), append(p.Ips, r.ip)
	}
	if err := s.q.AddReads(ctx, p); err != nil {
		s.log.WarnContext(ctx, "readaudit: reads not written", "count", len(batch), "err", err)
	}
}

// Read is one read as the admin screen and exports show it.
type Read struct {
	ID         int64     `json:"id"`
	At         time.Time `json:"at"`
	UserID     int64     `json:"userId"`
	Username   string    `json:"username"`
	Kind       string    `json:"kind"`
	Target     string    `json:"target"`
	TargetName string    `json:"targetName"`
	Action     string    `json:"action"`
	IP         string    `json:"ip"`
}

func readOf(r store.AuditRead) Read {
	return Read{ID: r.ID, At: r.At, UserID: r.UserID, Username: r.Username, Kind: r.Kind, Target: r.Target,
		TargetName: r.TargetName, Action: r.Action, IP: r.Ip}
}

// Query is which reads to list: those before an id (0: from the newest),
// or a page of them (Offset); of one person (by username), of one kind and
// with Words in who, what or from where, when given.
type Query struct {
	Before                int64
	Username, Kind, Words string
	Offset, Limit         int
}

// List is reads newest first, and how many there are in all.
func (s *Service) List(ctx context.Context, in Query) ([]Read, int64, error) {
	words := strings.TrimSpace(in.Words)
	rows, err := s.q.ListReads(ctx, store.ListReadsParams{Before: in.Before, Username: in.Username, Kind: in.Kind, Words: words, Off: int32(in.Offset), Lim: int32(in.Limit)})
	if err != nil {
		return nil, 0, err
	}
	total, err := s.q.CountReads(ctx, store.CountReadsParams{Username: in.Username, Kind: in.Kind, Words: words})
	out := make([]Read, len(rows))
	for i, r := range rows {
		out[i] = readOf(r)
	}
	return out, total, err
}

// KeepDays is how long audit entries are kept; 0 for always.
func (s *Service) KeepDays(ctx context.Context) (int, error) {
	n, err := s.q.AuditKeepDays(ctx)
	return int(n), err
}

// SetKeepDays sets how long audit entries are kept (0: always), audited.
func (s *Service) SetKeepDays(ctx context.Context, actor audit.Actor, days int) error {
	if days < 0 || days > 36500 {
		return fault.Invalid("keep_days", "Use 1 to 36500 days, or 0 to keep them")
	}
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		before, err := q.AuditKeepDays(ctx)
		if err != nil {
			return err
		}
		if err := q.SetAuditKeepDays(ctx, int32(days)); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.AuditKeepChanged, audit.Target{Type: "audit", Name: "Keep entries"},
			map[string]any{"before": before, "after": days})
	})
}

// RegisterJobs adds the hourly prune and the seal every minute.
func (s *Service) RegisterJobs(r *jobs.Runner) {
	r.Register(jobs.Kind{Name: kindPrune, Every: time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		_, _, err := s.Prune(ctx)
		return err
	}})
	r.Register(jobs.Kind{Name: kindSeal, Every: time.Minute, Forget: true, Handler: func(ctx context.Context, _ json.RawMessage) error {
		_, err := s.chain.Seal(ctx)
		return err
	}})
}

// Chain is the log's hash chain (the backup copies its anchors).
func (s *Service) Chain() *audit.Chain { return s.chain }

// Verify checks the log's hash chain and records that it did (details:
// whether it held, how many entries and faults).
func (s *Service) Verify(ctx context.Context, actor audit.Actor) (audit.ChainReport, error) {
	rep, err := s.chain.Verify(ctx)
	if err != nil {
		return rep, err
	}
	err = audit.Record(ctx, s.q, actor, audit.AuditVerified, audit.Target{Type: "audit", Name: "Hash chain"},
		map[string]any{"ok": rep.OK, "checked": rep.Checked, "faults": rep.Faults, "first": rep.First, "last": rep.Last})
	return rep, err
}

// Prune deletes the log's and the reads' entries older than the kept
// days, and records how many it deleted (an entry of its own, which the
// next prunes keep until it is old enough itself). The log is cut only at
// a day's anchor (the last one a day before the cut), so the chain left
// still starts from a known hash; the entries between that anchor and
// the cut go at a later prune.
func (s *Service) Prune(ctx context.Context) (logs, reads int64, err error) {
	days, err := s.KeepDays(ctx)
	if err != nil || days == 0 {
		return 0, 0, err
	}
	if _, err := s.chain.Seal(ctx); err != nil {
		return 0, 0, err
	}
	before := s.now().Add(-time.Duration(days) * 24 * time.Hour)
	var upto int64
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		if reads, err = q.PruneReads(ctx, before); err != nil {
			return err
		}
		if upto, err = q.AuditPruneBoundary(ctx, pgtype.Date{Time: before.UTC().Truncate(24 * time.Hour), Valid: true}); err != nil {
			return err
		}
		logs = 0
		if upto > 0 {
			if err := q.AllowLogPrune(ctx); err != nil {
				return err
			}
			if logs, err = q.PruneLog(ctx, upto); err != nil {
				return err
			}
		}
		if logs == 0 && reads == 0 {
			return nil
		}
		return audit.Record(ctx, q, audit.Actor{Name: "Hearth"}, audit.AuditPruned, audit.Target{Type: "audit", Name: "Older than " + strconv.Itoa(days) + " days"},
			map[string]any{"log": logs, "reads": reads, "before": before, "upto": upto})
	})
	return logs, reads, err
}
