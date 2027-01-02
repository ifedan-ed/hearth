// Package storage is the one interface every file store in Hearth sits
// behind: the primary store (local disk or S3, chosen per instance or per
// team folder) and, later, external storage mounted as folders (SMB, SFTP,
// FTP, WebDAV, another Hearth or compatible server, Google Drive, OneDrive,
// Dropbox).
//
// The interface is deliberately small and file-system shaped, so a backend
// that only knows "list, get, put, delete" (S3, FTP) can implement it as
// well as one with real folders and renames (local disk, SMB, SFTP).
// Metadata that a file tree cannot hold (ids, shares, tags, versions,
// locks) lives in Postgres, never here; a backend stores bytes and names.
//
// Paths are slash-separated and relative to the backend's root. Every
// backend passes each path it is given through CleanPath first, so a path
// that tries to leave the root never reaches a disk or a bucket.
package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"
	"unicode/utf8"
)

// The errors a backend returns, always wrapped with the operation and path
// (fmt.Errorf("...: %w", ErrNotFound)) so callers test them with errors.Is
// and logs still say which file it was. A backend maps its own errors (an
// fs.PathError, an S3 "NoSuchKey") onto these; anything else is a real
// failure (disk, network) and passes through as it came.
var (
	// ErrNotFound: the path, or a folder it needs, does not exist.
	ErrNotFound = errors.New("storage: not found")
	// ErrExists: the target of a rename or copy is already there.
	ErrExists = errors.New("storage: already exists")
	// ErrNotDir: a folder was expected (List, a parent) and a file is there.
	ErrNotDir = errors.New("storage: not a folder")
	// ErrIsDir: a file was expected (Read, Write) and a folder is there.
	ErrIsDir = errors.New("storage: is a folder")
	// ErrInvalidPath: the path is not acceptable at all (it leaves the
	// root, holds a NUL, names the root where a file is needed, or moves a
	// folder into itself).
	ErrInvalidPath = errors.New("storage: invalid path")
	// ErrInvalidRange: a read with a negative offset or a length below -1.
	ErrInvalidRange = errors.New("storage: invalid range")
)

// Info describes one file or folder.
type Info struct {
	// Path is the cleaned path from the backend's root; "" is the root.
	Path string
	// Name is the last element of Path; "" for the root.
	Name string
	// Size in bytes; 0 for folders.
	Size int64
	// ModTime is the last change; may be zero for an S3 folder that only
	// exists because files are under it.
	ModTime time.Time
	IsDir   bool
	// ETag changes whenever the content changes. Its form is the
	// backend's own (see each backend); compare it only for equality and
	// only with ETags of the same backend.
	ETag string
}

// Caps says what a backend does natively, so callers can choose a cheaper
// path (a native rename instead of copy and delete) or warn before a slow
// one (renaming a large folder on S3 copies every object).
type Caps struct {
	// NativeRename: Rename is one cheap operation, whatever the size.
	NativeRename bool
	// RangeReads: Read with an offset does not read the bytes before it.
	RangeReads bool
}

// Backend is a file store. Every method takes a context so a cancelled
// request stops its network calls; local disk ignores it where the system
// calls cannot be interrupted.
type Backend interface {
	// Stat describes path; "" is the root folder.
	Stat(ctx context.Context, p string) (Info, error)
	// List gives the entries of folder dir, sorted by name.
	List(ctx context.Context, dir string) ([]Info, error)
	// Read opens path for reading from offset; length -1 reads to the end.
	// An offset at or past the end gives an empty reader, not an error.
	Read(ctx context.Context, p string, offset, length int64) (io.ReadCloser, error)
	// Write stores r at path, replacing a file already there. size is the
	// number of bytes, or -1 when unknown. The file appears only when it is
	// complete: a reader that fails half way leaves the old file (or none).
	// The parent folder must exist (ErrNotFound otherwise), as WebDAV's PUT
	// requires; MakeDir creates folders.
	Write(ctx context.Context, p string, r io.Reader, size int64) (Info, error)
	// MakeDir creates folder path and any missing parents; an existing
	// folder is not an error, a file in the way is ErrNotDir.
	MakeDir(ctx context.Context, p string) error
	// Remove deletes a file, or a folder with everything in it.
	Remove(ctx context.Context, p string) error
	// Rename moves a file or folder. The target must not exist (ErrExists)
	// and its parent must (ErrNotFound).
	Rename(ctx context.Context, from, to string) error
	// Copy copies a file, or a folder with everything in it, under the same
	// rules as Rename.
	Copy(ctx context.Context, from, to string) error
	// Capabilities says what this backend does natively.
	Capabilities() Caps
}

// LeavesOut is implemented by backends whose Remove of a folder can take
// away more than List shows (a cloud drive's documents without bytes, a
// bucket's keys that are no names here). Who copies a folder and then
// removes it asks first: what the listing leaves out was not copied.
type LeavesOut interface {
	// LeavesOut says whether folder dir, or a folder below it, holds
	// something its listing leaves out.
	LeavesOut(ctx context.Context, dir string) (bool, error)
}

// CleanPath is the one check every path goes through. It accepts a
// slash-separated path relative to the root and returns it in canonical
// form ("a/b", no leading or trailing slash; "" for the root). It refuses
// rather than repairs anything suspicious: "..", a leading slash, a
// backslash (a separator on Windows and SMB), NUL and other control
// characters, and text that is not UTF-8. Refusing ".." outright, instead
// of resolving it, means no caller can be tricked by a path that cleans to
// something inside the root but was meant to leave it.
func CleanPath(p string) (string, error) {
	if p == "" || p == "." {
		return "", nil
	}
	if !utf8.ValidString(p) {
		return "", fmt.Errorf("%q: not UTF-8: %w", p, ErrInvalidPath)
	}
	if strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("%q: absolute: %w", p, ErrInvalidPath)
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f || r == '\\' {
			return "", fmt.Errorf("%q: forbidden character: %w", p, ErrInvalidPath)
		}
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return "", fmt.Errorf("%q: '..' is not allowed: %w", p, ErrInvalidPath)
		}
	}
	c := path.Clean(p)
	if c == "." {
		return "", nil
	}
	return c, nil
}

// ValidName says whether name can be one entry of a folder: a single
// path element that CleanPath would keep as it is. A listing comes from
// the other side (a WebDAV, SFTP, FTP or SMB server, a bucket's keys, a
// cloud drive), which may be hostile or merely odd, and its names are
// joined onto paths here: "..", a name with a slash in it, a backslash,
// a control character or bytes that are not UTF-8 would name something
// else than the entry, or nothing any later call accepts. Backends leave
// such entries out of their listings.
func ValidName(name string) bool {
	if name == "" || name == "." || name == ".." || !utf8.ValidString(name) {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' {
			return false
		}
	}
	return true
}

// Parent is the folder that holds p ("" for anything at the root).
func Parent(p string) string {
	d := path.Dir(p)
	if d == "." || d == "/" {
		return ""
	}
	return d
}

// Name is the last element of p; "" for the root.
func Name(p string) string {
	if p == "" {
		return ""
	}
	return path.Base(p)
}

// Within reports whether p is base itself or somewhere under it: the check
// that stops a folder being moved or copied into itself.
func Within(p, base string) bool {
	return base == "" || p == base || strings.HasPrefix(p, base+"/")
}

// Wrap names the operation and path on a storage error, keeping the
// sentinel checkable with errors.Is.
func Wrap(op, p string, err error) error {
	return fmt.Errorf("%s %q: %w", op, p, err)
}
