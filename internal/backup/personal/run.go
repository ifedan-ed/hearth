package personal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"
	"golang.org/x/time/rate"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/jobs"
	"hearth/internal/notifications"
	"hearth/internal/storage"
)

// Job kinds and the lane.
const (
	lane     = "personal-backup"
	kindTick = "personal-backup.tick"
	kindRun  = "personal-backup.run"
	// every is how long after its last start a backup is due again.
	every = 20 * time.Hour
	// runTimeout bounds one run; the next goes on where it stopped.
	runTimeout = 7 * time.Hour
	// tellAfter: the person hears of failures once this many runs in a
	// row failed (a target down for one night is not worth a word).
	tellAfter = 3
	// pageSize is how many files one query of the walk reads.
	pageSize = 500
	// turn is how long a run goes on while other backups wait in the
	// lane before it gives its place to the next and waits its turn again
	// (Deps.Turn in tests). Runs go on from where they stopped, so a
	// person's first copy of 200 GB never keeps the others' nightly runs
	// waiting until it is done; a run with nobody waiting just goes on.
	turn = 10 * time.Minute
)

// Register adds the lane and the kinds. Call once before the runner runs.
func (s *Service) Register() {
	s.d.Jobs.AddLane(jobs.Lane{Name: lane, Width: 1})
	s.d.Jobs.Register(jobs.Kind{Name: kindTick, Every: 10 * time.Minute, Handler: s.tick})
	s.d.Jobs.Register(jobs.Kind{Name: kindRun, Lane: lane, Forget: true, Timeout: runTimeout, MaxAttempts: 1, Handler: s.runJob})
}

// window is the admins' hours and bandwidth (Administration, Backups).
type window struct {
	hours jobs.Hours
	bytes int
}

func (s *Service) window(ctx context.Context) (window, error) {
	q := store.New(s.d.Pool)
	if err := q.EnsureBackupSettings(ctx); err != nil {
		return window{}, err
	}
	set, err := q.BackupSettings(ctx)
	if err != nil {
		return window{}, err
	}
	h, err := jobs.ParseHours(set.PersonalHours, s.d.Zone)
	if err != nil {
		return window{}, err
	}
	return window{hours: h, bytes: int(set.PersonalKib) * 1024}, nil
}

// tick queues, inside the hours, every backup not started for a day, as
// backlog (it waits while the server is busy).
func (s *Service) tick(ctx context.Context, _ json.RawMessage) error {
	w, err := s.window(ctx)
	if err != nil {
		return err
	}
	now := s.d.Now()
	if !w.hours.Contains(now) {
		return nil
	}
	ids, err := store.New(s.d.Pool).PersonalBackupsDue(ctx, timePtr(now.Add(-every)))
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := s.d.Jobs.EnqueueAt(ctx, kindRun, strconv.FormatInt(id, 10), runPayload{ID: id}, now, jobs.PriorityBulk); err != nil {
			return err
		}
	}
	return nil
}

type runPayload struct {
	ID int64 `json:"id"`
	// Now: the person asked; it runs outside the hours too.
	Now bool `json:"now"`
}

// RunNow queues one of the person's backups at once.
func (s *Service) RunNow(ctx context.Context, userID, id int64) error {
	if _, err := s.own(ctx, userID, id); err != nil {
		return err
	}
	_, err := s.d.Jobs.EnqueueAt(ctx, kindRun, strconv.FormatInt(id, 10), runPayload{ID: id, Now: true}, s.d.Now(), jobs.PriorityNormal)
	return err
}

func (s *Service) runJob(ctx context.Context, raw json.RawMessage) error {
	var p runPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return jobs.Permanent(err)
	}
	_, err := s.run(ctx, p.ID, p.Now, true)
	if errors.Is(err, errTurn) || errors.Is(err, errChanged) {
		// Behind the backups waiting now, as backlog: a run the person
		// asked for started at once, and its rest takes turns with the
		// nightly ones (the hours still do not apply to it). One changed
		// while it ran starts again the same way, as it is now.
		return jobs.Yield(jobs.PriorityBulk)
	}
	// The outcome is on the backup's row; the next night tries again.
	if err != nil && !errors.Is(err, context.Canceled) {
		s.d.Log.WarnContext(ctx, "personal backup failed", "backup", p.ID, "err", err)
	}
	return nil
}

