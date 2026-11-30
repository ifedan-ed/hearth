package files

// The virus scan at write time: every write is read once, through the
// content hash (SHA-256, kept for sync), the media recogniser and a byte
// count, and in strict mode
// also streamed to clamd as it arrives. When the last byte is stored the
// content is settled by what is cheapest first: scanning off; longer than
// the largest file to scan; a picture, video or sound by its content; a
// verdict already given for these bytes. Only what is left is scanned:
// in strict mode now, before the upload is answered; in background mode
// by the checks (checks.go), the file readable by everyone meanwhile and
// a finding warned of (findings.go).

import (
	"context"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/scan/media"
)

// content watches the bytes of one write go by.
type content struct {
	set ScanSettings
	// hash is Write's content hash, fed the same bytes before this.
	hash  hash.Hash
	sniff media.Sniffer
	n     int64
	// feed is clamd's stream in strict mode (nil otherwise).
	feed *scanFeed
}

// newContent watches a write whose bytes sum (the write's content hash,
// which Write keeps for sync) also sees.
func newContent(ctx context.Context, s *Service, set ScanSettings, sum hash.Hash) *content {
	c := &content{set: set, hash: sum}
	if set.Mode == ScanStrict {
		c.feed = s.startFeed(ctx, set.MaxBytes)
	}
	return c
}

// Write never fails: what it watches cannot stop the write.
func (c *content) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	_, _ = c.sniff.Write(p)
	if c.feed != nil {
		c.feed.write(p)
	}
	return len(p), nil
}

// outcome is how a content was settled.
type outcome int

const (
	// accepted: nothing to wait for (off, too long, media, known clean).
	accepted outcome = iota + 1
	// toCheck: background mode; the checks take it.
	toCheck
	// refused: infected (strict mode: known, or found now).
	refused
	// warned: background mode, a content already known infected: stored,
	// readable, and a finding recorded at once (findings.go).
	warned
	// noVerdict: strict mode, and the scanner gave none in time.
	noVerdict
)

// settled is a write's virus-scan result.
type settled struct {
	outcome   outcome
	sha       []byte
	signature string
}

// ErrScanSkipped ends clamd's stream without asking for a verdict: the
// content was settled without it, so clamd discards what it was sent and
// takes no scan thread for it. It says nothing about clamd's health
// (internal/app's adapter does not count it as a failure).
var ErrScanSkipped = errors.New("scan not needed")

// opener opens the bytes just received again, wherever they are (staged,
// or at their place on storage that cannot stage), for a second scan.
type opener func(ctx context.Context) (io.ReadCloser, error)

// settle decides a written content's fate (see the file's comment). werr
// is the store's error: on one, strict mode's stream is simply ended.
func (s *Service) settle(ctx context.Context, c *content, l loc, werr error, open opener) settled {
	sum := c.hash.Sum(nil)
	out := settled{outcome: accepted, sha: sum}
	if werr != nil || c.set.Mode == ScanOff {
		c.feed.end(ctx, ErrScanSkipped)
		return out
	}
	if c.n > c.set.MaxBytes {
		c.feed.end(ctx, ErrScanSkipped)
		scanSkipped.WithLabelValues("size").Inc()
		s.log.InfoContext(ctx, "virus scan: file longer than the largest scanned; accepted unscanned", "storage", l.m.key, "path", l.inner, "bytes", c.n)
		return out
	}
	if kind, ok := c.sniff.Result(); ok {
		c.feed.end(ctx, ErrScanSkipped)
		scanSkipped.WithLabelValues("media").Inc()
		s.log.InfoContext(ctx, "virus scan: media recognised by content; not scanned", "storage", l.m.key, "path", l.inner, "type", kind)
		return out
	}
	if v, ok := s.knownVerdict(ctx, sum); ok {
		c.feed.end(ctx, ErrScanSkipped)
		scanRemembered.Inc()
		if v.Infected {
			out.outcome, out.signature = refused, v.Signature
			if c.set.Mode == ScanBackground {
				out.outcome = warned
			}
		}
		return out
	}
	if c.set.Mode == ScanBackground {
		out.outcome = toCheck
		return out
	}
	// Strict: the verdict on what was just streamed, or on the stored
	// bytes again if the scanner gave none (a reload, a restart).
	v, err := c.feed.verdict(ctx)
	if err != nil {
		v, err = s.rescan(ctx, open, err)
	}
	switch {
	case err != nil:
		out.outcome = noVerdict
	case v.Infected:
		out.outcome, out.signature = refused, v.Signature
		s.remember(ctx, sum, c.n, v)
	default:
		s.limitsNoted(ctx, l.m.key, l.inner, c.n, v)
		s.remember(ctx, sum, c.n, v)
	}
	return out
}

