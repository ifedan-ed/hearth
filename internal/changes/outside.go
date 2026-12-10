package changes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// The restore guard's outside place (lineage.go): where the second copy
// of the lineage value lives, apart from the database and the primary
// store, so that no restore of either brings it back. Two places exist,
// chosen by one setting (SYNC_RESTORE_GUARD) and never swapped for each
// other at run time:
//
//   - folder (FolderOutside): a file in SYNC_LINEAGE_DIR on the host,
//     renewed one process at a time under flock. The Compose install.
//   - kubernetes (KubeOutside, outside_kube.go): a ConfigMap written
//     through the cluster's API, guarded by its resourceVersion, renewed
//     one process at a time under a Postgres advisory lock. A cluster,
//     where a folder shared by every pod would need a ReadWriteMany
//     volume and flock across machines.
//
// Both keep the same value (outside) and the same rules: a check reads
// it once, every write names the version it read and is refused when the
// place moved on since (errOutsideMoved: the check reads again), and the
// lock lets one process of the instance check at a time (G4).

// Outside is the restore guard's outside place.
type Outside interface {
	// Lock waits until no other process of the instance checks, and
	// holds that until the returned function is called (G4).
	Lock(ctx context.Context) (unlock func(), err error)
	// Read gives the value, its version for the next Write and whether
	// there is one at all.
	Read(ctx context.Context) (v outside, version string, present bool, err error)
	// Write replaces the value if the place is still at version (as
	// Read or the last Write gave it) and gives the new version;
	// errOutsideMoved when it moved on.
	Write(ctx context.Context, v outside, version string) (string, error)
	// Where names the place for messages and logs.
	Where() string
}

// outside is the outside value.
type outside struct {
	Current string `json:"current"`
	// Next is set while a renewal is under way (G3).
	Next string `json:"next,omitempty"`
}

// errOutsideMoved: the outside value changed since the check read it.
var errOutsideMoved = errors.New("sync: the restore guard's outside value changed during the check")

// lineageFile and lineageLock are the guard's files in SYNC_LINEAGE_DIR.
const (
	lineageFile = "lineage.json"
	lineageLock = "lineage.lock"
)

// folderOutside keeps the value in a file of a folder on the host.
type folderOutside struct{ dir string }

// FolderOutside is the place SYNC_LINEAGE_DIR names (SYNC_RESTORE_GUARD
// folder). Its processes share the folder and take turns under flock,
// so its writes need no version: they are always "".
func FolderOutside(dir string) Outside { return folderOutside{dir: dir} }

func (o folderOutside) Where() string { return filepath.Join(o.dir, lineageFile) }

// Lock takes the folder's lock (G4).
func (o folderOutside) Lock(context.Context) (func(), error) {
	if err := os.MkdirAll(o.dir, 0o700); err != nil {
		return nil, fmt.Errorf("sync: restore guard folder (SYNC_LINEAGE_DIR): %w", err)
	}
	l, err := os.OpenFile(filepath.Join(o.dir, lineageLock), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("sync: restore guard folder (SYNC_LINEAGE_DIR): %w", err)
	}
	if err := syscall.Flock(int(l.Fd()), syscall.LOCK_EX); err != nil {
		l.Close()
		return nil, fmt.Errorf("sync: restore guard lock: %w", err)
	}
	return func() {
		_ = syscall.Flock(int(l.Fd()), syscall.LOCK_UN)
		l.Close()
	}, nil
}

// Read reads the file; present is false when there is none. An
// unreadable file is an error, never "missing": a damaged file is for a
// person to look at, not a reason for new epochs at every check.
func (o folderOutside) Read(context.Context) (outside, string, bool, error) {
	name := o.Where()
	raw, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return outside{}, "", false, nil
	}
	if err != nil {
		return outside{}, "", false, err
	}
	var v outside
	if err := json.Unmarshal(raw, &v); err != nil {
		return outside{}, "", false, fmt.Errorf("sync: restore guard file %s: %w", name, err)
	}
	return v, "", v.Current != "" || v.Next != "", nil
}

// Write replaces the file durably: a new file, flushed, renamed over the
// old one, and the folder flushed.
func (o folderOutside) Write(_ context.Context, v outside, _ string) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(o.dir, lineageFile+".*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) // a no-op once renamed
	_, werr := tmp.Write(raw)
	if werr == nil {
		werr = tmp.Sync()
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return "", werr
	}
	if err := os.Rename(tmp.Name(), o.Where()); err != nil {
		return "", err
	}
	d, err := os.Open(o.dir)
	if err != nil {
		return "", err
	}
	defer d.Close()
	return "", d.Sync()
}
