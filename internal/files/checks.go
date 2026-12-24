package files

// The background checks: files accepted in background mode wait in
// file_scans (state pending, durable: a restart loses nothing) and are
// checked one file per job in the scheduler's job lanes (internal/jobs;
// internal/app scanner.go registers them, enqueues a job for every upload
// through the hook given by SetScanHooks, and puts every waiting file back
// on the lanes every minute and when the scanner answers again). Small
// files go first, so a document never waits behind a long video, and the
// lane's width bounds how many scans run at once against clamd
// (docs/decisions.md). A check with no verdict (the scanner
// away) fails its job, which the scheduler retries with a growing wait.
//
// The file is everyone's from the moment it is stored: a check only adds
// a warning when it finds something (findings.go).

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/events"
)

// checkLease is how long Administration counts a check as under way (the
// scheduler's own lease guards the job).
const checkLease = 30 * time.Minute

// PendingCheck is a file waiting for its check, for the scheduler.
type PendingCheck struct {
	FileID int64
	Size   int64
}

// PendingChecks lists files waiting for a check, the oldest first, at most
// limit: the sweep and the scanner's return put them (back) on the lanes.
func (s *Service) PendingChecks(ctx context.Context, limit int32) ([]PendingCheck, error) {
	rows, err := store.New(s.pool).PendingScans(ctx, limit)
	if err != nil {
		return nil, err
	}
	out := make([]PendingCheck, len(rows))
	for i, r := range rows {
		out[i] = PendingCheck{FileID: r.FileID, Size: r.Size}
	}
	return out, nil
}