// knownVerdict is the verdict remembered for a content, when it may stand
// for a new scan: always for a full verdict (the rescans keep it current
// under newer signatures), only under the same signature database for
// one given with the scanner's limits hit, so it never stands in for a
// scan that could read the whole file.
func (s *Service) knownVerdict(ctx context.Context, sum []byte) (Verdict, bool) {
	q := store.New(s.pool)
	row, err := q.Verdict(ctx, sum)
	if err != nil {
		if !db.NotFound(err) {
			s.log.WarnContext(ctx, "virus scan: verdicts not read", "err", err)
		}
		return Verdict{}, false
	}
	if row.LimitsHit {
		cur, err := s.scanner.DBVersion(ctx)
		if err != nil || int32(cur) != row.DbVersion {
			return Verdict{}, false
		}
	}
	_ = q.TouchVerdict(ctx, sum)
	// A finding an admin dismissed for these bytes is a false alarm.
	infected := row.Infected && row.DismissedSignature != row.Signature
	return Verdict{Infected: infected, Signature: row.Signature, LimitsHit: row.LimitsHit}, true
}

// remember keeps a verdict for the content under the signature database
// in use; without a database number it is not kept.
func (s *Service) remember(ctx context.Context, sum []byte, size int64, v Verdict) {
	dbv, err := s.scanner.DBVersion(ctx)
	if err != nil {
		s.log.WarnContext(ctx, "virus scan: verdict not remembered (no database version)", "err", err)
		return
	}
	if err := store.New(s.pool).PutVerdict(context.WithoutCancel(ctx), store.PutVerdictParams{Sha256: sum, Size: size, Infected: v.Infected,
		Signature: v.Signature, LimitsHit: v.LimitsHit, DbVersion: int32(dbv)}); err != nil {
		s.log.WarnContext(ctx, "virus scan: verdict not remembered", "err", err)
	}
}

// limitsNoted logs a file accepted although the scanner stopped at one of
// its limits, and notes for admins when that limit was clamd's own length
// limit below the largest file to scan (ScanNotes).
func (s *Service) limitsNoted(ctx context.Context, key, inner string, size int64, v Verdict) {
	if !v.LimitsHit {
		return
	}
	scanLimitsHit.Inc()
	s.log.InfoContext(ctx, "virus scan: the scanner stopped at its limits; accepted", "storage", key, "path", inner, "bytes", size, "limit", v.Signature)
	if v.TooLong {
		s.policy.mu.Lock()
		s.policy.note.clamdShortAt, s.policy.note.clamdShortSize = time.Now(), size
		s.policy.mu.Unlock()
	}
}

// afterWrite records the settled content on the file's row: queued for
// the checks, checked, or with scanning off nothing; a content known
// infected is warned of at once.
func (s *Service) afterWrite(ctx context.Context, e store.FsEntry, c *content, st settled) {
	q := store.New(s.pool)
	ctx = context.WithoutCancel(ctx)
	var err error
	switch {
	case c.set.Mode == ScanOff:
		err = q.DropScan(ctx, store.DropScanParams{FileID: e.ID, VersionID: 0})
	case st.outcome == toCheck:
		if _, err = q.SetPending(ctx, store.SetPendingParams{FileID: e.ID, Size: c.n, Sha256: st.sha}); err == nil {
			s.queueCheck(ctx, e.ID, c.n)
		}
	default:
		err = q.SetChecked(ctx, store.SetCheckedParams{FileID: e.ID, Size: c.n, Sha256: st.sha})
		if st.outcome == warned {
			s.recordFinding(ctx, e, 0, st.sha, st.signature, "upload")
		}
	}
	if err != nil {
		// The file is stored; a lost row means it goes unchecked until the
		// next rescan of its content, which is logged loudly rather than
		// refusing a stored upload.
		s.log.ErrorContext(ctx, "virus scan: file's scan state not recorded", "file", e.ID, "err", err)
	}
}