// Report is what one run did, kept on the backup's row.
type Report struct {
	// Done: every file is at the target as it is now. False: the run
	// stopped (the hours ended, the server stopped) and the next goes on.
	Done      bool     `json:"done"`
	Written   int64    `json:"written"`
	Bytes     int64    `json:"bytes"`
	Unchanged int64    `json:"unchanged"`
	Removed   int64    `json:"removed"`
	EndToEnd  int64    `json:"endToEnd"`
	Failed    int64    `json:"failed"`
	Errors    []string `json:"errors,omitempty"`
	Seconds   float64  `json:"seconds"`
}

// errHours: the hours ended; the run stops and goes on tomorrow.
var errHours = errors.New("the hours for backups ended")

// errTurn: the run's turn ended with other backups waiting; it stops and
// goes on when its turn comes again.
var errTurn = errors.New("other backups are waiting")

// errChanged: the backup was given another target or key, or removed,
// while it ran; what the run copies is not this backup's any more.
var errChanged = errors.New("the backup was changed while it ran")

// Run copies one backup now. asked: the person pressed "Back up now" (the
// hours do not apply).
func (s *Service) Run(ctx context.Context, id int64, asked bool) (Report, error) {
	return s.run(ctx, id, asked, false)
}

// run is Run; with turns (a run of the lane), it stops with errTurn when
// its turn has ended and other backups wait.
func (s *Service) run(ctx context.Context, id int64, asked, turns bool) (Report, error) {
	var rep Report
	q := store.New(s.d.Pool)
	r, err := q.PersonalBackup(ctx, id)
	if db.NotFound(err) {
		return rep, nil // deleted meanwhile
	}
	if err != nil {
		return rep, err
	}
	if !r.Enabled && !asked {
		return rep, nil
	}
	w, err := s.window(ctx)
	if err != nil {
		return rep, err
	}
	if err := q.StartPersonalBackup(ctx, id); err != nil {
		return rep, err
	}
	started := s.d.Now()
	runErr := s.copyAll(ctx, r, w, asked, turns, &rep)
	rep.Seconds = s.d.Now().Sub(started).Seconds()
	msg := ""
	stopped := errors.Is(runErr, errHours) || errors.Is(runErr, errTurn) || errors.Is(runErr, errChanged) || errors.Is(runErr, context.Canceled) ||
		errors.Is(runErr, context.DeadlineExceeded)
	if runErr != nil && !stopped {
		msg = runErr.Error()
	}
	if rep.Failed > 0 && msg == "" {
		msg = strconv.FormatInt(rep.Failed, 10) + " files could not be copied"
	}
	body, _ := json.Marshal(rep)
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	failures, err := q.FinishPersonalBackup(fctx, store.FinishPersonalBackupParams{ID: id, Report: body, Error: msg})
	if db.NotFound(err) {
		return rep, nil // deleted while it ran
	}
	if err != nil {
		return rep, err
	}
	if msg != "" && failures == tellAfter {
		if announce, err := s.d.Notes.Notify(fctx, nil, r.UserID, notifications.KindServer,
			"Your backup "+r.Name+" has failed "+strconv.Itoa(tellAfter)+" times: "+short(msg), "/settings/backups"); err == nil {
			announce()
		}
	}
	if errors.Is(runErr, errTurn) || errors.Is(runErr, errChanged) {
		return rep, runErr
	}
	if stopped {
		return rep, nil
	}
	return rep, runErr
}

func short(m string) string {
	if len(m) > 140 {
		return m[:137] + "..."
	}
	return m
}

