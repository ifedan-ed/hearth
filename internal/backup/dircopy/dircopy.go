// Package dircopy copies a folder another program keeps writing (Passwords'
// Vaultwarden: its SQLite database, keys and attachments) into one tar
// stream, consistently, and unpacks one again.
//
// Hearth may only read that folder (it is mounted read-only), so SQLite's
// own backup is not available and a plain copy could catch the database
// half written. So each file is copied with its SQLite companions as one
// group (db.sqlite3 with db.sqlite3-wal and -journal): the group's sizes and
// change times are read, the files copied to a staging folder, and read
// again; if anything moved the group is copied again, up to a limit. A copy
// whose files did not change while they were read (same sizes and times
// around it, and read twice the same) is a state SQLite itself was in,
// and SQLite recovers its write-ahead log on the next open. The
// shared-memory file (-shm) is never copied: SQLite rebuilds it.
package dircopy

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Options say what to leave out and where to stage.
type Options struct {
	// Exclude are names (at any depth) left out: Vaultwarden's tmp and
	// icon_cache.
	Exclude []string
	// Stage is a folder on disk for the copies, emptied after.
	Stage string
	// Attempts per group before the copy gives up (default 20).
	Attempts int
	// Pause between attempts (default 200 ms).
	Pause time.Duration
}

// Summary is what a copy held.
type Summary struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
	// Retries: groups copied again because they changed while read.
	Retries int `json:"retries,omitempty"`
}

// companions are the suffixes SQLite keeps beside a database; a file with
// one belongs to the group of the name without it.
var companions = []string{"-wal", "-journal"}

// ErrBusy: a group kept changing through every attempt.
var ErrBusy = errors.New("dircopy: the files kept changing while they were copied")

// Tar writes dir as a tar stream to w.
func Tar(ctx context.Context, dir string, w io.Writer, opt Options) (Summary, error) {
	if opt.Attempts == 0 {
		opt.Attempts = 20
	}
	if opt.Pause == 0 {
		opt.Pause = 200 * time.Millisecond
	}
	var sum Summary
	groups, dirs, err := scan(dir, opt.Exclude)
	if err != nil {
		return sum, err
	}
	if err := os.MkdirAll(opt.Stage, 0o700); err != nil {
		return sum, err
	}
	stage, err := os.MkdirTemp(opt.Stage, "dircopy-")
	if err != nil {
		return sum, err
	}
	defer os.RemoveAll(stage)
	tw := tar.NewWriter(w)
	for _, d := range dirs {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: d + "/", Mode: 0o755}); err != nil {
			return sum, err
		}
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := ctx.Err(); err != nil {
			return sum, err
		}
		staged, tries, err := stageGroup(dir, stage, groups[k], opt)
		if err != nil {
			return sum, err
		}
		sum.Retries += tries
		for _, f := range staged {
			if err := addFile(tw, f); err != nil {
				return sum, err
			}
			sum.Files++
			sum.Bytes += f.size
		}
	}
	return sum, tw.Close()
}

// scan lists dir's files by group and its folders, both relative.
func scan(dir string, exclude []string) (map[string][]string, []string, error) {
	skip := map[string]bool{}
	for _, e := range exclude {
		skip[e] = true
	}
	groups := map[string][]string{}
	var dirs []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if rel == "." {
			return nil
		}
		if skip[d.Name()] {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			dirs = append(dirs, rel)
			return nil
		}
		if !d.Type().IsRegular() || strings.HasSuffix(rel, "-shm") {
			return nil
		}
		key := rel
		for _, c := range companions {
			key = strings.TrimSuffix(key, c)
		}
		groups[key] = append(groups[key], rel)
		return nil
	})
	return groups, dirs, err
}

type stagedFile struct {
	rel, path string
	size      int64
	mode      fs.FileMode
	mtime     time.Time
}

type stamp struct {
	size  int64
	mtime time.Time
	gone  bool
}

func stamps(dir string, rels []string) ([]stamp, error) {
	out := make([]stamp, len(rels))
	for i, r := range rels {
		fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(r)))
		if errors.Is(err, fs.ErrNotExist) {
			out[i] = stamp{gone: true}
			continue
		}
		if err != nil {
			return nil, err
		}
		out[i] = stamp{size: fi.Size(), mtime: fi.ModTime()}
	}
	return out, nil
}