// CheckFile checks every content of one file still waiting (its current
// content, and an old version replaced before its check), and looks again
// until none waits, so a content written while a check ran is not left
// behind by this file's job. An error means a content got no verdict: the
// job is to be retried.
func (s *Service) CheckFile(ctx context.Context, fileID int64) error {
	if s.scanner == nil {
		return nil
	}
	q := store.New(s.pool)
	for round := 0; round < 10; round++ {
		rows, err := q.PendingScansOf(ctx, fileID)
		if err != nil || len(rows) == 0 {
			return err
		}
		for _, row := range rows {
			if err := s.checkOne(ctx, row); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkOne checks one waiting content and settles it; an error is no
// verdict.
func (s *Service) checkOne(ctx context.Context, row store.FileScan) error {
	q := store.New(s.pool)
	e, err := q.GetEntryByID(ctx, row.FileID)
	if db.NotFound(err) {
		return nil // gone, and its row with it
	}
	if err != nil {
		return err
	}
	set, err := s.ScanSettings(ctx)
	if err != nil {
		return err
	}
	if set.Mode == ScanOff || row.Size > set.MaxBytes {
		s.finishCheck(ctx, row, row.Sha256)
		return nil
	}
	if row.Sha256 != nil {
		if v, ok := s.knownVerdict(ctx, row.Sha256); ok {
			scanRemembered.Inc()
			s.settleCheck(ctx, e, row, row.Sha256, v)
			return nil
		}
	}
	rc, err := s.openContent(ctx, e, row.VersionID)
	if errors.Is(err, ErrNotFound) {
		return q.DropScan(ctx, store.DropScanParams{FileID: row.FileID, VersionID: row.VersionID})
	}
	if err != nil {
		return err
	}
	_ = q.MarkChecking(ctx, store.MarkCheckingParams{FileID: row.FileID, VersionID: row.VersionID, Gen: row.Gen, LeaseSeconds: int32(checkLease.Seconds())})
	h := sha256.New()
	cnt := &counter{}
	v, err := s.scanner.Scan(ctx, io.TeeReader(io.TeeReader(rc, h), cnt))
	rc.Close()
	if err != nil {
		_ = q.UnmarkChecking(context.WithoutCancel(ctx), store.UnmarkCheckingParams{FileID: row.FileID, VersionID: row.VersionID, Gen: row.Gen})
		s.log.WarnContext(ctx, "virus check: no verdict; retried", "file", row.FileID, "err", err)
		return err
	}
	sum := h.Sum(nil)
	s.remember(ctx, sum, cnt.n, v)
	s.settleCheck(ctx, e, row, sum, v)
	return nil
}

// settleCheck acts on a verdict: a finding warned of, or nothing more;
// the check is done either way.
func (s *Service) settleCheck(ctx context.Context, e store.FsEntry, row store.FileScan, sum []byte, v Verdict) {
	if v.Infected {
		s.recordFinding(ctx, e, row.VersionID, sum, v.Signature, "upload")
	} else {
		s.limitsNoted(ctx, e.StorageKey, e.Path, row.Size, v)
	}
	s.finishCheck(ctx, row, sum)
}

// finishCheck marks a check done (unless a newer content came
// meanwhile, which its own check covers). Nothing else changes: the file
// was everyone's from the start.
func (s *Service) finishCheck(ctx context.Context, row store.FileScan, sum []byte) {
	if _, err := store.New(s.pool).FinishScan(ctx, store.FinishScanParams{FileID: row.FileID, VersionID: row.VersionID, Gen: row.Gen, Sha256: sum}); err != nil {
		s.log.WarnContext(ctx, "virus checks: not marked done", "file", row.FileID, "err", err)
	}
}

// openContent opens the bytes a check row is about: a file's current
// content (in its storage, or in the trash), or an old version.
func (s *Service) openContent(ctx context.Context, e store.FsEntry, versionID int64) (io.ReadCloser, error) {
	var (
		rc  io.ReadCloser
		err error
	)
	switch {
	case versionID != 0:
		rc, err = s.primary.Read(ctx, versionPath(e.ID, versionID), 0, -1)
	case strings.HasPrefix(e.StorageKey, "trash:"):
		id, perr := strconv.ParseInt(strings.TrimPrefix(e.StorageKey, "trash:"), 10, 64)
		if perr != nil {
			return nil, ErrNotFound
		}
		rc, err = s.primary.Read(ctx, trashedPath(id, e.Path), 0, -1)
	default:
		b, _, berr := s.backendFor(ctx, e.StorageKey)
		if berr != nil {
			return nil, berr
		}
		rc, err = b.Read(ctx, e.Path, 0, -1)
	}
	if err != nil {
		return nil, mapStorageErr(err)
	}
	return rc, nil
}

// announce sends a file event about e to everyone who sees it (a finding
// marked or dismissed, a file deleted for its finding), so open lists
// show it.
func (s *Service) announce(ctx context.Context, e store.FsEntry, action string) {
	b, _, err := s.backendFor(ctx, e.StorageKey)
	if err != nil {
		return
	}
	l := loc{m: &mount{key: e.StorageKey, backend: b}, inner: e.Path, user: "/" + e.Path}
	u := s.ownerUser(ctx, e.StorageKey)
	who := s.audience(ctx, u, l, &e)
	if s.hub != nil {
		if err := s.hub.Publish(ctx, who, nil, events.Files, FileEvent{Action: action, FileID: e.ID, Name: e.Name}); err != nil {
			s.log.WarnContext(ctx, "file event not sent", "err", err)
		}
	}
}

// ownerUser is whose a storage is, as a User: a home's owner; nobody for
// other storages (team folders, libraries), whose observers look at the
// storage, not the person.
func (s *Service) ownerUser(ctx context.Context, key string) User {
	if id, ok := homeOwner(key); ok {
		if row, err := store.New(s.pool).GetUser(ctx, id); err == nil {
			return User{ID: id, Username: row.Username}
		}
		return User{ID: id}
	}
	return User{}
}

// homeOwner is the user id of a home storage key ("home:5").
func homeOwner(key string) (int64, bool) {
	kind, idText, _ := strings.Cut(key, ":")
	if kind != "home" {
		return 0, false
	}
	id, err := strconv.ParseInt(idText, 10, 64)
	return id, err == nil
}

// counter counts bytes.
type counter struct{ n int64 }

func (c *counter) Write(p []byte) (int, error) { c.n += int64(len(p)); return len(p), nil }

// carryScans records the checked contents a copy (or a move to another
// storage, which makes new files) brought to dst, so the new files are
// found again by the rescans as the old ones are.
func (s *Service) carryScans(ctx context.Context, dst loc, known []store.ScansUnderRow) {
	if len(known) == 0 {
		return
	}
	p := store.PutScansAtParams{StorageKey: dst.m.key}
	for _, k := range known {
		p.Paths, p.Sizes, p.Shas = append(p.Paths, dst.inner+k.Rel), append(p.Sizes, k.Size), append(p.Shas, k.Sha256)
	}
	if err := store.New(s.pool).PutScansAt(context.WithoutCancel(ctx), p); err != nil {
		s.log.WarnContext(ctx, "virus scan: a copy's checked contents not recorded", "err", err)
	}
}
