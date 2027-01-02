package backup

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/klauspost/compress/zstd"

	"hearth/internal/audit"
	"hearth/internal/backup/restic"
	"hearth/internal/db/store"
	"hearth/internal/jobs"
	hmail "hearth/internal/mail"
	"hearth/internal/notifications"
)

// RunReport is what one backup did, kept on its backup_runs row.
type RunReport struct {
	Run string `json:"run"`
	// Places in the order they were saved to.
	Places  []PlaceRun `json:"places"`
	Seconds float64    `json:"seconds"`
}

// PlaceRun is what one place got of a backup.
type PlaceRun struct {
	Place int64  `json:"place"`
	Name  string `json:"name"`
	// Error: the backup is not whole there, and why.
	Error   string    `json:"error,omitempty"`
	Parts   []RunPart `json:"parts"`
	KeyCopy bool      `json:"keyCopy"`
	// Anchors: how many of the audit log's day anchors were copied into
	// the keys repository (internal/audit chain.go).
	Anchors   int     `json:"anchors"`
	Kept      int     `json:"kept"`
	Forgotten int     `json:"forgotten"`
	Pruned    bool    `json:"pruned"`
	Seconds   float64 `json:"seconds"`
}

// content is what one backup saves, the same to every place: Hearth's own
// or the mail's (mail.go). kind is its kind of backup_runs row and what
// names it in a failure's notice; its snapshots carry tag, its manifest the
// part manifest.
type content struct {
	kind, what, tag, manifest string
	parts                     []Part
	keys                      []keyItem
	m                         Manifest
}

// keyItem is one stream for the keys repository.
type keyItem struct {
	part, file string
	body       []byte
	// count is how many anchors it holds.
	count int
}

// again is how soon a backup is tried once more at the places it failed at.
const again = 15 * time.Minute

// backupJob is the queued form of run (nightly, or asked for on the page).
// The places that failed get one more try, by themselves: what is whole
// elsewhere is not saved twice.
func (s *Service) backupJob(kind string, run func(context.Context, *int64, ...int64) (RunReport, error)) jobs.Handler {
	return func(ctx context.Context, raw json.RawMessage) error {
		var p struct {
			By     *int64  `json:"by"`
			Places []int64 `json:"places"`
		}
		_ = json.Unmarshal(raw, &p)
		rep, err := run(ctx, p.By, p.Places...)
		if errors.Is(err, ErrNoTarget) || errors.Is(err, errNoPlace) || errors.Is(err, ErrOff) || errors.Is(err, ErrNoMail) {
			return jobs.Permanent(err)
		}
		ids, _, _ := rep.failed()
		if len(ids) == 0 || errors.Is(err, errStopped) {
			return err
		}
		if len(p.Places) == 0 {
			if _, qerr := s.d.Jobs.EnqueueAt(ctx, kind, "again", map[string]any{"by": p.By, "places": ids}, s.d.Now().Add(again), jobs.PriorityNormal); qerr != nil {
				return qerr
			}
		}
		return jobs.Permanent(err)
	}
}

// Run makes one backup now at every place, or only at those named: every
// part, the master key's copy, the manifest, then the retention policy. by
// is the admin who asked (nil: the schedule).
func (s *Service) Run(ctx context.Context, by *int64, only ...int64) (RunReport, error) {
	return s.backup(ctx, by, only, content{kind: "backup", what: "The backup", tag: "hearth", manifest: "manifest", parts: s.parts})
}

func (s *Service) backup(ctx context.Context, by *int64, only []int64, c content) (RunReport, error) {
	started := s.d.Now()
	rep := RunReport{Run: newRunID(started), Places: []PlaceRun{}}
	row, err := store.New(s.d.Pool).StartBackupRun(ctx, store.StartBackupRunParams{Kind: c.kind, ByUser: by, RunRef: rep.Run})
	if err != nil {
		return rep, err
	}
	c.m = Manifest{Format: ManifestFormat, Run: rep.Run, Started: started.UTC(), Release: s.d.Release}
	runErr := s.saveAll(ctx, only, c, &rep)
	rep.Seconds = s.d.Now().Sub(started).Seconds()
	runErr = stopped(ctx, runErr)
	s.finish(ctx, row.ID, rep.Run, rep, runErr)
	if runErr != nil && !errors.Is(runErr, errStopped) {
		text := c.what + " failed: " + short(runErr)
		if _, names, first := rep.failed(); len(names) > 0 {
			text = c.what + " to " + strings.Join(names, " and ") + " failed: " + short(first)
		}
		s.tellFailure(ctx, c.kind, text)
	}
	return rep, runErr
}