// stageGroup copies one group until a copy is taken with nothing changing.
func stageGroup(dir, stage string, rels []string, opt Options) ([]stagedFile, int, error) {
	for try := range opt.Attempts {
		before, err := stamps(dir, rels)
		if err != nil {
			return nil, try, err
		}
		var staged []stagedFile
		for i, r := range rels {
			if before[i].gone {
				continue
			}
			f, err := stageOne(dir, stage, r)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, try, err
			}
			staged = append(staged, f)
		}
		after, err := stamps(dir, rels)
		if err != nil {
			return nil, try, err
		}
		if equalStamps(before, after) && sizesMatch(staged, before, rels) && reread(dir, staged) {
			return staged, try, nil
		}
		time.Sleep(opt.Pause)
	}
	return nil, opt.Attempts, fmt.Errorf("%w: %s", ErrBusy, strings.Join(rels, ", "))
}

func equalStamps(a, b []stamp) bool {
	for i := range a {
		if a[i].gone != b[i].gone || a[i].size != b[i].size || !a[i].mtime.Equal(b[i].mtime) {
			return false
		}
	}
	return true
}

// sizesMatch: every staged copy has the size the file had around it.
func sizesMatch(staged []stagedFile, before []stamp, rels []string) bool {
	idx := map[string]int{}
	for i, r := range rels {
		idx[r] = i
	}
	for _, f := range staged {
		if f.size != before[idx[f.rel]].size {
			return false
		}
	}
	return true
}

func stageOne(dir, stage, rel string) (stagedFile, error) {
	src, err := os.Open(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		return stagedFile{}, err
	}
	defer src.Close()
	fi, err := src.Stat()
	if err != nil {
		return stagedFile{}, err
	}
	dst := filepath.Join(stage, strings.ReplaceAll(rel, "/", "%"))
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return stagedFile{}, err
	}
	n, err := io.Copy(out, src)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return stagedFile{}, err
	}
	return stagedFile{rel: rel, path: dst, size: n, mode: fi.Mode().Perm(), mtime: fi.ModTime()}, nil
}

func addFile(tw *tar.Writer, f stagedFile) error {
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: f.rel, Size: f.size, Mode: int64(f.mode), ModTime: f.mtime}); err != nil {
		return err
	}
	in, err := os.Open(f.path)
	if err != nil {
		return err
	}
	defer in.Close()
	_, err = io.Copy(tw, in)
	return err
}

// Untar unpacks a stream Tar wrote into dir, which must be empty or
// missing. Names that would leave dir are refused.
func Untar(r io.Reader, dir string) (Summary, error) {
	var sum Summary
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return sum, fmt.Errorf("dircopy: %s is not empty", dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return sum, err
	}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return sum, nil
		}
		if err != nil {
			return sum, err
		}
		name := path.Clean(h.Name)
		if name == "." || strings.HasPrefix(name, "../") || name == ".." || path.IsAbs(name) {
			return sum, fmt.Errorf("dircopy: refused name %q", h.Name)
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return sum, err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return sum, err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fs.FileMode(h.Mode).Perm())
			if err != nil {
				return sum, err
			}
			n, err := io.Copy(out, tr)
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return sum, err
			}
			_ = os.Chtimes(target, h.ModTime, h.ModTime)
			sum.Files++
			sum.Bytes += n
		default:
			return sum, fmt.Errorf("dircopy: %q: only files and folders are restored", h.Name)
		}
	}
}

// reread reads each file again and compares it with its staged copy. Sizes
// and change times alone miss a write in place within one tick of the
// file system's clock (a few milliseconds on Linux): two reads that agree
// with unchanged stamps around them are one state of the files.
func reread(dir string, staged []stagedFile) bool {
	for _, f := range staged {
		a, err := hashFile(filepath.Join(dir, filepath.FromSlash(f.rel)))
		if err != nil {
			return false
		}
		b, err := hashFile(f.path)
		if err != nil || a != b {
			return false
		}
	}
	return true
}

func hashFile(p string) ([32]byte, error) {
	var out [32]byte
	f, err := os.Open(p)
	if err != nil {
		return out, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return out, err
	}
	copy(out[:], h.Sum(nil))
	return out, nil
}