// copyAll walks the person's files and copies what changed. With turns,
// it stops with errTurn once its turn is over and another backup waits.
func (s *Service) copyAll(ctx context.Context, r store.PersonalBackup, w window, asked, turns bool, rep *Report) error {
	q := store.New(s.d.Pool)
	u, err := owner(ctx, q, r.UserID)
	if err != nil {
		return err
	}
	user := files.User{ID: u.ID, Username: u.Username}
	target, err := s.target(ctx, &r)
	if err != nil {
		return err
	}
	defer closeBackend(target)
	// A folder named at the target but not made yet is made first: else
	// every file of the run fails on its missing parent.
	if err := makeRoot(ctx, target); err != nil {
		return fmt.Errorf("%w: %v", errTarget, err)
	}
	var recipient age.Recipient
	if r.AgeRecipient != "" {
		if recipient, err = age.ParseX25519Recipient(r.AgeRecipient); err != nil {
			return err
		}
	}
	known := map[int64]store.PersonalBackupFilesRow{}
	// at says whose copy is at each place of the target: a mirror removes a
	// file's old copy only while no other file has its name by now (one
	// deleted and saved anew, or two that changed names). Names that differ
	// only in capitals are one place, as they are to OneDrive and to many
	// WebDAV servers: removing the old one would remove the copy just made.
	at := map[string]int64{}
	spot := strings.ToLower
	rows, err := q.PersonalBackupFiles(ctx, r.ID)
	if err != nil {
		return err
	}
	for _, f := range rows {
		known[f.EntryID] = f
		at[spot(f.Path)] = f.EntryID
	}
	limit := s.limiter(w.bytes)
	c := &copier{s: s, ctx: ctx, target: target, recipient: recipient, limit: limit, rep: rep, backup: &r, made: map[string]bool{"": true}}
	seen := map[int64]bool{}
	folders := r.Folders
	if len(folders) == 0 {
		folders = []string{"/"}
	}
	missing := false
	key := homeKey(u.ID)
	turnEnds := s.d.Now().Add(s.d.Turn)
	e2ee, err := q.BackupEndToEndFolders(ctx)
	if err != nil {
		return err
	}
	var sealed []string
	for _, e := range e2ee {
		if e.StorageKey == key {
			sealed = append(sealed, e.Path)
		}
	}
	for _, f := range folders {
		k, inner, _, err := s.d.Files.Where(ctx, user, f)
		if err == nil {
			// Where answers for a name with nothing at it, too.
			_, err = s.d.Files.Stat(ctx, user, f)
		}
		if err != nil || k != key {
			// A folder deleted since it was chosen, or no longer the
			// person's own (or it was renamed): nothing of it is copied,
			// and what was copied before stays until they choose again.
			missing = true
			rep.Errors = appendErr(rep.Errors, f+": not in your own files")
			rep.Failed++
			continue
		}
		var after int64
		for {
			page, err := q.OwnFilesUnder(ctx, store.OwnFilesUnderParams{StorageKey: key, Prefix: inner, After: after, Lim: pageSize})
			if err != nil {
				return err
			}
			if _, err := owner(ctx, q, r.UserID); err != nil {
				return err
			}
			for _, e := range page {
				after = e.ID
				if seen[e.ID] {
					continue
				}
				seen[e.ID] = true
				if under(e.Path, sealed) {
					rep.EndToEnd++
					continue
				}
				if !asked && !w.hours.Contains(s.d.Now()) {
					return errHours
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				if turns && s.d.Now().After(turnEnds) {
					waiting, err := s.d.Jobs.LaneWaiting(ctx, lane)
					if err != nil {
						return err
					}
					if waiting > 0 {
						return errTurn
					}
					turnEnds = s.d.Now().Add(s.d.Turn)
				}
				dest := e.Path
				if recipient != nil {
					dest += ".age"
				}
				old, had := known[e.ID]
				if had && old.Etag == e.Etag && old.Path == dest {
					rep.Unchanged++
					at[spot(dest)] = e.ID
					continue
				}
				if err := c.copy(e.ID, dest); err != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					if errors.Is(err, errTarget) || errors.Is(err, errChanged) {
						return err
					}
					rep.Failed++
					rep.Errors = appendErr(rep.Errors, e.Path+": "+err.Error())
					continue
				}
				at[spot(dest)] = e.ID
				if had && spot(old.Path) != spot(dest) && r.Mirror && at[spot(old.Path)] == e.ID {
					c.remove(old.Path)
				}
			}
			if len(page) < pageSize {
				break
			}
		}
	}
	if err := c.current(); err != nil {
		return err
	}
	// Files that left (deleted, moved out of the folders chosen): their
	// record goes; their copy too when the person asked for a mirror.
	for id, f := range known {
		if seen[id] || missing {
			continue
		}
		if r.Mirror && at[spot(f.Path)] == id {
			c.remove(f.Path)
		}
		if err := q.DeletePersonalBackupFile(ctx, store.DeletePersonalBackupFileParams{BackupID: r.ID, EntryID: id}); err != nil {
			return err
		}
	}
	rep.Done = rep.Failed == 0
	return nil
}

