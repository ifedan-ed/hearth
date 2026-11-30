//go:build linux || darwin

package digest

import "syscall"

// statfs is the size of the disk holding dir and the space on it that
// Hearth (not root) may still use.
func statfs(dir string) (total, free uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	return st.Blocks * uint64(st.Bsize), st.Bavail * uint64(st.Bsize), nil
}
