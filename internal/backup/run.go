package backup

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"filippo.io/age"

	"hearth/internal/audit"
	"hearth/internal/backup/restic"
	"hearth/internal/db/store"
	"hearth/internal/jobs"
	hmail "hearth/internal/mail"
	"hearth/internal/notifications"
)

// RunReport is what one backup did, kept on its backup_runs row.
type RunReport struct {
	Run     string    `json:"run"`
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

// runJob is the queued run (nightly or "Back up now").
func (s *Service) runJob(ctx context.Context, raw json.RawMessage) error {
	var p struct {
		By *int64 `json:"by"`
	}
	_ = json.Unmarshal(raw, &p)
	_, err := s.Run(ctx, p.By)
	if errors.Is(err, ErrNoTarget) || errors.Is(err, ErrOff) {
		return jobs.Permanent(err)
	}
	return err
}

// Run makes one backup now: every part, the master key's copy, the
// manifest, then the retention policy. by is the admin who asked (nil:
// the schedule).
func (s *Service) Run(ctx context.Context, by *int64) (RunReport, error) {
	started := s.d.Now()
	rep := RunReport{Run: newRunID(started)}
	row, err := store.New(s.d.Pool).StartBackupRun(ctx, store.StartBackupRunParams{Kind: "backup", ByUser: by, RunRef: rep.Run})
	if err != nil {
		return rep, err
	}
	runErr := s.run(ctx, started, &rep)
	rep.Seconds = s.d.Now().Sub(started).Seconds()
	runErr = stopped(ctx, runErr)
	s.finish(ctx, row.ID, rep.Run, rep, runErr)
	if runErr != nil && !errors.Is(runErr, errStopped) {
		s.tellFailure(ctx, "backup", "The backup failed: "+short(runErr))
	}
	return rep, runErr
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

func (s *Service) run(ctx context.Context, started time.Time, rep *RunReport) error {
	l, data, keys, err := s.repos(ctx)
	if err != nil {
		return err
	}
	defer data.close()
	defer keys.close()
	if err := prepare(ctx, data.repo, keys.repo); err != nil {
		return err
	}
	m := Manifest{Format: ManifestFormat, Run: rep.Run, Started: started.UTC(), Release: s.d.Release}
	tags := func(part string) []string { return []string{"hearth", "run=" + rep.Run, "part=" + part} }
	for _, p := range s.parts {
		rec, err := s.backupPart(ctx, data.repo, p, tags(p.Name))
		if err != nil {
			return fmt.Errorf("%s: %w", p.Title, err)
		}
		if p.Name == partDatabase {
			// Its tables go into the manifest once, as its own field.
			m.Database, rec.Summary = s.dbSummary(rec.Summary), nil
		}
		m.Parts = append(m.Parts, rec)
		rep.Parts = append(rep.Parts, rec)
	}
	if err := s.people(ctx, &m); err != nil {
		return err
	}
	if l.row.KeyRecipient != "" {
		if err := s.copyKey(ctx, keys.repo, l.row.KeyRecipient, rep.Run); err != nil {
			return fmt.Errorf("the master key's copy: %w", err)
		}
		m.KeyCopy, rep.KeyCopy = true, true
	}
	if rep.Anchors, err = s.copyAnchors(ctx, keys.repo, rep.Run); err != nil {
		return fmt.Errorf("the audit anchors' copy: %w", err)
	}
	m.Finished = s.d.Now().UTC()
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if _, err := data.repo.Backup(ctx, tags("manifest"), manifestFile, bytes.NewReader(body), nil, nil); err != nil {
		return fmt.Errorf("the manifest: %w", err)
	}
	return s.applyRetention(ctx, l, data.repo, keys.repo, "hearth", rep)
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
		pr.CloseWithError(errors.New("restic stopped"))
		if derr := <-dumpErr; derr != nil {
			return rec, derr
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

// copyKey keeps the master key, encrypted to the admin's age key, in the
// keys repository.
func (s *Service) copyKey(ctx context.Context, repo restic.Repo, recipient, run string) error {
	rcp, err := age.ParseX25519Recipient(recipient)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, rcp)
	if err != nil {
		return err
	}
	// Written as MASTER_KEY_FILE holds it: hex, one line.
	if _, err := io.WriteString(w, hex.EncodeToString(s.d.MasterKey)+"\n"); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	_, err = repo.Backup(ctx, []string{"hearth", "run=" + run, "part=masterkey"}, keyFile, &buf, nil, nil)
	return err
}

// keyFile is the key copy's stream name.
const keyFile = "/master.key.age"

// anchorsFile is the audit anchors' stream name in the keys repository.
const anchorsFile = "/audit-anchors.json"

// copyAnchors keeps every day anchor of the audit log's hash chain in the
// keys repository: outside the database, so a chain rewritten in the
// database no longer matches the anchors backed up before. Not encrypted
// beyond the repository (hashes reveal nothing); nothing to copy before
// the first anchor.
func (s *Service) copyAnchors(ctx context.Context, repo restic.Repo, run string) (int, error) {
	anchors, err := audit.ListAnchors(ctx, s.d.Pool)
	if err != nil || len(anchors) == 0 {
		return 0, err
	}
	body, err := json.Marshal(anchors)
	if err != nil {
		return 0, err
	}
	_, err = repo.Backup(ctx, []string{"hearth", "run=" + run, "part=auditanchors"}, anchorsFile, bytes.NewReader(body), nil, nil)
	return len(anchors), err
}

// pruneEvery is how often forgotten runs' data is freed (prune rewrites
// packs: weekly is plenty).
const pruneEvery = 6 * 24 * time.Hour

// applyRetention forgets the runs the policy does not keep (and parts of
// runs that never finished), and prunes once a week. tag is whose runs:
// Hearth's own ("hearth") or the mail's (mailTag); each counts alone.
func (s *Service) applyRetention(ctx context.Context, l loaded, data, keys restic.Repo, tag string, rep *RunReport) error {
	all, err := data.Snapshots(ctx, tag)
	if err != nil {
		return err
	}
	var finished []runTime
	for _, sn := range all {
		if p := sn.Tag("part"); p == "manifest" || p == mailManifest {
			finished = append(finished, runTime{ID: sn.Tag("run"), At: sn.Time})
		}
	}
	keep := keepRuns(finished, Policy{Daily: int(l.row.KeepDaily), Weekly: int(l.row.KeepWeekly), Monthly: int(l.row.KeepMonthly),
		Yearly: int(l.row.KeepYearly)}, s.d.Zone)
	keep[rep.Run] = true
	rep.Kept = len(keep)
	var drop []string
	for _, sn := range all {
		if !keep[sn.Tag("run")] {
			drop = append(drop, sn.ID)
		}
	}
	if err := data.Forget(ctx, drop); err != nil {
		return err
	}
	rep.Forgotten = len(drop)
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
	last := l.row.LastPruneAt
	if len(drop)+len(dropKeys) > 0 && (last == nil || s.d.Now().Sub(*last) > pruneEvery) {
		for _, r := range []restic.Repo{data, keys} {
			if err := r.Prune(ctx); err != nil {
				return err
			}
		}
		rep.Pruned = true
		return store.New(s.d.Pool).SetBackupPruned(ctx)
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
// before this one of the same kind failed too (one notice per stretch of
// failures).
func (s *Service) tellFailure(ctx context.Context, kind, text string) {
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	q := store.New(s.d.Pool)
	runs, err := q.BackupRuns(fctx, store.BackupRunsParams{Kinds: []string{kind}, Lim: 2})
	if err == nil && len(runs) == 2 && runs[1].State == "failed" && runs[1].Error != errStopped.Error() {
		return
	}
	s.mailAdmins(fctx, text)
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
