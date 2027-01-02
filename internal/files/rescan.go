package files

// Rescans: contents judged clean are checked again under newer
// signatures, in the background, at low priority, so a file that turns
// out infected later is warned of like any finding (docs/decisions.md,
// "Rescans").
//
// freshclam looks four times a day and the database changes about once a
// day; scanning everything each time would cost a full read of the store
// per day for findings that are rare. So, on each new database:
//
//   - contents seen in the last recentWindow days, the newest first and
//     those of shared files before others, are checked again at once:
//     new signatures mostly follow new threats, which arrive as new files;
//   - everything older is checked again on a slow rolling schedule, the
//     verdicts older than rollingAge first, so the whole store is covered
//     about once a month.
//
// One scan at a time, never while uploads wait for their checks, and
// resting as long as each scan took (at most half of one clamd thread),
// so the rescans never slow the app (measured in docs/performance.md).

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
)

const (
	recentWindow = 7 * 24 * time.Hour
	rollingAge   = 30 * 24 * time.Hour
)

// RescanDue lists contents to check again under the current signature
// database (see the file's comment), at most limit: the scheduler puts
// each on the bulk lane.
func (s *Service) RescanDue(ctx context.Context, limit int32) ([][]byte, error) {
	if s.scanner == nil {
		return nil, nil
	}
	set, err := s.ScanSettings(ctx)
	if err != nil || set.Mode == ScanOff {
		return nil, err
	}
	dbv, err := s.scanner.DBVersion(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	return store.New(s.pool).RescanDue(ctx, store.RescanDueParams{DbVersion: int32(dbv), SeenSince: now.Add(-recentWindow),
		ScannedBefore: now.Add(-rollingAge), Lim: limit})
}

// Rescan checks one content again (a job of the bulk lane); found says a
// virus was found and every file with the content warned of. An error
// is no verdict: the job is retried.
func (s *Service) Rescan(ctx context.Context, sum []byte) (bool, error) {
	if s.scanner == nil {
		return false, nil
	}
	return s.rescanContent(ctx, sum)
}

// rescanContent checks one content again, read from a file that has it,
// and warns of every file with it when it is found infected now. A
// content no file has any more is forgotten.
func (s *Service) rescanContent(ctx context.Context, sum []byte) (bool, error) {
	q := store.New(s.pool)
	rows, err := q.ScansWithSha(ctx, sum)
	if err != nil {
		return false, err
	}
	var unread error // a file that has it could not be read
	for _, row := range rows {
		e, err := q.GetEntryByID(ctx, row.FileID)
		if db.NotFound(err) {
			continue
		}
		if err != nil {
			return false, err
		}
		rc, err := s.openContent(ctx, e, row.VersionID)
		if err != nil {
			if !errors.Is(err, ErrNotFound) {
				unread = err
			}
			continue
		}
		h := sha256.New()
		cnt := &counter{}
		v, err := s.scanner.Scan(ctx, io.TeeReader(io.TeeReader(rc, h), cnt))
		rc.Close()
		if err != nil {
			return false, err
		}
		if string(h.Sum(nil)) != string(sum) {
			// The file changed since; its own check covers its content.
			_ = q.DropScan(ctx, store.DropScanParams{FileID: row.FileID, VersionID: row.VersionID})
			continue
		}
		s.remember(ctx, sum, cnt.n, v)
		if !v.Infected {
			return false, nil
		}
		for _, r := range rows {
			fe, err := q.GetEntryByID(ctx, r.FileID)
			if err != nil {
				continue
			}
			s.recordFinding(ctx, fe, r.VersionID, sum, v.Signature, "rescan")
		}
		return true, nil
	}
	if unread != nil {
		return false, unread // no verdict: tried again
	}
	// No file has this content any more.
	return false, q.ForgetVerdict(ctx, sum)
}