// saveAll makes what is saved once, then saves it to each place in turn.
// The places know nothing of each other: one that fails is noted and the
// next goes on. What stops them all is a dump that failed, or the server
// stopping.
func (s *Service) saveAll(ctx context.Context, only []int64, c content, rep *RunReport) error {
	list, err := s.usable(ctx, only...)
	if err != nil {
		return err
	}
	set, err := s.settings(ctx)
	if err != nil {
		return err
	}
	if len(list) > 1 {
		c.parts = slices.Clone(c.parts)
		for i, p := range c.parts {
			if !p.Stream() {
				continue
			}
			held, drop, err := s.hold(ctx, p)
			if err != nil {
				return fmt.Errorf("%s: %w", p.Title, err)
			}
			defer drop()
			c.parts[i] = held
		}
	}
	if c.kind == "backup" {
		if err := s.people(ctx, &c.m); err != nil {
			return err
		}
		if c.keys, err = s.keyItems(ctx, set.KeyRecipient); err != nil {
			return err
		}
		c.m.KeyCopy = set.KeyRecipient != ""
	}
	var failed []string
	for _, p := range list {
		at := PlaceRun{Place: p.row.ID, Name: p.row.Name, Parts: []RunPart{}}
		t0 := s.d.Now()
		err := s.saveTo(ctx, p, set, c, &at)
		at.Seconds = s.d.Now().Sub(t0).Seconds()
		var dump dumpError
		if errors.As(err, &dump) || errors.Is(ctx.Err(), context.Canceled) {
			return cmp.Or(err, ctx.Err())
		}
		if err != nil {
			at.Error = err.Error()
			failed = append(failed, p.row.Name+": "+at.Error)
		}
		rep.Places = append(rep.Places, at)
	}
	if len(failed) > 0 {
		return errors.New(strings.Join(failed, "; "))
	}
	return nil
}

// hold takes a stream part's dump once, for several places: compressed,
// into a file of BACKUP_WORK_DIR that has no name, so its room is given
// back however the backup ends. What it returns dumps from that file.
func (s *Service) hold(ctx context.Context, p Part) (Part, func(), error) {
	dir := filepath.Join(s.d.Config.WorkDir, "stage")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return p, nil, err
	}
	f, err := os.CreateTemp(dir, "dump-")
	if err != nil {
		return p, nil, err
	}
	_ = os.Remove(f.Name())
	var sum any
	zw, err := zstd.NewWriter(f, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1))
	if err == nil {
		sum, err = p.Dump(ctx, zw)
		err = cmp.Or(err, zw.Close())
	}
	if err != nil {
		f.Close()
		return p, nil, err
	}
	p.Dump = func(_ context.Context, w io.Writer) (any, error) {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		zr, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1))
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		_, err = io.Copy(w, zr)
		return sum, err
	}
	return p, func() { f.Close() }, nil
}

