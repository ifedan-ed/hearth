// Package archives is Files' compressing and extracting: a selection
// made into a zip (with a password: AES-256), an archive's contents
// listed without extracting it, and an archive (zip, tar, tar.gz,
// tar.bz2, tar.xz, RAR) extracted here or into a folder of its name,
// whole or the items chosen.
//
// The formats are internal/archive's; this package is where they meet a
// person's files. Every read and write goes through internal/files as
// the person, so rights, the quota, versions, the virus scan, the
// content index and the activity feed are what any upload gets. The work
// runs as jobs in the "archives" lane, in the jobs process: the request
// only checks what it can at once (rights, end-to-end folders, the
// password) and queues. Progress and the end go to the person's tabs on
// the event stream (ArchiveEvent); Cancel is seen at the next progress,
// and an extraction cancelled, failed or cut short by a restart takes
// away what it had made.
//
// Not allowed in end-to-end folders, either way: the server cannot read
// their files, and must not write plain files among them.
package archives

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/archive"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/jobs"
	"hearth/internal/secretbox"
)

const (
	// Lane is the jobs' lane: two at once across instances, so one
	// person's large archive never holds up the server.
	Lane = "archives"
	// RunKind runs one job; SweepKind removes ended ones after a day.
	RunKind   = "archives.run"
	SweepKind = "archives.sweep"
	// ArchiveEvent carries an ArchiveJob to its owner's tabs.
	ArchiveEvent = "files.archive"

	// mostOpen is how many jobs one person may have waiting or running:
	// the lane is shared, and a dozen queued extractions of one person
	// would keep everyone else's waiting.
	mostOpen = 4
)

// progressEvery is how often a run writes its progress and looks for a
// Cancel (a variable for the tests).
var progressEvery = 500 * time.Millisecond

// Errors of this package, in a person's words.
var (
	ErrEndToEnd     = fault.Invalid("archive_e2ee", "Archives can't be made or opened in end-to-end encrypted folders: the server can't read them")
	ErrNotArchive   = fault.Invalid("not_archive", "Not an archive Files can open (zip, tar, tar.gz, tar.bz2, tar.xz, rar)")
	ErrBusy         = fault.New(429, "archive_busy", "Wait for your archives in progress to finish")
	ErrMixedFolders = fault.Invalid("archive_folders", "Choose items from one folder")
)

// Queue is what the service asks of the jobs runner (*jobs.Runner).
type Queue interface {
	EnqueueAt(ctx context.Context, kind, key string, payload any, runAt time.Time, priority int) (int64, error)
	Cancel(ctx context.Context, kind, key string) (bool, error)
}

// Publisher tells a person's tabs (*events.Hub).
type Publisher interface {
	Publish(ctx context.Context, users []int64, sessions []string, typ string, data any) error
}

// Deps are what the service is made from.
type Deps struct {
	Pool  *pgxpool.Pool
	Files *files.Service
	Jobs  Queue
	Hub   Publisher
	// Box seals a password in the job's payload with the master key.
	Box *secretbox.Box
	// Opened hears of each file a person's request reads (the archive
	// listed or extracted, the items compressed): the audit of reads.
	Opened func(ctx context.Context, userID int64, n files.Node)
	Log    *slog.Logger
}

// Service compresses and extracts.
type Service struct {
	pool   *pgxpool.Pool
	files  *files.Service
	jobs   Queue
	hub    Publisher
	box    *secretbox.Box
	opened func(ctx context.Context, userID int64, n files.Node)
	log    *slog.Logger
	// streams are the places for walking a stream format in a request.
	streams chan struct{}
}

// New makes the service.
func New(d Deps) *Service {
	opened := d.Opened
	if opened == nil {
		opened = func(context.Context, int64, files.Node) {}
	}
	return &Service{pool: d.Pool, files: d.Files, jobs: d.Jobs, hub: d.Hub, box: d.Box, opened: opened, log: d.Log,
		streams: make(chan struct{}, streamsAtOnce)}
}

