package files

// The virus scan's settings and the scanner the files service is given
// (docs/decisions.md, "The virus scan in the background"). Three modes,
// one stored value: off; background (accept at once, check in the
// background, hold the file from everyone but its uploader meanwhile:
// holds.go, checks.go); strict (check before accepting, as before). In
// every mode a file longer than the largest size to scan, and a picture,
// video or sound recognised by its content (internal/scan/media), is not
// sent to the scanner; a content already judged is not sent again
// (scan_verdicts).

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Verdict is a scanner's answer on one content.
type Verdict struct {
	Infected bool
	// Signature names what was found (Infected), or the limit hit.
	Signature string
	// LimitsHit: the scanner stopped at one of its own limits (an
	// archive too deep, a scan too long, more bytes than it reads) and
	// found nothing in what it read. The file is accepted; the verdict is
	// remembered under this signature database only.
	LimitsHit bool
	// TooLong: the limit hit was the scanner's length limit (clamd's
	// StreamMaxLength): it read only the start of the file.
	TooLong bool
}

// Scanner checks contents for viruses (internal/scan through
// internal/app); nil means none is configured, and nothing is scanned.
type Scanner interface {
	// Scan reads r to the end. An error means no verdict, never "clean".
	Scan(ctx context.Context, r io.Reader) (Verdict, error)
	// Down says the scanner has been silent for longer than strict
	// uploads wait for it (Options.ScanRetry): they are refused at once.
	Down() bool
	// DBVersion is the signature database's number now: verdicts are
	// remembered under it, and a higher one means newer signatures.
	DBVersion(ctx context.Context) (int, error)
}

// ScanMode is how uploads are scanned.
type ScanMode string

const (
	ScanOff        ScanMode = "off"
	ScanBackground ScanMode = "background"
	ScanStrict     ScanMode = "strict"
)

// ScanSettings are the admins' settings (scan_settings).
type ScanSettings struct {
	Mode ScanMode `json:"mode" enum:"off,background,strict"`
	// MaxBytes: a longer file is never scanned; it is accepted and usable
	// at once, like a picture.
	MaxBytes int64 `json:"maxBytes" minimum:"1048576" maximum:"2097152000"`
}

// Bounds of MaxBytes: 1 MB, and the 2,000 MB clamd reads as
// deploy/clamav sets it (StreamMaxLength, MaxFileSize, MaxScanSize). A
// clamd set lower is noticed and reported (ScanNotes).
const (
	MinScanBytes int64 = 1 << 20
	MaxScanBytes int64 = 2000 << 20
)

// ErrScanSettings refuses settings outside their bounds.
var ErrScanSettings = fault.Invalid("scan_settings", "Not a valid virus scan setting")

// settingsTTL is how long another instance may use the settings it read:
// a change takes effect everywhere within it, without a restart.
const settingsTTL = 3 * time.Second

// scanPolicy holds the settings read last.
type scanPolicy struct {
	mu   sync.Mutex
	at   time.Time
	set  ScanSettings
	note scanNotes
}

// scanNotes is what the service noticed about the scanner that admins
// must see.
type scanNotes struct {
	// clamdShort: clamd answered "too large" for a file under MaxBytes,
	// so its own limit is below the setting.
	clamdShortAt   time.Time
	clamdShortSize int64
}

// ScanSettings are the settings in force (the stored ones, read again
// after settingsTTL). With no scanner configured the mode is off whatever
// is stored: nothing can scan.
func (s *Service) ScanSettings(ctx context.Context) (ScanSettings, error) {
	s.policy.mu.Lock()
	defer s.policy.mu.Unlock()
	if time.Since(s.policy.at) > settingsTTL {
		set, err := s.StoredScanSettings(ctx)
		if err != nil {
			return ScanSettings{}, err
		}
		s.policy.set, s.policy.at = set, time.Now()
	}
	set := s.policy.set
	if s.scanner == nil {
		set.Mode = ScanOff
	}
	return set, nil
}