// shaText is a content hash for logs.
func shaText(sum []byte) string { return hex.EncodeToString(sum) }

// scanFeed streams a strict-mode upload to the scanner as it arrives: the
// bytes are read once, and a large upload is not read twice. Up to
// MaxBytes only: past it the stream is ended unasked, as the file will not
// be scanned.
type scanFeed struct {
	pw     *io.PipeWriter
	done   chan scanAnswer
	max    int64
	n      int64
	closed bool
}

type scanAnswer struct {
	v   Verdict
	err error
}

func (s *Service) startFeed(ctx context.Context, max int64) *scanFeed {
	pr, pw := io.Pipe()
	f := &scanFeed{pw: pw, done: make(chan scanAnswer, 1), max: max}
	go func() {
		v, err := s.scanner.Scan(ctx, pr)
		// Whatever happened, the writer must never block on the pipe.
		_, _ = io.Copy(io.Discard, pr)
		f.done <- scanAnswer{v, err}
	}()
	return f
}

func (f *scanFeed) write(p []byte) {
	if f.closed {
		return
	}
	f.n += int64(len(p))
	if f.n > f.max {
		f.pw.CloseWithError(ErrScanSkipped)
		f.closed = true
		return
	}
	_, _ = f.pw.Write(p)
}

// end ends the stream without a verdict, and waits for the scanner to let
// go of it. Safe on a nil feed.
func (f *scanFeed) end(ctx context.Context, why error) {
	if f == nil {
		return
	}
	f.pw.CloseWithError(why)
	f.closed = true
	<-f.done
}

// verdict ends the stream and waits for the scanner's verdict.
func (f *scanFeed) verdict(ctx context.Context) (Verdict, error) {
	f.pw.Close()
	f.closed = true
	a := <-f.done
	return a.v, a.err
}

// uploadsRefused counts uploads refused by the virus scan, by reason
// (infected, scan_unavailable).
var uploadsRefused = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "hearth_uploads_refused_total", Help: "Uploads refused by the virus scan, by reason (infected, scan_unavailable).",
}, []string{"reason"})

// Waits between tries of rescan: short first, since a reload ends in
// seconds, then no longer than rescanMaxWait so the upload goes through
// soon after clamd is back.
const (
	rescanFirstWait = time.Second
	rescanMaxWait   = 8 * time.Second
)

// rescan scans a just-stored file again (strict mode) when the scan made
// while it was written gave no verdict. It tries for at most
// Options.ScanRetry from now, waiting longer between tries, and returns
// the first verdict or the last failure. Meanwhile the bytes stay where
// they were written, as they already did while the upload streamed:
// listings do not show a new file before the verdict, but a read of that
// exact path (or of the file being replaced) can reach them for those
// seconds. Write removes them, and brings the earlier content back, on a
// failure. It does not wait when the scanner is known to be down
// (Scanner.Down), so during a long outage uploads are refused at once.
func (s *Service) rescan(ctx context.Context, open opener, first error) (Verdict, error) {
	err := first
	if s.scanner.Down() {
		return Verdict{}, err
	}
	deadline := time.Now().Add(s.opt.ScanRetry)
	wait := rescanFirstWait
	for !time.Now().Add(wait).After(deadline) {
		select {
		case <-ctx.Done():
			return Verdict{}, err
		case <-time.After(wait):
		}
		wait = min(2*wait, rescanMaxWait)
		rc, rerr := open(ctx)
		if rerr != nil {
			return Verdict{}, rerr
		}
		var v Verdict
		v, err = s.scanner.Scan(ctx, rc)
		rc.Close()
		if err == nil || s.scanner.Down() {
			return v, err
		}
	}
	return Verdict{}, err
}
