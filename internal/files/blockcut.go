package files

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"hearth/internal/blocks"
	"hearth/internal/db"
	"hearth/internal/db/store"
)

// Cutting files that arrived whole (docs/sync-api.md 21.9): a file of the
// primary store that should have a manifest and has none (written by
// WebDAV, the web app, Office, an import, section 9 or 10 of the sync
// API, or found and hashed by the hash job) is read once and cut by
// `cdc1`, off every request's path. internal/app runs CutFile on a job
// lane: QueueUncut puts the backlog there (paused while the machine is
// busy, and read at the hash job's byte rate), a manifest request puts
// the file it waits for ahead of it.
//
// A manifest is stored only for bytes that are the file's recorded hash:
// the file is opened together with its row (openEntry, the place held
// shared), cut and hashed whole in one pass, and its manifest kept only if
// the whole is the row's hash. It is kept for that file at that hash, so
// it can never describe other bytes than those.

// cuts is the cutting job's state in this process.
type cuts struct {
	// queue puts files on the cutting lanes (internal/app); nil in tests
	// that run no jobs.
	queue func(ctx context.Context, ids []int64, waiting bool) error
	// chunksMax is the most chunks a manifest may hold (blocks.ChunksMax;
	// the tests lower it to reach `large` without a 50 GiB file).
	chunksMax int

	mu sync.Mutex
	// after is the last id the backlog's walk looked at.
	after int64
}

func newCuts() *cuts { return &cuts{chunksMax: blocks.ChunksMax} }

// SetCutJobs installs how files are put on the cutting lane (internal/
// app): waiting says someone waits for the manifest (ahead of the
// backlog).
func (s *Service) SetCutJobs(queue func(ctx context.Context, ids []int64, waiting bool) error) {
	s.cuts.queue = queue
}

// queueCut puts files on the cutting lane. A failure is logged, not
// returned: the backlog's walk finds the file again.
func (s *Service) queueCut(ctx context.Context, ids []int64, waiting bool) {
	if s.cuts.queue == nil || len(ids) == 0 {
		return
	}
	if err := s.cuts.queue(context.WithoutCancel(ctx), ids, waiting); err != nil {
		s.log.WarnContext(ctx, "files: files were not queued for cutting; the next walk queues them", "files", len(ids), "err", err)
	}
}

// uncutBatch is how many files one walk of the backlog queues at most.
const uncutBatch = 500

// QueueUncut puts the next files without a manifest on the cutting lane,
// in id order, beginning again at the lowest once the end is reached (as
// the hash job walks its files). It gives how many it queued.
func (s *Service) QueueUncut(ctx context.Context) (int, error) {
	c := s.cuts
	c.mu.Lock()
	after := c.after
	c.mu.Unlock()
	rows, err := store.New(s.pool).UncutFiles(ctx, store.UncutFilesParams{After: after, Kinds: hashKinds, Lim: uncutBatch})
	if err != nil {
		return 0, err
	}
	var ids []int64
	for _, r := range rows {
		after = r.ID
		// Files of end-to-end folders are never cut; left out here so
		// that they are not queued at every walk.
		if m, err := s.e2eeRoot(ctx, r.StorageKey, r.Path); err != nil {
			return 0, err
		} else if m != nil {
			continue
		}
		ids = append(ids, r.ID)
	}
	if len(rows) < uncutBatch {
		after = 0 // the end: the next walk begins again
	}
	c.mu.Lock()
	c.after = after
	c.mu.Unlock()
	s.queueCut(ctx, ids, false)
	return len(ids), nil
}

// CutFile cuts the file with this id and keeps its manifest, if it should
// have one and has none. A file that is gone, changed while it was read,
// or not one that is cut is no error: there is nothing to do. It stops
// when ctx ends (a deploy), leaving nothing behind. rate, when not 0, is
// the most bytes a second it reads: the backlog is read as slowly as the
// hash job reads (SYNC_HASH_MB_PER_S); a manifest someone waits for is
// not held back.
func (s *Service) CutFile(ctx context.Context, id, rate int64) error {
	q := store.New(s.pool)
	row, err := q.GetEntryByID(ctx, id)
	if db.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if skip, err := s.cutNotDue(ctx, row); skip || err != nil {
		return err
	}
	b, _, err := s.backendFor(ctx, row.StorageKey)
	if err != nil {
		return err
	}
	f, e, err := s.openEntry(ctx, row.StorageKey, b, row.Path, row.ID)
	if err != nil {
		if errors.Is(err, errElsewhere) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrIsDir) {
			return nil // moved or gone meanwhile: found again where it is
		}
		return err
	}
	defer f.Close()
	// The row the bytes were opened with decides (it may be newer).
	if skip, err := s.cutNotDue(ctx, e); skip || err != nil {
		return err
	}
	var src io.Reader = f
	if rate > 0 {
		src = &paced{r: f, rate: rate, ctx: ctx, start: time.Now()}
	}
	m, n, tooMany, err := cutStream(ctx, src, s.cuts.chunksMax)
	if err != nil {
		return err
	}
	s.crash("blocks:cut")
	// What is kept instead of a manifest carries the row's size and hash.
	mark := ""
	switch {
	case tooMany:
		mark = markLarge
	case n != e.Size || !bytes.Equal(m.Hash[:], e.ContentHash):
		// Not the bytes of the recorded hash (changed behind Hearth's
		// back): no manifest; the scanner's and the hash job's to put
		// right. Remembered, so that the file is not read again until its
		// row's hash changes, and every instance answers `hash_unknown`.
		mark = markMismatch
		s.log.WarnContext(ctx, "files: a file's bytes are not its recorded hash; no manifest is kept for it", "file", e.ID)
	}
	if mark != "" {
		m = blocks.Manifest{Size: e.Size}
		copy(m.Hash[:], e.ContentHash)
	}
	return s.addManifest(ctx, e.ID, e.StorageKey, m, mark)
}

// cutNotDue says whether row needs no cutting: not a file that has a
// manifest by rule, or one that has its manifest (or what a cut found
// instead) already. Another file with the same bytes having one changes
// nothing: each file is cut from its own bytes (blocks.go says why).
func (s *Service) cutNotDue(ctx context.Context, row store.FsEntry) (bool, error) {
	if row.IsDir {
		return true, nil
	}
	if reason, err := s.uncuttable(ctx, row); err != nil || reason != "" {
		return true, err
	}
	return store.New(s.pool).HasManifest(ctx, store.HasManifestParams{FileID: row.ID, ContentHash: row.ContentHash, StorageKey: row.StorageKey})
}

// cutStream reads r to its end and cuts it: the manifest and the bytes
// read. tooMany: it has more than max chunks (reading stopped there). The
// memory it takes is its read buffer and the manifest's lists.
func cutStream(ctx context.Context, r io.Reader, max int) (m blocks.Manifest, n int64, tooMany bool, err error) {
	b := blocks.NewBuilder()
	buf := make([]byte, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return m, n, false, err
		}
		k, rerr := r.Read(buf)
		if k > 0 {
			_, _ = b.Write(buf[:k])
			n += int64(k)
			if b.Chunks() > max {
				return m, n, true, nil
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return m, n, false, mapStorageErr(rerr)
		}
	}
	m = b.Manifest()
	return m, n, len(m.Sizes) > max, nil
}