// StoredScanSettings are the settings as stored, whether a scanner is
// configured or not (the admin screen).
func (s *Service) StoredScanSettings(ctx context.Context) (ScanSettings, error) {
	q := store.New(s.pool)
	row, err := q.ScanSettings(ctx)
	if db.NotFound(err) {
		if err = q.EnsureScanSettings(ctx); err == nil {
			row, err = q.ScanSettings(ctx)
		}
	}
	if err != nil {
		return ScanSettings{}, err
	}
	return ScanSettings{Mode: ScanMode(row.Mode), MaxBytes: row.MaxBytes}, nil
}

// SetScanSettings stores new settings; they take effect at once here and
// within settingsTTL on other instances. Turning scanning off lets every
// held file go: with no scan, nothing waits for one.
func (s *Service) SetScanSettings(ctx context.Context, set ScanSettings) error {
	switch set.Mode {
	case ScanOff, ScanBackground, ScanStrict:
	default:
		return ErrScanSettings
	}
	if set.MaxBytes < MinScanBytes || set.MaxBytes > MaxScanBytes {
		return ErrScanSettings
	}
	q := store.New(s.pool)
	if err := q.SetScanSettings(ctx, store.SetScanSettingsParams{Mode: string(set.Mode), MaxBytes: set.MaxBytes}); err != nil {
		return err
	}
	s.policy.mu.Lock()
	s.policy.set, s.policy.at = set, time.Now()
	s.policy.mu.Unlock()
	if set.Mode == ScanOff {
		// Nothing is scanned any more: the waiting checks go.
		if _, err := q.ReleasePending(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Metrics of what the scan did not send to clamd, and why: a log line
// each, never anything in the interface (Maintainer, 2026-11-24).
var (
	scanSkipped = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "hearth_scan_skipped_total",
		Help: "Files not sent to the virus scanner, by reason (media: a picture, video or sound recognised by its content; size: longer than the largest file to scan).",
	}, []string{"reason"})
	scanRemembered = promauto.NewCounter(prometheus.CounterOpts{
		Name: "hearth_scan_remembered_total",
		Help: "Files whose content already had a verdict, so nothing was sent to the scanner.",
	})
	scanLimitsHit = promauto.NewCounter(prometheus.CounterOpts{
		Name: "hearth_scan_limits_hit_total",
		Help: "Files accepted although the scanner stopped at one of its own limits in them.",
	})
)

// SetScanHooks are the files service's ties to the rest of Hearth for the
// scan, set by internal/app before serving: check puts a file waiting for
// its check on the scheduler's lanes (size chooses the lane); detected
// tells the owner and the admins of a virus found.
func (s *Service) SetScanHooks(check func(ctx context.Context, fileID, size int64), detected func(ctx context.Context, d Detection)) {
	s.check, s.detected = check, detected
}

// queueCheck puts a file's check on the lanes.
func (s *Service) queueCheck(ctx context.Context, fileID, size int64) {
	if s.check != nil {
		s.check(ctx, fileID, size)
	}
}

// ScanState is the scan's state for Administration, Virus scan.
type ScanState struct {
	// Waiting: files waiting for their check; Checking: being checked now.
	Waiting  int64 `json:"waiting"`
	Checking int64 `json:"checking"`
	// Remembered: contents with a verdict kept (the verdict memory).
	Remembered int64 `json:"remembered"`
	// ClamdShort, when set: clamd answered "too large" for a file of
	// ClamdShortBytes, under the largest file to scan: its own limits
	// (deploy/clamav) are below the setting, so such files are accepted
	// with only their start scanned.
	ClamdShort      *time.Time `json:"clamdShort,omitempty"`
	ClamdShortBytes int64      `json:"clamdShortBytes,omitempty"`
}

// ScanState reads the queue and the verdict memory.
func (s *Service) ScanState(ctx context.Context) (ScanState, error) {
	q := store.New(s.pool)
	queue, err := q.ScanQueue(ctx)
	if err != nil {
		return ScanState{}, err
	}
	n, err := q.VerdictCount(ctx)
	if err != nil {
		return ScanState{}, err
	}
	st := ScanState{Waiting: queue.Waiting, Checking: queue.Checking, Remembered: n}
	s.policy.mu.Lock()
	if !s.policy.note.clamdShortAt.IsZero() {
		t := s.policy.note.clamdShortAt
		st.ClamdShort, st.ClamdShortBytes = &t, s.policy.note.clamdShortSize
	}
	s.policy.mu.Unlock()
	return st, nil
}
