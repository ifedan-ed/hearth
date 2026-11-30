package app

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/files"
	"hearth/internal/jobs"
	"hearth/internal/notifications"
	"hearth/internal/scan"
)

// clamd adapts internal/scan to the files service's scanner, and tells the
// watch every outcome (clamd's "too large" is an answer, so it counts as
// answering; a stream the files service ended itself, ErrScanSkipped,
// says nothing about clamd).
type clamd struct {
	s     *scan.Scanner
	watch *scan.Watch
}

func (c clamd) Scan(ctx context.Context, r io.Reader) (files.Verdict, error) {
	res, err := c.s.Scan(ctx, r)
	if ctx.Err() == nil && !errors.Is(err, files.ErrScanSkipped) {
		// An upload cancelled by its sender says nothing about clamd.
		c.watch.Observe(err)
	}
	if err != nil {
		return files.Verdict{}, err
	}
	switch res.Status {
	case scan.Infected:
		return files.Verdict{Infected: true, Signature: res.Signature}, nil
	case scan.LimitsHit:
		return files.Verdict{LimitsHit: true, Signature: res.Signature}, nil
	case scan.TooLarge:
		return files.Verdict{LimitsHit: true, TooLong: true, Signature: "StreamMaxLength"}, nil
	}
	return files.Verdict{}, nil
}

func (c clamd) Down() bool { return c.watch.Down() }

func (c clamd) DBVersion(ctx context.Context) (int, error) { return c.watch.DBVersion(ctx) }

// scannerProbeEvery is how often the watch PINGs an idle clamd: often
// enough that the banner clears within seconds of clamd's return.
const scannerProbeEvery = 10 * time.Second

// openScanner makes the scanner and its watch, whose outage and recovery
// reach the admins: a banner in their open tabs (events.Scanner) and one
// notification per outage (under the bell, and on their phones).
func (a *App) openScanner() clamd {
	cfg := a.Config.Scan
	s := scan.New(cfg.Address, cfg.Timeout)
	w := scan.NewWatch(s, cfg.RetryFor, scannerProbeEvery, a.Log)
	w.OnOutage = func(ctx context.Context, _ time.Time) {
		ids := a.tellAdmins(ctx, true)
		text := "The virus scanner is not answering: uploads are refused"
		if set, err := a.Files.ScanSettings(ctx); err == nil && set.Mode == files.ScanBackground {
			text = "The virus scanner is not answering: new files are checked when it is back"
		}
		for _, id := range ids {
			announce, err := a.notes.Notify(ctx, nil, id, notifications.KindServer, text, "/admin/scan")
			if err != nil {
				a.Log.ErrorContext(ctx, "virus scanner outage: admin not notified", "user", id, "err", err)
				continue
			}
			announce()
		}
	}
	w.OnRecover = func(ctx context.Context, _ time.Duration) {
		a.tellAdmins(ctx, false)
		// Checks that waited for clamd go now, not after their backoff.
		if err := a.queueWaiting(ctx); err != nil {
			a.Log.WarnContext(ctx, "virus checks not resumed", "err", err)
		}
	}
	w.OnSignatures = func(ctx context.Context, _ int) {
		if err := a.queueRescans(ctx); err != nil {
			a.Log.WarnContext(ctx, "virus rescans not queued", "err", err)
		}
	}
	a.ScanWatch = w
	return clamd{s: s, watch: w}
}

// tellAdmins sends events.Scanner to every active admin's tabs and returns
// who they are.
func (a *App) tellAdmins(ctx context.Context, down bool) []int64 {
	ids, err := store.New(a.Pool).ActiveAdminIDs(ctx)
	if err != nil {
		a.Log.ErrorContext(ctx, "virus scanner state: admins not found", "err", err)
		return nil
	}
	if err := a.Hub.Publish(ctx, ids, nil, events.Scanner, map[string]bool{"down": down}); err != nil {
		a.Log.WarnContext(ctx, "virus scanner state: admins' tabs not told", "err", err)
	}
	return ids
}

// The scan's jobs, in the scheduler's lanes (internal/jobs lanes.go;
// docs/decisions.md, "The virus scan in the background"): one job per
// file waiting for its check, keyed by the file, so a file is checked by
// one job at a time. One lane, virus, three at once: clamd has four
// threads and one is always left for strict mode's uploads. Inside it a
// file up to smallBytes goes before larger ones (a higher priority), so a
// document never queues behind long files while a place is free, and
// three large files at once use the whole pool when nothing small waits.
// The rescans come last, at the bulk priority, which the lane pauses
// while the server is busy and caps per minute.
const (
	laneVirus   = "virus"
	kindCheck   = "files.virus_check"
	kindRescan  = "files.virus_rescan"
	kindSweep   = "files.virus_sweep"
	kindRolling = "files.virus_rescan_rolling"
	// virusWidth is how many scans the background runs at once.
	virusWidth = 3
	// smallBytes: files up to this size are checked first. An ordinary
	// document with pictures (30 MB) is small; a long recording is not.
	smallBytes int64 = 64 << 20
	// The priorities inside the lane: small files, then large, then the
	// rescans' backlog.
	prioritySmall = jobs.PriorityNormal + 10
	priorityLarge = jobs.PriorityNormal
	// A check is never given up: it waits for clamd, retried with the
	// scheduler's backoff (at most an hour apart), and the file stays held.
	checkAttempts = 100000
)

