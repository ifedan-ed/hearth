package files

import (
	"strconv"
	"strings"

	"hearth/internal/storage"
)

// What the server's backup (internal/backup) needs to know of the primary
// store's layout: which folders are leftovers it need not keep, and where
// a storage's files are.

// BackupExclude are the primary store's folders a backup leaves out:
// thumbnails (made again when seen), unfinished uploads, the staging
// folder of writes in flight, and the sync feed's restore mark, which
// must never come back with a restore (docs/sync-api.md 6.8: a restored
// mark would hide the restore from the guard).
var BackupExclude = []string{"previews", "uploads", storage.StagingDir, "sync"}

// BackupExcludeNames are names left out wherever they are: a write's
// temporary file before it is renamed into place.
var BackupExcludeNames = []string{".hearth-tmp-*"}

// StoragePrefix is where a storage's files are in the primary store:
// "home:5" is users/5/files. ok is false for storages that are not on the
// primary store (external, remote).
func StoragePrefix(key string) (string, bool) {
	kind, idText, ok := strings.Cut(key, ":")
	id, err := strconv.ParseInt(idText, 10, 64)
	if !ok || err != nil || id <= 0 {
		return "", false
	}
	switch kind {
	case "home":
		return homePrefix(id), true
	case "tf":
		return teamPrefix(id), true
	case "lib":
		return libraryPrefix(id), true
	}
	return "", false
}
