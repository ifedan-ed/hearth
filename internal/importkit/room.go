package importkit

import (
	"context"
	"fmt"
	"syscall"

	"hearth/internal/files"
)

// Margin is the free disk an import always leaves for everything else on
// the file store's disk.
const Margin = 2 << 30

// RoomFor checks the account's quota and the store's free disk before
// anything is copied, so a copy never stops half way for lack of room.
// storageDir is the local file store's folder, "" when the store is not
// local (then only the quota is checked).
func RoomFor(ctx context.Context, fs *files.Service, u files.User, storageDir string, need int64) error {
	q, err := fs.QuotaOf(ctx, u)
	if err != nil {
		return err
	}
	if q.Limit >= 0 && q.Used+need > q.Limit {
		return fmt.Errorf("the account's quota has %s free; the copy needs %s", HumanBytes(max(q.Limit-q.Used, 0)), HumanBytes(need))
	}
	if storageDir == "" {
		return nil
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(storageDir, &st); err != nil {
		return fmt.Errorf("free disk space: %w", err)
	}
	free := int64(st.Bavail) * int64(st.Bsize)
	if need+Margin > free {
		return fmt.Errorf("the file store's disk has %s free; the copy needs %s and %s to spare", HumanBytes(free), HumanBytes(need), HumanBytes(Margin))
	}
	return nil
}