// saveTo saves c whole to one place, the manifest last, and thins out what
// is kept there.
func (s *Service) saveTo(ctx context.Context, p place, set store.BackupSetting, c content, at *PlaceRun) error {
	data, keys, err := s.openBoth(p, int(set.UploadKib))
	if err != nil {
		return err
	}
	defer data.close()
	defer keys.close()
	if err := prepare(ctx, data.repo, keys.repo); err != nil {
		return err
	}
	tags := func(part string) []string { return []string{c.tag, "run=" + c.m.Run, "part=" + part} }
	for _, part := range c.parts {
		rec, err := s.backupPart(ctx, data.repo, part, tags(part.Name))
		if err != nil {
			return fmt.Errorf("%s: %w", part.Title, err)
		}
		if part.Name == partDatabase || part.Name == partMail {
			// Its tables go into the manifest once, as its own field.
			c.m.Database, rec.Summary = s.dbSummary(rec.Summary), nil
		}
		at.Parts = append(at.Parts, rec)
	}
	c.m.Parts = at.Parts
	for _, k := range c.keys {
		if _, err := keys.repo.Backup(ctx, tags(k.part), k.file, bytes.NewReader(k.body), nil, nil); err != nil {
			return fmt.Errorf("%s: %w", k.part, err)
		}
		at.Anchors += k.count
	}
	at.KeyCopy = c.m.KeyCopy
	c.m.Finished = s.d.Now().UTC()
	body, err := json.Marshal(c.m)
	if err != nil {
		return err
	}
	if _, err := data.repo.Backup(ctx, tags(c.manifest), manifestFile, bytes.NewReader(body), nil, nil); err != nil {
		return fmt.Errorf("the manifest: %w", err)
	}
	if err := store.New(s.d.Pool).BackupPlaceSaved(ctx, store.BackupPlaceSavedParams{ID: p.row.ID, Kind: p.row.Kind, Params: p.row.Params}); err != nil {
		return err
	}
	return s.applyRetention(ctx, p, set, data.repo, keys.repo, c.tag, c.m.Run, at)
}

// errStopped: the server stopped while a run or test went on (a deploy
// restarts hearth-jobs). The runner hands the job to the next instance,
// where it starts again, so it is recorded as stopped and nobody is told
// of a failure. Live, 2026-12-08: three deploys in four hours stopped two
// runs and a test, each mailed to the admins as a failure, and the test
// was never run again.
var errStopped = errors.New("stopped by a restart of the server; it starts again")

// stopped turns err into errStopped when the job's context was cancelled
// (the server stopping), not timed out or failed.
func stopped(ctx context.Context, err error) error {
	if err != nil && errors.Is(ctx.Err(), context.Canceled) {
		return errStopped
	}
	return err
}

// prepare makes the repositories that are not there yet and removes the
// locks left by a run that died: this lane runs one backup job at a time
// across every instance.
func prepare(ctx context.Context, repos ...restic.Repo) error {
	for _, r := range repos {
		if err := r.Init(ctx); err != nil {
			return err
		}
		if err := r.Unlock(ctx); err != nil {
			return err
		}
	}
	return nil
}

// partDatabase is the database part's name (its summary goes into the
// manifest whole).
const partDatabase = "database"

// dumpError is a part that could not be read: no place's fault.
type dumpError struct{ error }

func (e dumpError) Unwrap() error { return e.error }

var errResticStopped = errors.New("restic stopped")

// backupPart takes one part's snapshot.
func (s *Service) backupPart(ctx context.Context, repo restic.Repo, p Part, tags []string) (RunPart, error) {
	t0 := s.d.Now()
	rec := RunPart{Name: p.Name, Title: p.Title}
	var sum restic.Summary
	if p.Stream() {
		pr, pw := io.Pipe()
		var dumpSum any
		dumpErr := make(chan error, 1)
		go func() {
			v, err := p.Dump(ctx, pw)
			dumpSum = v
			pw.CloseWithError(err)
			dumpErr <- err
		}()
		var err error
		sum, err = repo.Backup(ctx, tags, "/"+p.Name, pr, nil, nil)
		// restic stops reading on its own failure: let the dump end.
		pr.CloseWithError(errResticStopped)
		if derr := <-dumpErr; derr != nil && !errors.Is(derr, errResticStopped) {
			return rec, dumpError{derr}
		}
		if err != nil {
			return rec, err
		}
		if dumpSum != nil {
			rec.Summary, _ = json.Marshal(dumpSum)
		}
	} else {
		excludes := append([]string(nil), p.ExcludeNames...)
		for _, e := range p.Exclude {
			excludes = append(excludes, filepath.Join(p.Dir, e))
		}
		var err error
		if sum, err = repo.Backup(ctx, tags, "", nil, []string{p.Dir}, excludes); err != nil {
			return rec, err
		}
		rec.Dir = p.Dir
	}
	rec.Snapshot = sum.SnapshotID
	rec.Files, rec.Bytes, rec.Added = sum.TotalFiles, sum.TotalBytes, sum.DataAddedPack
	rec.Seconds = s.d.Now().Sub(t0).Seconds()
	return rec, nil
}

