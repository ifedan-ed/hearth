package atrest

import (
	"context"
	"fmt"
	"io"
	"time"

	"hearth/internal/storage"
)

// The at-rest wrapper's form of storage.Stager, Linker and Replacer: the
// wrapped store's, with bytes sealed on the way in and opened on the way
// out exactly as Write and Read do.
//
// Invariants:
//
//   - Bytes are sealed for the place they will have (the policy is asked
//     about the target, not about the staging folder), so a published
//     file is sealed exactly as one written there directly.
//   - Sealed bytes carry their key's name in their header and are the
//     same wherever they lie: publishing, linking and renaming move them
//     as they are.
//   - Sizes given out are plain sizes.
//
// The wrapped store must itself stage, link and replace
// (storage.CanStage); internal/files checks that once, when it starts.

func (b *Backend) stager() storage.Stager { return b.base.(storage.Stager) }

// Stage seals what the policy says to seal at target and stages it.
func (b *Backend) Stage(ctx context.Context, target string, r io.Reader, size int64) (storage.Staged, error) {
	owner, seal, err := b.policy.SealFor(ctx, target)
	if err != nil {
		return storage.Staged{}, err
	}
	if !seal {
		return b.stager().Stage(ctx, target, r, size)
	}
	count := &countingReader{r: r}
	sl, err := b.seal(ctx, owner, count, size)
	if err != nil {
		return storage.Staged{}, err
	}
	st, err := b.stager().Stage(ctx, target, sl.enc, sl.sealedSize)
	if err != nil {
		return storage.Staged{}, err
	}
	if size >= 0 && count.n != size {
		_ = b.stager().Unstage(context.WithoutCancel(ctx), st.Ref)
		return storage.Staged{}, fmt.Errorf("atrest: staged %d bytes for %q, expected %d", count.n, target, size)
	}
	st.Size = count.n
	return st, nil
}

// StageParts lets bytes be put together in place only where they stay
// plain: a sealed file is one stream under one file key, which parts
// written in any order cannot be. Sealed places answer ok false, and
// their uploads keep their chunks until the finish seals the whole.
func (b *Backend) StageParts(ctx context.Context, target string, size int64) (storage.Staged, bool, error) {
	ps, can := b.base.(storage.PartStager)
	if !can {
		return storage.Staged{}, false, nil
	}
	_, seal, err := b.policy.SealFor(ctx, target)
	if err != nil || seal {
		return storage.Staged{}, false, err
	}
	return ps.StageParts(ctx, target, size)
}

// WritePart writes a part of plain bytes StageParts made room for.
func (b *Backend) WritePart(ctx context.Context, ref string, off int64, r io.Reader, n int64) error {
	ps, can := b.base.(storage.PartStager)
	if !can {
		return storage.Wrap("part", ref, storage.ErrNotFound)
	}
	return ps.WritePart(ctx, ref, off, r, n)
}

// SealParts ends the writing of plain bytes StageParts made room for.
func (b *Backend) SealParts(ctx context.Context, ref string, whole func() error) error {
	ps, can := b.base.(storage.PartStager)
	if !can {
		return storage.Wrap("seal", ref, storage.ErrNotFound)
	}
	return ps.SealParts(ctx, ref, whole)
}

// PartsHeld is what the wrapped store says: such bytes are plain.
func (b *Backend) PartsHeld(ctx context.Context, ref string) (int64, error) {
	ps, can := b.base.(storage.PartStager)
	if !can {
		return 0, storage.Wrap("staged", ref, storage.ErrNotFound)
	}
	return ps.PartsHeld(ctx, ref)
}

// PartsFit: plain bytes fit wherever the policy seals nothing.
func (b *Backend) PartsFit(ctx context.Context, target string) (bool, error) {
	if _, can := b.base.(storage.PartStager); !can {
		return false, nil
	}
	_, seal, err := b.policy.SealFor(ctx, target)
	return !seal && err == nil, err
}

// countingReader counts the plain bytes that pass into a sealing.
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// Publish publishes underneath and describes the file in plain sizes.
func (b *Backend) Publish(ctx context.Context, ref, target string, mtime time.Time) (storage.Info, error) {
	info, err := b.stager().Publish(ctx, ref, target, mtime)
	if err != nil {
		return info, err
	}
	return b.plainInfo(ctx, info)
}

func (b *Backend) Unstage(ctx context.Context, ref string) error {
	return b.stager().Unstage(ctx, ref)
}

// StagedInfo describes staged bytes as stored (sealed sizes): it is asked
// only whether they are there.
func (b *Backend) StagedInfo(ctx context.Context, ref string) (storage.Info, error) {
	return b.stager().StagedInfo(ctx, ref)
}

// ReadStaged opens staged bytes as their reader will see them.
func (b *Backend) ReadStaged(ctx context.Context, ref string) (io.ReadCloser, error) {
	raw, err := b.stager().ReadStaged(ctx, ref)
	if err != nil {
		return nil, err
	}
	return b.opened(ctx, ref, raw)
}

func (b *Backend) SweepStaged(ctx context.Context, age time.Duration, keep func(ref string) bool) (int, error) {
	return b.stager().SweepStaged(ctx, age, keep)
}

// Link, RenameOver and Move move sealed bytes as they are.
func (b *Backend) Link(ctx context.Context, from, to string) error {
	return b.base.(storage.Linker).Link(ctx, from, to)
}

func (b *Backend) RenameOver(ctx context.Context, from, to string) error {
	return b.base.(storage.Replacer).RenameOver(ctx, from, to)
}

func (b *Backend) Move(ctx context.Context, from, to string) error {
	return b.base.(storage.Mover).Move(ctx, from, to)
}
