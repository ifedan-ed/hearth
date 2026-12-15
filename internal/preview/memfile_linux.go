package preview

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// memFile is an empty file in memory only (memfd), removed when closed:
// the copy of a video that is not a plain local file, which may be the
// opened bytes of a file sealed at rest, so it must never be written to
// disk.
func memFile(name string) (*os.File, error) {
	fd, err := unix.MemfdCreate(name, unix.MFD_CLOEXEC)
	if err != nil {
		return nil, fmt.Errorf("preview: memfd: %w", err)
	}
	return os.NewFile(uintptr(fd), name), nil
}
