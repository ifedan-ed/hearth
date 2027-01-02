package archive

import (
	"fmt"
	"io"

	"hearth/internal/fault"
)

// Limits are how much one extraction may make: the admins' settings
// (Administration, Archives), against zip bombs and the like.
type Limits struct {
	// MaxBytes is the most bytes all the files together may hold.
	MaxBytes int64
	// MaxFiles is the most files and folders.
	MaxFiles int
	// MaxRatio is the most an entry, or the whole archive, may grow by
	// (what comes out over what it took in the archive). Ratios are judged
	// only past ratioFloor of output, so small files that compress very
	// well never trip it.
	MaxRatio int64
}

// ratioFloor is the output under which the ratio is not judged: a
// 10 MB file of one repeated byte is no danger, and compresses 1,000 to 1.
const ratioFloor = 10 << 20

// The Guard's refusals.
var (
	ErrTooMuch = fault.New(413, "archive_too_large", "This archive holds more than Files extracts at once")
	ErrBomb    = fault.Invalid("archive_ratio", "This archive expands far more than real archives do, so it was not extracted")
)

// Guard counts what an extraction makes and stops it at the Limits.
type Guard struct {
	lim  Limits
	size int64 // the archive's own size
	// Files is the entries counted; Out the bytes read out so far.
	Files int
	Out   int64
	// dropped is the bytes unpacked only to be stepped over (Dropped).
	dropped int64
}

// NewGuard watches one extraction from an archive of size bytes.
func NewGuard(l Limits, size int64) *Guard { return &Guard{lim: l, size: size} }

// Entry counts one more file or folder.
func (g *Guard) Entry() error {
	g.Files++
	if g.lim.MaxFiles > 0 && g.Files > g.lim.MaxFiles {
		return ErrTooMuch.With(map[string]any{"files": g.lim.MaxFiles})
	}
	return nil
}

// Room is whether size more bytes fit, said before they are read when an
// archive declares its sizes.
func (g *Guard) Room(size int64) error {
	if g.lim.MaxBytes > 0 && size > 0 && g.Out+size > g.lim.MaxBytes {
		return ErrTooMuch.With(map[string]any{"bytes": g.lim.MaxBytes})
	}
	return nil
}

// Reader is an entry's bytes under the limits: it fails, mid-stream, the
// moment the total, the entry's ratio or the archive's ratio goes over,
// whatever the archive declared.
func (g *Guard) Reader(r io.Reader, e Entry) io.Reader { return &guarded{g: g, r: r, packed: e.Packed} }

// Dropped is the bytes of an entry of a tar that is not extracted but has
// to be unpacked to reach the next: they count against the archive's
// ratio, and not as bytes made.
func (g *Guard) Dropped(r io.Reader) io.Reader { return dropped{g, r} }

type dropped struct {
	g *Guard
	r io.Reader
}

func (d dropped) Read(p []byte) (int, error) {
	n, err := d.r.Read(p)
	d.g.dropped += int64(n)
	if d.g.bomb() {
		return n, ErrBomb
	}
	return n, err
}

// bomb says the whole archive unpacked to more than the ratio allows.
func (g *Guard) bomb() bool {
	out := g.Out + g.dropped
	return g.lim.MaxRatio > 0 && out > ratioFloor && out > g.size*g.lim.MaxRatio
}

type guarded struct {
	g      *Guard
	r      io.Reader
	packed int64
	out    int64
}

func (x *guarded) Read(p []byte) (int, error) {
	n, err := x.r.Read(p)
	x.out += int64(n)
	g := x.g
	g.Out += int64(n)
	if g.lim.MaxBytes > 0 && g.Out > g.lim.MaxBytes {
		return n, ErrTooMuch.With(map[string]any{"bytes": g.lim.MaxBytes})
	}
	if g.lim.MaxRatio > 0 {
		if x.packed >= 0 && x.out > ratioFloor && x.out > x.packed*g.lim.MaxRatio {
			return n, ErrBomb
		}
	}
	if g.bomb() {
		return n, ErrBomb
	}
	return n, err
}

// String is the limits in a line for the logs.
func (l Limits) String() string {
	return fmt.Sprintf("bytes=%d files=%d ratio=%d", l.MaxBytes, l.MaxFiles, l.MaxRatio)
}
