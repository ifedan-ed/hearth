//go:build linux || darwin

package procfs

import "syscall"

// ReadDisk is the size of the disk holding dir and the space on it that
// an unprivileged process (Hearth) may still use, in bytes.
func ReadDisk(dir string) (total, free uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	return st.Blocks * uint64(st.Bsize), st.Bavail * uint64(st.Bsize), nil
}
