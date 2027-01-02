package treefs

import (
	"context"
	"errors"
	"fmt"
	"path"

	"hearth/internal/storage"
)

// Replace is a write's last step where a rename refuses an existing
// target: the file at to moves aside, from takes its place, and the old
// one goes. When from cannot take it (the server refuses, the connection
// breaks), the old file is put back: one of the two is always there. For
// the instant between the two renames nothing is at to, never a half.
//
// rename may try again after a broken connection, and so find its first
// try done and answer that from is missing; putting back covers that too.
func Replace(ctx context.Context, from, to string, rename func(ctx context.Context, from, to string) error,
	remove func(ctx context.Context, p string) error) error {
	old := path.Join(storage.Parent(to), tempName())
	err := rename(ctx, to, old)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	aside := err == nil
	after := context.WithoutCancel(ctx)
	if err := rename(ctx, from, to); err != nil {
		if berr := rename(after, old, to); berr != nil && aside {
			return fmt.Errorf("%w (the file that was there is kept as %s: %v)", err, old, berr)
		}
		return err
	}
	if aside {
		// Best effort: the leftover is hidden from listings anyway.
		_ = remove(after, old)
	}
	return nil
}
