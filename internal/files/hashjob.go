package files

import (
	"context"
	"crypto/sha256"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"hearth/internal/db"
	"hearth/internal/db/store"
)

// The background hashing (docs/sync-api.md 18.2): files written before
// hashes were kept, or changed behind Hearth's back, have no content hash
// until this job reads them. It reads slowly (a byte rate, and not at all
// while the machine is busy by loadwait's rule), one file at a time, in
// id order, and keeps its place in memory: a restart begins again at the lowest id without a
// hash, which the index fs_entries_unhashed finds at once, so nothing is
// read twice. A hash found is stored only if the file is still as it was
// when its bytes were read (writes.go, SetFoundHash), with the storage's
// next number and the same etag.
//
// Only the primary store is read: hashing external or remote storage
// means reading every file from the far side, which the contract keeps off
// unless a mount asks for it (a setting not built yet: such files keep
// hash null, and clients verify their downloads by size and etag).

// hashKinds are the storage kinds the job reads (the primary store).
var hashKinds = []string{"home", "tf", "lib"}

var unhashedGauge = promauto.NewGauge(prometheus.GaugeOpts{Name: "hearth_files_unhashed",
	Help: "Files of the primary store whose content hash is not known yet (the background hashing reads them)."})

// Hasher is the background hashing's state between runs.
type Hasher struct {
	s *Service
	// rate is the most bytes a second it reads.
	rate int64
	// busy says the machine has no room now (the job waits).
	busy func() bool

	mu    sync.Mutex
	after int64 // the last id looked at
}

// NewHasher makes the job; rate is bytes a second (SYNC_HASH_MB_PER_S).
// busy nil: the machine's load average against its CPUs (Busy).
func (s *Service) NewHasher(rate int64, busy func() bool) *Hasher {
	if busy == nil {
		busy = Busy
	}
	return &Hasher{s: s, rate: rate, busy: busy}
}

// HashRun is what one run did.
type HashRun struct {
	Files     int   // hashes stored
	Bytes     int64 // bytes read
	Skipped   int   // files that changed while read, or could not be read
	Remaining int64 // files of the primary store still without a hash
}

// Run hashes files for at most budget, then stops (the next run goes on).
func (h *Hasher) Run(ctx context.Context, budget time.Duration) (HashRun, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var run HashRun
	end := time.Now().Add(budget)
	q := store.New(h.s.pool)
	for time.Now().Before(end) && ctx.Err() == nil {
		rows, err := q.UnhashedFiles(ctx, store.UnhashedFilesParams{After: h.after, Kinds: hashKinds, Lim: 50})
		if err != nil {
			return run, err
		}
		if len(rows) == 0 {
			h.after = 0 // the end: start again (only files that failed are left)
			break
		}
		for _, r := range rows {
			if !time.Now().Before(end) || ctx.Err() != nil {
				break
			}
			if err := h.waitForRoom(ctx, end); err != nil {
				break
			}
			h.after = r.ID
			n, ok, err := h.hashOne(ctx, r)
			run.Bytes += n
			if err != nil {
				return run, err
			}
			if ok {
				run.Files++
			} else {
				run.Skipped++
			}
		}
	}
	left, err := q.UnhashedCount(ctx, hashKinds)
	if err != nil {
		return run, err
	}
	unhashedGauge.Set(float64(left))
	run.Remaining = left
	return run, nil
}

// waitForRoom waits while the machine is busy, until end.
func (h *Hasher) waitForRoom(ctx context.Context, end time.Time) error {
	for h.busy() {
		if !time.Now().Add(5 * time.Second).Before(end) {
			return context.DeadlineExceeded
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	return nil
}

// hashOne reads one file and stores its hash if nothing changed it
// meanwhile. ok false: skipped (changed, gone, or unreadable: the scanner
// corrects the cache, and the next pass tries again). Only a database
// failure is an error.
//
// Why the hash stored is never stale: the bytes are opened together with
// the row (openEntry, the place held shared), so they are the bytes of
// the etag read; and the hash is stored only while the row still has that
// etag, size and time and no hash (SetFoundHash, one statement). Every
// write of content renews the etag in the transaction that records it.
func (h *Hasher) hashOne(ctx context.Context, r store.UnhashedFilesRow) (int64, bool, error) {
	b, _, err := h.s.backendFor(ctx, r.StorageKey)
	if err != nil {
		return 0, false, nil
	}
	f, e, err := h.s.openEntry(ctx, r.StorageKey, b, r.Path, r.ID)
	if err != nil {
		return 0, false, nil
	}
	sum := sha256.New()
	n, err := io.Copy(sum, &paced{r: f, rate: h.rate, ctx: ctx, start: time.Now()})
	f.Close()
	if err != nil || n != e.Size {
		return n, false, nil
	}
	res, err := store.New(h.s.pool).SetFoundHash(ctx, store.SetFoundHashParams{ID: e.ID, Etag: e.Etag, Size: e.Size, Mtime: e.Mtime,
		ContentHash: sum.Sum(nil)})
	if db.NotFound(err) {
		return n, false, nil // changed meanwhile
	}
	if err != nil {
		return n, false, err
	}
	h.s.numbered(res.StorageKey, res.ChangeSeq)
	return n, true, nil
}

// paced reads no faster than rate bytes a second.
type paced struct {
	r     io.Reader
	rate  int64
	ctx   context.Context
	start time.Time
	read  int64
}

func (p *paced) Read(b []byte) (int, error) {
	if len(b) > 256<<10 {
		b = b[:256<<10]
	}
	n, err := p.r.Read(b)
	p.read += int64(n)
	if p.rate > 0 {
		due := p.start.Add(time.Duration(float64(p.read) / float64(p.rate) * float64(time.Second)))
		if wait := time.Until(due); wait > 0 {
			select {
			case <-p.ctx.Done():
				return n, p.ctx.Err()
			case <-time.After(wait):
			}
		}
	}
	return n, err
}

// Busy says the machine has no room for background reading: its
// one-minute load average is at or above four times its CPU count, the
// rule of the server's loadwait for every heavy job (a stricter rule, the
// CPU count itself, kept the job waiting for good on Hearth's shared
// server, whose load stays above that). The byte rate keeps it light
// below that. Unknown (no /proc): not busy.
func Busy() bool {
	raw, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return false
	}
	first, _, _ := strings.Cut(string(raw), " ")
	load, err := strconv.ParseFloat(first, 64)
	return err == nil && load >= 4*float64(runtime.NumCPU())
}

// UnhashedCount is how many files of the primary store have no hash yet:
// the admin figure that says when the job is done.
func (s *Service) UnhashedCount(ctx context.Context) (int64, error) {
	return store.New(s.pool).UnhashedCount(ctx, hashKinds)
}