// checkJob and rescanJob are the jobs' payloads.
type checkJob struct {
	File int64 `json:"file"`
}

type rescanJob struct {
	SHA256 string `json:"sha256"`
}

// registerScanJobs adds the lanes and kinds, and ties the files service to
// them and to the notifications. Waiting files are put (back) on the lanes
// by every upload, every minute (the sweep: a file whose job was taken in
// the instant before its new content arrived) and when clamd answers
// again; rescans when clamd loads newer signatures, and every six hours
// for the rolling schedule.
func (a *App) registerScanJobs(night jobs.Hours) {
	rate := jobs.DayNight{Day: 60, Night: 240, Window: night}
	a.Jobs.AddLane(jobs.Lane{Name: laneVirus, Width: virusWidth, Rate: rate.At})
	check := func(ctx context.Context, raw json.RawMessage) error {
		var j checkJob
		if err := json.Unmarshal(raw, &j); err != nil {
			return jobs.Permanent(err)
		}
		return a.Files.CheckFile(ctx, j.File)
	}
	a.Jobs.Register(jobs.Kind{Name: kindCheck, Lane: laneVirus, Forget: true, MaxAttempts: checkAttempts, Timeout: 30 * time.Minute, Handler: check})
	a.Jobs.Register(jobs.Kind{Name: kindRescan, Lane: laneVirus, Forget: true, MaxAttempts: 20, Handler: func(ctx context.Context, raw json.RawMessage) error {
		var j rescanJob
		if err := json.Unmarshal(raw, &j); err != nil {
			return jobs.Permanent(err)
		}
		sum, err := hex.DecodeString(j.SHA256)
		if err != nil {
			return jobs.Permanent(err)
		}
		_, err = a.Files.Rescan(ctx, sum)
		return err
	}})
	a.Jobs.Register(jobs.Kind{Name: kindSweep, Every: time.Minute, Timeout: time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		return a.queueWaiting(ctx)
	}})
	a.Jobs.Register(jobs.Kind{Name: kindRolling, Every: 6 * time.Hour, Timeout: 5 * time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		return a.queueRescans(ctx)
	}})
	a.Files.SetScanHooks(a.queueCheck, a.tellDetection)
}

// priorityOf is a check's priority by the file's size.
func priorityOf(size int64) int {
	if size > smallBytes {
		return priorityLarge
	}
	return prioritySmall
}

// queueCheck puts one file's check on the lane.
func (a *App) queueCheck(ctx context.Context, fileID, size int64) {
	if _, err := a.Jobs.EnqueueAt(context.WithoutCancel(ctx), kindCheck, strconv.FormatInt(fileID, 10), checkJob{File: fileID}, time.Now(), priorityOf(size)); err != nil {
		// The sweep puts it on the lane within a minute.
		a.Log.WarnContext(ctx, "virus check not queued", "file", fileID, "err", err)
	}
}

// queueWaiting puts every waiting file (back) on the lane, due now: a
// keyed job already waiting is moved, not doubled.
func (a *App) queueWaiting(ctx context.Context) error {
	waiting, err := a.Files.PendingChecks(ctx, 10000)
	if err != nil {
		return err
	}
	byPriority := map[int][]jobs.Batch{}
	for _, p := range waiting {
		pr := priorityOf(p.Size)
		byPriority[pr] = append(byPriority[pr], jobs.Batch{Key: strconv.FormatInt(p.FileID, 10), Payload: checkJob{File: p.FileID}})
	}
	for pr, items := range byPriority {
		if err := a.Jobs.EnqueueMany(ctx, kindCheck, pr, items); err != nil {
			return err
		}
	}
	return nil
}

// queueRescans puts the contents due for a rescan on the lane at the
// bulk priority.
func (a *App) queueRescans(ctx context.Context) error {
	due, err := a.Files.RescanDue(ctx, 100000)
	if err != nil || len(due) == 0 {
		return err
	}
	items := make([]jobs.Batch, len(due))
	for i, sum := range due {
		h := hex.EncodeToString(sum)
		items[i] = jobs.Batch{Key: h, Payload: rescanJob{SHA256: h}}
	}
	a.Log.InfoContext(ctx, "virus rescans queued", "contents", len(items))
	return a.Jobs.EnqueueMany(ctx, kindRescan, jobs.PriorityBulk, items)
}

// tellDetection tells a finding's owner and every admin, under the bell
// and on their phones. The file stays where it is: the notification says
// what was found and where to act.
func (a *App) tellDetection(ctx context.Context, d files.Detection) {
	if d.OwnerID != nil {
		a.notify(ctx, *d.OwnerID, notifications.KindSecurity, "A virus was found in "+d.Name, "/files")
	}
	ids, err := store.New(a.Pool).ActiveAdminIDs(ctx)
	if err != nil {
		a.Log.ErrorContext(ctx, "virus found: admins not found", "err", err)
		return
	}
	for _, id := range ids {
		if d.OwnerID != nil && id == *d.OwnerID {
			continue
		}
		a.notify(ctx, id, notifications.KindServer, "A virus was found in "+d.Name+" ("+d.Signature+")", "/admin/scan#f"+strconv.FormatInt(d.FindingID, 10))
	}
}

func (a *App) notify(ctx context.Context, user int64, kind, text, link string) {
	announce, err := a.notes.Notify(ctx, nil, user, kind, text, link)
	if err != nil {
		a.Log.ErrorContext(ctx, "virus found: not notified", "user", user, "err", err)
		return
	}
	announce()
}
