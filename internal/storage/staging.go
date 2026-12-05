package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"time"
)

// What a backend may offer beyond Backend so that a write can be made in
// one visible step (docs/sync-server.md, sections 5 and 8): its bytes
// received out of sight first, then put at their place in one atomic
// operation, and a replaced file's bytes kept under a second name
// without copying them through Hearth.
//
// Invariants every implementation keeps:
//
//   - Staged bytes are never shown by List and are reachable only through
//     their reference.
//   - A reference names complete, flushed bytes: Stage returns only after
//     every byte is stored durably, and leaves nothing behind when it
//     fails.
//   - Publish changes what the target shows in one step. Before it the
//     target has its old file (or none); after it, the staged bytes; never
//     anything else, also if the process dies inside Publish.
//   - Publish is safe to ask again: once it has succeeded the reference is
//     gone (ErrNotFound), and a caller that finds it gone knows the bytes
//     were published or dropped, never half done.
//   - An error of Publish, RenameOver or Move after which the target may
//     already show the change (the rename made and the answer lost, an S3
//     copy whose answer failed) carries ErrPartial. Only an error without
//     it promises the target is as it was, so only then may a caller undo
//     what it did before.
//   - Link and RenameOver leave the source's bytes untouched by any later
//     change of the other name: every write replaces a file by a new one,
//     none writes in place. (Staged bytes put together from parts are
//     written in place only until they are sealed, which is before they
//     can have any name: PartStager.)
//
// A backend without these (external storage) is written to with plain
// Write; internal/files says where that is weaker.

// StagingDir is the folder at a backend's root that holds staged bytes.
// Its name begins like the local backend's temporary files, which
// listings leave out.
const StagingDir = ".hearth-tmp-staging"

// Staged names bytes received and waiting to be published.
type Staged struct {
	// Ref is the reference to give Publish, Unstage, StagedInfo and
	// ReadStaged. It can be kept (the intent of a write holds it) and used
	// by another process after this one died.
	Ref string
	// Size is the number of bytes received, as their reader will see them
	// (plain bytes, for a backend that seals).
	Size int64
}

// Stager receives bytes out of sight and publishes them.
type Stager interface {
	// Stage stores r (size bytes, -1 when not known) for the place target.
	// Nothing is put at target; it is named so that a backend that seals
	// by place seals for the place the bytes will have.
	Stage(ctx context.Context, target string, r io.Reader, size int64) (Staged, error)
	// Publish puts the staged bytes at target, replacing a file there
	// (never a folder: ErrIsDir), with mtime as their time when the
	// backend keeps times and mtime is not zero. The folder that holds
	// target must exist (ErrNotFound, and the bytes stay staged). A
	// reference that does not exist is ErrNotFound.
	Publish(ctx context.Context, ref, target string, mtime time.Time) (Info, error)
	// Unstage drops staged bytes; a reference already gone is no error.
	Unstage(ctx context.Context, ref string) error
	// StagedInfo describes staged bytes (Size as stored); ErrNotFound when
	// the reference is gone.
	StagedInfo(ctx context.Context, ref string) (Info, error)
	// ReadStaged opens staged bytes for reading from the start.
	ReadStaged(ctx context.Context, ref string) (io.ReadCloser, error)
	// SweepStaged removes staged bytes older than age that keep does not
	// claim: what a process that died between receiving an upload and
	// publishing it left behind.
	SweepStaged(ctx context.Context, age time.Duration, keep func(ref string) bool) (int, error)
}

// PartStager stages bytes that arrive in parts, in any order: an upload
// sent in chunks is put together where it is staged, every chunk written
// once at its own place, instead of being kept chunk by chunk and copied
// into one staged file at its end (docs/performance.md, "Transfer speed":
// that copy was up to 43% of an upload's time).
//
// Invariants, beside the Stager's:
//
//   - StageParts gives a reference to room for exactly size bytes. Until
//     it is sealed the reference names bytes that may still change, the
//     one exception to "a reference names complete, flushed bytes".
//   - WritePart returns only after exactly n bytes are stored durably at
//     off. A part that fails may leave any bytes inside its own range,
//     never outside it.
//   - Parts may be written at the same time, by several processes, and a
//     part may be written again, until the reference is sealed.
//   - Writers are finished before the bytes are read for their hash:
//     SealParts returns only when no WritePart of the reference is under
//     way, in this process or another on the same store, and from then on
//     every WritePart of it is refused (ErrSealed), also after a restart.
//     Sealed bytes never change again: only a sealed reference may be
//     hashed, scanned and given to Publish. The caller seals; a caller
//     that publishes a reference it did not seal breaks this.
//   - The staged-bytes sweep takes an unpublished reference as any other,
//     by its age since the last write.
type PartStager interface {
	// StageParts makes room for size staged bytes for the place target.
	// ok false means bytes for this place cannot be put together here (a
	// store that seals what goes there): nothing was staged, and the
	// caller keeps the parts itself.
	StageParts(ctx context.Context, target string, size int64) (st Staged, ok bool, err error)
	// WritePart stores the n bytes of r at off of the staged bytes ref.
	// r giving fewer or more is an error; a range that does not lie
	// inside the staged bytes is ErrInvalidRange, a reference that is
	// gone ErrNotFound, one that is sealed ErrSealed.
	WritePart(ctx context.Context, ref string, off int64, r io.Reader, n int64) error
	// SealParts ends the writing of ref. It waits, as long as ctx lets
	// it, until no part is being written; then, with writers shut out,
	// asks whole whether every part is there. An error of whole is
	// returned and nothing changes (parts may be written again); nil
	// seals the reference. Sealing a sealed reference asks whole again
	// and changes nothing. A reference that is gone is ErrNotFound.
	SealParts(ctx context.Context, ref string, whole func() error) error
	// PartsHeld is how many bytes of the store the staged bytes ref hold
	// now: what was written into them, whole or cut short, never more
	// than their size. A reference that is gone is ErrNotFound.
	PartsHeld(ctx context.Context, ref string) (int64, error)
	// PartsFit says whether bytes StageParts put together may be
	// published at target as they are: false where what goes there is
	// sealed at rest (its folder's encryption was turned on since, or the
	// bytes go to another place than they were staged for).
	PartsFit(ctx context.Context, target string) (bool, error)
}