// owner is the person whose backup it is, while their account is on: a
// run waiting its turn, or going on for hours, ends when it is disabled.
func owner(ctx context.Context, q *store.Queries, id int64) (store.User, error) {
	u, err := q.GetUser(ctx, id)
	if err == nil && u.DisabledAt != nil {
		err = errors.New("the account is disabled")
	}
	return u, err
}

// under says whether a path is in one of the folders.
func under(p string, folders []string) bool {
	for _, f := range folders {
		if p == f || strings.HasPrefix(p, f+"/") {
			return true
		}
	}
	return false
}

func appendErr(list []string, m string) []string {
	if len(list) >= 20 {
		return list
	}
	return append(list, m)
}

// errTarget wraps a failure of the target itself (it stops the run: every
// further file would fail the same way).
var errTarget = errors.New("the target")

// copier writes files to one target.
type copier struct {
	s         *Service
	ctx       context.Context
	target    storage.Backend
	recipient age.Recipient
	limit     *rate.Limiter
	rep       *Report
	backup    *store.PersonalBackup // as the run read it
	made      map[string]bool
}

// copy writes one file to dest and records it.
//
// Its size is the one it has now, not the one listed: a file that grew
// since would be cut off where the target takes only what it is told.
func (c *copier) copy(id int64, dest string) error {
	src, entry, err := c.s.d.Files.OpenEntry(c.ctx, id)
	if err != nil {
		return err
	}
	if err := c.mkdirs(path.Dir(dest)); err != nil {
		return err
	}
	rc, err := src.Open(c.ctx)
	if err != nil {
		return err
	}
	defer rc.Close()
	var body io.Reader = &throttled{r: rc, l: c.limit, ctx: c.ctx}
	length := entry.Size
	if c.recipient != nil {
		// Encrypted as it streams: the plain bytes never touch the disk
		// or the target.
		pr, pw := io.Pipe()
		defer pr.Close() // ends the encryption when the target stops reading
		go func(in io.Reader) {
			w, err := age.Encrypt(pw, c.recipient)
			if err == nil {
				_, err = io.Copy(w, in)
				if cerr := w.Close(); err == nil {
					err = cerr
				}
			}
			pw.CloseWithError(err)
		}(body)
		body, length = pr, -1
	}
	if _, err := c.target.Write(c.ctx, dest, body, length); err != nil {
		return err
	}
	c.rep.Written++
	c.rep.Bytes += entry.Size
	// The etag recorded is the one read: a file changed while it was
	// copied is copied again next time.
	return c.record(store.PutPersonalBackupFileParams{EntryID: id, Path: dest, Etag: entry.Etag, Size: entry.Size})
}

