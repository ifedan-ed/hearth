// Package scratch puts a process's large temporary files on a folder of
// its own (SCRATCH_DIR) instead of the system's temporary folder, which
// in the Compose deployment is a small tmpfs: memory, counted in the
// container's limit and never swapped. Every writer of temporary files
// in Hearth asks the system's temporary folder (os.CreateTemp and
// os.MkdirTemp with no folder: internal/confined's job folders, the notes
// and workbook spools, OneNote's pages, OneDrive's spool), so Use points
// that one place (TMPDIR) at the folder and none of them needs a setting
// of its own.
//
// Every such file is named "hearth-..." by its writer. A process killed
// mid-job leaves its files behind; Sweep, run by serve at start, removes
// them, which is why the folder must be this process's alone.
package scratch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Prefix starts the name of every temporary file or folder Hearth makes
// (internal/confined's "hearth-pdf-", the spools' "hearth-upload-", ...).
const Prefix = "hearth-"

// Use makes dir the process's temporary folder for everything that
// follows (os.TempDir reads TMPDIR at each call). Empty dir changes
// nothing.
func Use(dir string) error {
	if dir == "" {
		return nil
	}
	return os.Setenv("TMPDIR", dir)
}

// removeAll is os.RemoveAll; a test replaces it to fail one entry.
var removeAll = os.RemoveAll

// Sweep removes what earlier runs left in dir: every entry named with
// Prefix; anything else is left alone. An entry it cannot remove (one
// left by a command run as root inside the container, say) is named in
// the error and skipped: Sweep goes on with the rest, and the caller
// logs the error and serves anyway, since a leftover costs disk, never
// correctness. It returns how many entries it removed.
func Sweep(dir string) (int, error) {
	if dir == "" {
		return 0, nil
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0, fmt.Errorf("SCRATCH_DIR: %w", err)
	}
	n := 0
	var errs []error
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), Prefix) {
			continue
		}
		if err := removeAll(filepath.Join(dir, e.Name())); err != nil {
			errs = append(errs, fmt.Errorf("SCRATCH_DIR: %s left in place: %w", e.Name(), err))
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}