// Kinds are the job kinds to register with the runner (and Lane to add).
func (s *Service) Kinds() []jobs.Kind {
	return []jobs.Kind{
		// A large archive may take long: three hours a run, its lease
		// renewed as it goes. A restart releases it and the next run
		// starts it again from nothing.
		{Name: RunKind, Lane: Lane, Timeout: 3 * time.Hour, MaxAttempts: 3, Handler: s.run,
			OnFail: func(ctx context.Context, raw json.RawMessage, err error) {
				var p payload
				if json.Unmarshal(raw, &p) == nil {
					// A last run cut short (its time was over) has no next
					// one to take away what it made.
					if row, err := store.New(s.pool).ArchiveJob(context.WithoutCancel(ctx), p.ID); err == nil {
						s.takeAway(ctx, p.user(), row.Made)
					}
					s.end(ctx, p, "failed", fault.New(500, "archive_failed", "Something went wrong; try again"))
				}
			}},
		{Name: SweepKind, Every: time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
			_, err := store.New(s.pool).SweepArchiveJobs(ctx)
			return err
		}},
	}
}

// ArchiveJob is one compress or extract as the screens show it.
type ArchiveJob struct {
	ID    int64  `json:"id"`
	Kind  string `json:"kind" enum:"compress,extract"`
	State string `json:"state" enum:"queued,running,cancelling,cancelled,done,failed"`
	// Name is the zip being made or the archive being extracted.
	Name string `json:"name"`
	// Done of Total bytes: of the files read into the zip, or of the
	// archive read; Files is the items handled so far.
	Done  int64 `json:"done"`
	Total int64 `json:"total"`
	Files int   `json:"files"`
	// Result is the path of what was made, once done.
	Result string `json:"result,omitempty"`
	// Code and Error say why it failed.
	Code  string `json:"code,omitempty"`
	Error string `json:"error,omitempty"`
}

func jobOf(r store.ArchiveJob) ArchiveJob {
	return ArchiveJob{ID: r.ID, Kind: r.Kind, State: r.State, Name: r.Name, Done: r.Done, Total: r.Total, Files: int(r.Files),
		Result: r.Result, Code: r.Code, Error: r.Error}
}

// Jobs are a person's jobs, newest first (the last day's).
func (s *Service) Jobs(ctx context.Context, u files.User) ([]ArchiveJob, error) {
	rows, err := store.New(s.pool).ArchiveJobsOf(ctx, store.ArchiveJobsOfParams{UserID: u.ID, Limit: 20})
	if err != nil {
		return nil, err
	}
	out := make([]ArchiveJob, len(rows))
	for i, r := range rows {
		out[i] = jobOf(r)
	}
	return out, nil
}

// Cancel stops one of the person's jobs: a waiting one at once, a running
// one at its next progress (what it made is taken away).
func (s *Service) Cancel(ctx context.Context, u files.User, id int64) (ArchiveJob, error) {
	q := store.New(s.pool)
	r, err := q.CancelArchiveJob(ctx, store.CancelArchiveJobParams{ID: id, UserID: u.ID})
	if db.NotFound(err) {
		r, err = q.ArchiveJob(ctx, id)
		if db.NotFound(err) || err == nil && r.UserID != u.ID {
			return ArchiveJob{}, fault.NotFound
		}
		return jobOf(r), err // ended already
	}
	if err != nil {
		return ArchiveJob{}, err
	}
	if r.State == "cancelled" {
		_, _ = s.jobs.Cancel(ctx, RunKind, jobKey(id))
	}
	s.tell(ctx, r)
	return jobOf(r), nil
}

// ------------------------------------------------------------ settings --

// ArchiveSettings are the admins' limits on one extraction.
type ArchiveSettings struct {
	MaxBytes int64 `json:"maxBytes" minimum:"1048576" maximum:"1099511627776" doc:"The most bytes one extraction makes"`
	MaxFiles int   `json:"maxFiles" minimum:"1" maximum:"10000000" doc:"The most files and folders one extraction makes"`
	MaxRatio int   `json:"maxRatio" minimum:"10" maximum:"100000" doc:"How many times an entry or archive may grow (judged past 10 MB)"`
}

// Settings are the limits in force.
func (s *Service) Settings(ctx context.Context) (ArchiveSettings, error) {
	q := store.New(s.pool)
	r, err := q.ArchiveSettings(ctx)
	if db.NotFound(err) {
		if err := q.EnsureArchiveSettings(ctx); err != nil {
			return ArchiveSettings{}, err
		}
		r, err = q.ArchiveSettings(ctx)
	}
	if err != nil {
		return ArchiveSettings{}, err
	}
	return ArchiveSettings{MaxBytes: r.MaxBytes, MaxFiles: int(r.MaxFiles), MaxRatio: int(r.MaxRatio)}, nil
}

// SetSettings stores new limits (the bounds are the API's and the
// table's).
func (s *Service) SetSettings(ctx context.Context, set ArchiveSettings) error {
	return store.New(s.pool).SetArchiveSettings(ctx, store.SetArchiveSettingsParams{
		MaxBytes: set.MaxBytes, MaxFiles: int32(set.MaxFiles), MaxRatio: int32(set.MaxRatio)})
}

