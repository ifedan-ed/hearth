package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/backup/dbcopy"
	"hearth/internal/backup/dircopy"
	"hearth/internal/backup/kvcopy"
)

// The parts every Hearth has. internal/app declares them with the
// services they read; a module with state of its own declares its part
// the same way.

// DatabasePart is the whole database (internal/backup/dbcopy).
func DatabasePart(pool *pgxpool.Pool, covers []string) Part {
	return Part{
		Name: partDatabase, Title: "Database", Covers: covers,
		Dump: func(ctx context.Context, w io.Writer) (any, error) { return dbcopy.Dump(ctx, pool, w) },
		Load: func(ctx context.Context, r io.Reader, to Destination) (any, error) {
			if to.Pool == nil {
				return nil, errors.New("no database to restore into")
			}
			return dbcopy.Load(ctx, to.Pool, r)
		},
	}
}

// partValkey is Valkey's part name.
const partValkey = "valkey"

// ValkeyPart is Valkey's keys (internal/backup/kvcopy).
func ValkeyPart(c valkey.Client, covers []string) Part {
	return Part{
		Name: partValkey, Title: "Valkey", Covers: covers,
		Dump: func(ctx context.Context, w io.Writer) (any, error) { return kvcopy.Dump(ctx, c, w) },
		Load: func(ctx context.Context, r io.Reader, to Destination) (any, error) {
			if to.Valkey == nil {
				_, err := io.Copy(io.Discard, r)
				return kvcopy.Summary{}, err
			}
			return kvcopy.Load(ctx, to.Valkey, r)
		},
		Verify: func(ctx context.Context, r io.Reader, _ string) (any, error) { return kvcopy.Verify(r) },
	}
}

// FolderPart is a folder that only Hearth writes, read by restic as it is
// (the file store): files unchanged since the last run are not read again.
func FolderPart(name, title, dir string, exclude, excludeNames, covers []string) Part {
	return Part{Name: name, Title: title, Covers: covers, Dir: dir, Exclude: exclude, ExcludeNames: excludeNames}
}

// CopiedFolderPart is a folder another program writes while Hearth reads
// it (Vaultwarden's), copied consistently into a tar stream
// (internal/backup/dircopy). stage is a folder on disk for the copies.
func CopiedFolderPart(name, title, dir string, exclude []string, stage string, covers []string) Part {
	return Part{
		Name: name, Title: title, Covers: covers,
		Dump: func(ctx context.Context, w io.Writer) (any, error) {
			return dircopy.Tar(ctx, dir, w, dircopy.Options{Exclude: exclude, Stage: stage})
		},
		Ready: func(to Destination) error {
			target := to.Dirs[name]
			if target == "" {
				return errors.New("no folder given to restore into")
			}
			if entries, err := os.ReadDir(target); err == nil && len(entries) > 0 {
				return fmt.Errorf("%s is not empty", target)
			}
			return nil
		},
		Load: func(ctx context.Context, r io.Reader, to Destination) (any, error) {
			return dircopy.Untar(r, to.Dirs[name])
		},
		Verify: func(ctx context.Context, r io.Reader, scratch string) (any, error) {
			target := filepath.Join(scratch, name)
			sum, err := dircopy.Untar(r, target)
			if err != nil {
				return sum, err
			}
			return sum, checkSQLite(target)
		},
	}
}

// checkSQLite: every *.sqlite3 file unpacked starts as an SQLite database
// does.
func checkSQLite(dir string) error {
	matches, _ := filepath.Glob(filepath.Join(dir, "*.sqlite3"))
	for _, m := range matches {
		f, err := os.Open(m)
		if err != nil {
			return err
		}
		head := make([]byte, 16)
		_, err = io.ReadFull(f, head)
		f.Close()
		if err != nil || !bytes.Equal(head, []byte("SQLite format 3\x00")) {
			return fmt.Errorf("%s is not an SQLite database", filepath.Base(m))
		}
	}
	return nil
}