// The key copy's and the audit anchors' stream names in the keys
// repository.
const (
	keyFile     = "/master.key.age"
	anchorsFile = "/audit-anchors.json"
)

// keyItems is what the keys repositories keep of a backup. The master key,
// encrypted to the admin's age key, when there is one. And every day anchor
// of the audit log's hash chain: outside the database, so a chain rewritten
// in the database no longer matches the anchors backed up before. Not
// encrypted beyond the repository (hashes reveal nothing); none before the
// first anchor.
func (s *Service) keyItems(ctx context.Context, recipient string) ([]keyItem, error) {
	var out []keyItem
	if recipient != "" {
		body, err := s.sealKey(recipient)
		if err != nil {
			return nil, fmt.Errorf("the master key's copy: %w", err)
		}
		out = append(out, keyItem{part: "masterkey", file: keyFile, body: body})
	}
	anchors, err := audit.ListAnchors(ctx, s.d.Pool)
	if err != nil {
		return nil, fmt.Errorf("the audit anchors' copy: %w", err)
	}
	if len(anchors) > 0 {
		body, err := json.Marshal(anchors)
		if err != nil {
			return nil, err
		}
		out = append(out, keyItem{part: "auditanchors", file: anchorsFile, body: body, count: len(anchors)})
	}
	return out, nil
}

// sealKey is the master key encrypted to an age key.
func (s *Service) sealKey(recipient string) ([]byte, error) {
	rcp, err := age.ParseX25519Recipient(recipient)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, rcp)
	if err != nil {
		return nil, err
	}
	// Written as MASTER_KEY_FILE holds it: hex, one line.
	if _, err := io.WriteString(w, hex.EncodeToString(s.d.MasterKey)+"\n"); err != nil {
		return nil, err
	}
	err = w.Close()
	return buf.Bytes(), err
}

// pruneEvery is how often forgotten runs' data is freed (prune rewrites
// packs: weekly is plenty).
const pruneEvery = 6 * 24 * time.Hour

// applyRetention forgets the runs the policy does not keep (and parts of
// runs that never finished), and prunes once a week. tag is whose runs:
// Hearth's own ("hearth") or the mail's (mailTag); each counts alone.
func (s *Service) applyRetention(ctx context.Context, p place, set store.BackupSetting, data, keys restic.Repo, tag, run string, at *PlaceRun) error {
	all, err := data.Snapshots(ctx, tag)
	if err != nil {
		return err
	}
	var finished []runTime
	for _, sn := range all {
		if part := sn.Tag("part"); part == "manifest" || part == mailManifest {
			finished = append(finished, runTime{ID: sn.Tag("run"), At: sn.Time})
		}
	}
	keep := keepRuns(finished, Policy{Daily: int(set.KeepDaily), Weekly: int(set.KeepWeekly), Monthly: int(set.KeepMonthly),
		Yearly: int(set.KeepYearly)}, s.d.Zone)
	keep[run] = true
	at.Kept = len(keep)
	var drop []string
	for _, sn := range all {
		if !keep[sn.Tag("run")] {
			drop = append(drop, sn.ID)
		}
	}
	if err := data.Forget(ctx, drop); err != nil {
		return err
	}
	at.Forgotten = len(drop)
	keySnaps, err := keys.Snapshots(ctx, tag)
	if err != nil {
		return err
	}
	var dropKeys []string
	for _, sn := range keySnaps {
		if !keep[sn.Tag("run")] {
			dropKeys = append(dropKeys, sn.ID)
		}
	}
	if err := keys.Forget(ctx, dropKeys); err != nil {
		return err
	}
	last := p.row.LastPruneAt
	if len(drop)+len(dropKeys) > 0 && (last == nil || s.d.Now().Sub(*last) > pruneEvery) {
		for _, r := range []restic.Repo{data, keys} {
			if err := r.Prune(ctx); err != nil {
				return err
			}
		}
		at.Pruned = true
		return store.New(s.d.Pool).BackupPlacePruned(ctx, p.row.ID)
	}
	return nil
}