func (st ArchiveSettings) limits() archive.Limits {
	return archive.Limits{MaxBytes: st.MaxBytes, MaxFiles: st.MaxFiles, MaxRatio: int64(st.MaxRatio)}
}

// ---------------------------------------------------------------- jobs --

// payload is a queued job: whose, what, and the password sealed with
// the master key (bound to the job's id).
type payload struct {
	ID       int64            `json:"id"`
	User     userRef          `json:"user"`
	Compress *CompressRequest `json:"compress,omitempty"`
	Extract  *ExtractRequest  `json:"extract,omitempty"`
	Sealed   string           `json:"sealed,omitempty"`
}

type userRef struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Guest    bool   `json:"guest,omitempty"`
}

func (p payload) user() files.User {
	return files.User{ID: p.User.ID, Username: p.User.Username, Guest: p.User.Guest}
}

func jobKey(id int64) string { return "archive-" + strconv.FormatInt(id, 10) }

func sealContext(id int64) string { return "archive-job:" + strconv.FormatInt(id, 10) }

// queue makes the job's row and queues its run.
func (s *Service) queue(ctx context.Context, u files.User, kind, name string, total int64, password string, fill func(*payload)) (ArchiveJob, error) {
	q := store.New(s.pool)
	r, err := q.CreateArchiveJob(ctx, store.CreateArchiveJobParams{UserID: u.ID, Kind: kind, Name: name, Total: total, MostOpen: mostOpen})
	if db.NotFound(err) {
		return ArchiveJob{}, ErrBusy
	}
	if err != nil {
		return ArchiveJob{}, err
	}
	p := payload{ID: r.ID, User: userRef{ID: u.ID, Username: u.Username, Guest: u.Guest}}
	fill(&p)
	if password != "" {
		sealed, err := s.box.Seal([]byte(password), sealContext(r.ID))
		if err != nil {
			return ArchiveJob{}, err
		}
		p.Sealed = base64.StdEncoding.EncodeToString(sealed)
	}
	if _, err := s.jobs.EnqueueAt(ctx, RunKind, jobKey(r.ID), p, time.Now(), jobs.PriorityNormal); err != nil {
		_, _ = q.EndArchiveJob(context.WithoutCancel(ctx), store.EndArchiveJobParams{ID: r.ID, State: "failed", Code: "archive_failed", Error: "Not started"})
		return ArchiveJob{}, err
	}
	s.tell(ctx, r)
	return jobOf(r), nil
}

// password opens a job's sealed password.
func (s *Service) password(p payload) (string, error) {
	if p.Sealed == "" {
		return "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(p.Sealed)
	if err != nil {
		return "", jobs.Permanent(err)
	}
	pw, err := s.box.Open(raw, sealContext(p.ID))
	if err != nil {
		return "", jobs.Permanent(err)
	}
	return string(pw), nil
}

// run is the job's handler.
func (s *Service) run(ctx context.Context, raw json.RawMessage) error {
	var p payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return jobs.Permanent(err)
	}
	q := store.New(s.pool)
	row, err := q.StartArchiveJob(ctx, p.ID)
	if db.NotFound(err) {
		return nil // cancelled while it waited, or gone
	}
	if err != nil {
		return err
	}
	u := p.user()
	// A run cut short (a restart) left what it made: taken away first,
	// so this run starts from nothing.
	if len(row.Made) > 0 {
		s.takeAway(ctx, u, row.Made)
		if err := q.ResetArchiveJob(ctx, p.ID); err != nil {
			return err
		}
	}
	if row.State == "cancelling" {
		s.end(ctx, p, "cancelled", nil)
		return nil
	}
	pw, err := s.password(p)
	if err != nil {
		return err
	}
	r := &runner{s: s, p: p, u: u, row: row, password: pw}
	ctx, r.stop = context.WithCancel(ctx)
	defer r.stop()
	var result string
	switch {
	case p.Compress != nil:
		result, err = r.compress(ctx, *p.Compress)
	case p.Extract != nil:
		result, err = r.extract(ctx, *p.Extract)
	default:
		return jobs.Permanent(errors.New("archives: empty job"))
	}
	switch {
	case err == nil:
		s.log.InfoContext(ctx, "archive job done", "job", p.ID, "kind", row.Kind, "files", r.files, "bytes", r.done)
		s.endWith(ctx, p, "done", result, nil)
		return nil
	case r.cancelled:
		s.takeAway(ctx, u, r.made)
		s.end(ctx, p, "cancelled", nil)
		return nil
	case ctx.Err() != nil:
		return ctx.Err() // a restart: the next run takes away what this one made
	}
	s.takeAway(ctx, u, r.made)
	if f, ok := fault.As(err); ok {
		s.log.InfoContext(ctx, "archive job refused", "job", p.ID, "code", f.Code)
		s.end(ctx, p, "failed", f)
		return nil
	}
	s.log.ErrorContext(ctx, "archive job failed", "job", p.ID, "err", err)
	// Tried again later: by then a name taken away here may be another
	// file's, which the next run must not take for its own.
	if rerr := q.ResetArchiveJob(context.WithoutCancel(ctx), p.ID); rerr != nil {
		s.log.WarnContext(ctx, "archive job not reset", "job", p.ID, "err", rerr)
	}
	return err
}