// record notes a file as copied, or stops the run (errChanged) when the
// copy is not this backup's any more.
func (c *copier) record(f store.PutPersonalBackupFileParams) error {
	for {
		f.BackupID, f.SecretSealed = c.backup.ID, c.backup.SecretSealed
		n, err := store.New(c.s.d.Pool).PutPersonalBackupFile(c.ctx, f)
		if err != nil || n > 0 {
			return err
		}
		// Saved since: a new name is no other copy.
		if err := c.current(); err != nil {
			return err
		}
	}
}

// current reads the backup again: errChanged when it is gone, or has
// another target or key than the run copies to.
func (c *copier) current() error {
	now, err := store.New(c.s.d.Pool).PersonalBackup(c.ctx, c.backup.ID)
	if db.NotFound(err) {
		return errChanged
	}
	if err != nil {
		return err
	}
	same, err := c.s.sameCopy(*c.backup, now)
	if err != nil {
		return err
	}
	if !same {
		return errChanged
	}
	*c.backup = now
	return nil
}

// makeRoot makes the target's own folder when its kind can (a WebDAV
// address or a file server's folder: webdav.Backend's MakeRoot); other
// kinds keep their root as they are.
func makeRoot(ctx context.Context, b storage.Backend) error {
	if m, ok := b.(interface{ MakeRoot(context.Context) error }); ok {
		return m.MakeRoot(ctx)
	}
	return nil
}

// mkdirs makes a folder at the target once per run.
func (c *copier) mkdirs(dir string) error {
	if dir == "." || dir == "/" {
		dir = ""
	}
	if c.made[dir] {
		return nil
	}
	if err := c.target.MakeDir(c.ctx, dir); err != nil {
		return fmt.Errorf("%w: %v", errTarget, err)
	}
	c.made[dir] = true
	return nil
}

// remove deletes a copy at the target (a mirror's deleted file); a copy
// already gone is fine.
func (c *copier) remove(p string) {
	if err := c.target.Remove(c.ctx, p); err != nil && !errors.Is(err, storage.ErrNotFound) {
		c.rep.Errors = appendErr(c.rep.Errors, p+": not removed: "+err.Error())
		return
	}
	c.rep.Removed++
}

// limiter is the admins' bandwidth for a run: one bucket that every run
// and every turn of this process shares, set to the bandwidth now. A
// bucket per run would start full each time, so two hundred small runs
// in a row would each read their first second's worth at once and the
// total would pass the bandwidth.
func (s *Service) limiter(bytes int) *rate.Limiter {
	s.limitMu.Lock()
	defer s.limitMu.Unlock()
	burst := max(bytes, 256<<10)
	if s.limit == nil {
		s.limit = rate.NewLimiter(rate.Limit(bytes), burst)
	} else if s.limit.Limit() != rate.Limit(bytes) || s.limit.Burst() != burst {
		s.limit.SetLimit(rate.Limit(bytes))
		s.limit.SetBurst(burst)
	}
	return s.limit
}

// throttled reads at most the limiter's rate.
type throttled struct {
	r   io.Reader
	l   *rate.Limiter
	ctx context.Context
}

func (t *throttled) Read(p []byte) (int, error) {
	if len(p) > t.l.Burst() {
		p = p[:t.l.Burst()]
	}
	n, err := t.r.Read(p)
	if n > 0 {
		// Reserved and slept on here rather than WaitN, which fails at
		// once when the wait would pass the context's deadline: a reader
		// that fills its buffer ignores an error that comes with the
		// bytes, so the limit would be lost. Bytes read are given only
		// once their time has come; a stop drops them with ctx's error.
		r := t.l.ReserveN(time.Now(), n)
		if d := r.Delay(); d > 0 {
			timer := time.NewTimer(d)
			select {
			case <-timer.C:
			case <-t.ctx.Done():
				timer.Stop()
				// The bytes dropped give their time back to the shared
				// bucket, so the next run does not wait for them.
				r.Cancel()
				return 0, t.ctx.Err()
			}
		}
	}
	return n, err
}

func timePtr(t time.Time) *time.Time { return &t }