// finish records how a run, test or restore ended, on a context of its own
// (a run stopped by a deploy is recorded too).
func (s *Service) finish(ctx context.Context, id int64, ref string, report any, runErr error) {
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	state, msg := "done", ""
	if runErr != nil {
		state, msg = "failed", runErr.Error()
	}
	body, _ := json.Marshal(report)
	if err := store.New(s.d.Pool).FinishBackupRun(fctx, store.FinishBackupRunParams{ID: id, State: state, Report: body, Error: msg,
		RunRef: ref}); err != nil {
		s.d.Log.ErrorContext(fctx, "backup: recording the run failed", "err", err)
	}
	if runErr != nil {
		s.d.Log.ErrorContext(fctx, "backup: "+state, "run", ref, "err", runErr)
	}
}

// tellFailure notifies every admin, in Hearth and by email, unless the run
// before this one of the same kind failed too, at the same places (one
// notice per stretch of failures).
func (s *Service) tellFailure(ctx context.Context, kind, text string) {
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	q := store.New(s.d.Pool)
	runs, err := q.BackupRuns(fctx, store.BackupRunsParams{Kinds: []string{kind}, Lim: 2})
	if err == nil && len(runs) == 2 && runs[1].State == "failed" && runs[1].Error != errStopped.Error() &&
		failedAt(runs[0].Report) == failedAt(runs[1].Report) {
		return
	}
	// After the notifications, and each mail for as long as the mailer
	// gives one: a mail server that hangs must not keep the word from
	// everybody.
	defer s.mailAdmins(context.WithoutCancel(ctx), text)
	if s.d.Admins == nil || s.d.Notes == nil {
		return
	}
	ids, err := s.d.Admins(fctx)
	if err != nil {
		s.d.Log.ErrorContext(fctx, "backup: admins not told of a failure", "err", err)
		return
	}
	for _, id := range ids {
		announce, err := s.d.Notes.Notify(fctx, nil, id, notifications.KindServer, text, "/admin/backups")
		if err != nil {
			s.d.Log.ErrorContext(fctx, "backup: admin not notified", "user", id, "err", err)
			continue
		}
		announce()
	}
}

// failedAt names the places a backup's or a test's report says it failed at.
func failedAt(report json.RawMessage) string {
	var r struct {
		RunReport
		Place string `json:"place"`
	}
	_ = json.Unmarshal(report, &r)
	_, names, _ := r.failed()
	return strings.Join(append(names, r.Place), "\n")
}

// mailAdmins emails text to every active admin with an address, each on
// their own, through Hearth's outgoing mail. Nothing is sent when mail is
// not set up; a failed send is logged (the notification still goes).
func (s *Service) mailAdmins(ctx context.Context, text string) {
	if s.d.Mailer == nil || !s.d.Mailer.Enabled() || s.d.AdminEmails == nil {
		return
	}
	to, err := s.d.AdminEmails(ctx)
	if err != nil {
		s.d.Log.ErrorContext(ctx, "backup: admins not mailed of a failure", "err", err)
		return
	}
	for _, addr := range to {
		m := hmail.BackupFailed(addr, text, s.d.Origin)
		if err := s.d.Mailer.Send(ctx, m); err != nil {
			s.d.Log.ErrorContext(ctx, "backup: admin not mailed of a failure", "to", addr, "err", err)
		}
	}
}

// short is an error's first 160 characters, for a notification.
func short(err error) string {
	m := err.Error()
	if len(m) > 160 {
		m = m[:157] + "..."
	}
	return m
}