// takeAway deletes (to the trash) the top items a run made.
func (s *Service) takeAway(ctx context.Context, u files.User, made []string) {
	ctx = context.WithoutCancel(ctx)
	for _, p := range made {
		if err := s.files.Delete(ctx, u, p, nil); err != nil && !errors.Is(err, files.ErrNotFound) {
			s.log.WarnContext(ctx, "archive left-over not removed", "user", u.ID, "err", err)
		}
	}
}

// end marks a job ended without a result and tells its owner.
func (s *Service) end(ctx context.Context, p payload, state string, why *fault.Error) {
	s.endWith(ctx, p, state, "", why)
}

func (s *Service) endWith(ctx context.Context, p payload, state, result string, why *fault.Error) {
	ctx = context.WithoutCancel(ctx)
	e := store.EndArchiveJobParams{ID: p.ID, State: state, Result: result}
	if why != nil {
		e.Code, e.Error = why.Code, why.Message
	}
	r, err := store.New(s.pool).EndArchiveJob(ctx, e)
	if err != nil {
		return
	}
	s.tell(ctx, r)
}

// tell sends a job's state to its owner's tabs (best effort: the panel
// reads the list again when the stream reconnects).
func (s *Service) tell(ctx context.Context, r store.ArchiveJob) {
	if s.hub != nil {
		_ = s.hub.Publish(context.WithoutCancel(ctx), []int64{r.UserID}, nil, ArchiveEvent, jobOf(r))
	}
}

// runner is one run of a job: its progress, and what it made.
type runner struct {
	s        *Service
	p        payload
	u        files.User
	row      store.ArchiveJob
	password string
	stop     context.CancelFunc

	done, total int64
	files       int
	last        time.Time
	cancelled   bool
	// made: the top items made so far (an extraction's), also kept in
	// the row so a restart finds them.
	made []string
}

// progress writes how far the run is, at most every progressEvery (or
// now, when forced), tells the tabs, and stops the run if Cancel came.
func (r *runner) progress(ctx context.Context, force bool) {
	if !force && time.Since(r.last) < progressEvery {
		return
	}
	r.last = time.Now()
	state, err := store.New(r.s.pool).ArchiveJobProgress(ctx, store.ArchiveJobProgressParams{ID: r.p.ID, Done: r.done, Total: r.total, Files: int32(r.files)})
	if err != nil {
		return
	}
	if state == "cancelling" {
		r.cancelled = true
		r.stop()
		return
	}
	row := r.row
	row.State, row.Done, row.Total, row.Files = state, r.done, r.total, int32(r.files)
	r.s.tell(ctx, row)
}

// madeTop records a top item the run made.
func (r *runner) madeTop(ctx context.Context, p string) error {
	r.made = append(r.made, p)
	return store.New(r.s.pool).ArchiveJobMade(ctx, store.ArchiveJobMadeParams{ID: r.p.ID, Made: p})
}

// counter counts bytes read through it into the run's progress.
type counter struct {
	r   io.Reader
	run *runner
	ctx context.Context
}

func (c counter) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.run.done += int64(n)
	c.run.progress(c.ctx, false)
	if err == nil && c.ctx.Err() != nil {
		return n, c.ctx.Err()
	}
	return n, err
}

// endToEnd refuses a path in (or that is) an end-to-end folder.
func (s *Service) endToEnd(ctx context.Context, u files.User, p string) error {
	c, err := s.files.CryptOf(ctx, u, p)
	if err != nil {
		return err
	}
	if c != nil && c.Mode == files.CryptE2EE {
		return ErrEndToEnd
	}
	return nil
}