// ErrSealed refuses a part written to staged bytes whose writing has
// ended (SealParts): they are being hashed, or are published.
var ErrSealed = errors.New("storage: staged bytes are sealed")

// Linker gives a file's present bytes a second name in one cheap step (a
// hard link on local disk, a server-side copy on S3): how a version or
// the trash keeps what a write or a replacing move is about to displace.
type Linker interface {
	// Link makes to (which must not exist: ErrExists; its folder must)
	// name the bytes that from names now.
	Link(ctx context.Context, from, to string) error
}

// Replacer renames one file over another in one step: a reader of the
// target finds the old file or the moved one at every instant.
type Replacer interface {
	// RenameOver moves file from onto file to. Both must be files
	// (ErrIsDir) and exist (ErrNotFound).
	RenameOver(ctx context.Context, from, to string) error
}

// Mover moves a file or a folder in a way that can be asked again.
type Mover interface {
	// Move moves from to to as Rename does (the target must not exist, its
	// folder must), except that a target left behind by an earlier Move of
	// the same source that was cut short is completed, not refused. On
	// local disk a move is one rename and is never cut short; on S3 it is
	// a copy of every object and their removal.
	Move(ctx context.Context, from, to string) error
}

// ErrPartial marks an error of Move or RenameOver that came after the
// step began to show at its target (S3: the copy was made, the source's
// removal failed; or some objects of a folder were copied). The caller
// must not treat the target as unchanged: it asks again later. An error
// without it means the target is as it was.
var ErrPartial = errors.New("storage: cut short after it began to show")

// NewStagedRef is a fresh reference: StagingDir and 16 random hex digits.
func NewStagedRef() string {
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	return StagingDir + "/" + hex.EncodeToString(buf[:])
}

// CheckStagedRef refuses anything that is not a reference NewStagedRef
// made, so a reference read back from the database can never name a file
// of the tree.
func CheckStagedRef(ref string) error {
	name, ok := strings.CutPrefix(ref, StagingDir+"/")
	if !ok || len(name) != 16 {
		return Wrap("staged", ref, ErrInvalidPath)
	}
	for _, c := range name {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return Wrap("staged", ref, ErrInvalidPath)
		}
	}
	return nil
}

// CanStage reports whether b stages, links, replaces and moves, itself and
// through everything it wraps (a wrapper says what it wraps with Base).
func CanStage(b Backend) bool {
	for {
		_, s := b.(Stager)
		_, l := b.(Linker)
		_, r := b.(Replacer)
		_, m := b.(Mover)
		if !s || !l || !r || !m {
			return false
		}
		w, ok := b.(interface{ Base() Backend })
		if !ok {
			return true
		}
		b = w.Base()
	}
}

// SetsTimes reports whether b keeps a modification time it is given
// (ModTimeSetter), itself and through everything it wraps: a wrapper has
// the method whatever is underneath.
func SetsTimes(b Backend) bool {
	for {
		if _, ok := b.(ModTimeSetter); !ok {
			return false
		}
		w, ok := b.(interface{ Base() Backend })
		if !ok {
			return true
		}
		b = w.Base()
	}
}

// WholeRenamer is a backend whose renames are one step (rename(2) on
// local disk): a rename cut short never leaves a copy of its source at
// its target.
type WholeRenamer interface {
	RenamesWhole() bool
}

// RenamesWhole reports whether b's renames are one step, through whatever
// wraps it (a wrapper renames as what it wraps does).
func RenamesWhole(b Backend) bool {
	for {
		if r, ok := b.(WholeRenamer); ok {
			return r.RenamesWhole()
		}
		w, ok := b.(interface{ Base() Backend })
		if !ok {
			return false
		}
		b = w.Base()
	}
}
