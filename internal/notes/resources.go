package notes

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"path"
	"strings"

	"hearth/internal/files"
)

// A page's pictures, ink, sketches and attachments are files in its
// notebook's _resources folder, named with a short random prefix so two
// pages' "image.png" never collide; the page points at them as
// "../_resources/<name>". The editor reads and rewrites them through
// Files' own content endpoints (with the page's path), so they need
// nothing more here than a place to put new ones.

// NoteResource is a file stored for a page.
type NoteResource struct {
	// Src is what the page's Markdown points at: ../_resources/<name>.
	Src string `json:"src"`
	// Path is the file in the person's Files.
	Path string `json:"path"`
	ETag string `json:"etag"`
}

// resourceName is the stored name for a file someone added: a random
// prefix and their name, cleaned.
func resourceName(name string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	name = strings.TrimSpace(badName.ReplaceAllString(path.Base(name), "_"))
	name = strings.Join(strings.Fields(name), "-")
	if name == "" || name == "." || name == ".." {
		name = "file"
	}
	if r := []rune(name); len(r) > 80 {
		name = string(r[len(r)-80:])
	}
	return hex.EncodeToString(b[:]) + "-" + strings.TrimLeft(name, ".")
}

// AddResource stores a file for a page (a pasted picture, a new ink or
// sketch, an attached file) in its notebook's _resources.
func (s *Service) AddResource(ctx context.Context, u files.User, pageID, name string, r io.Reader, size int64) (NoteResource, error) {
	_, n, err := s.pageAt(ctx, u, pageID)
	if err != nil {
		return NoteResource{}, err
	}
	if !canEdit(n) {
		return NoteResource{}, ErrReadOnly
	}
	return s.storeResource(ctx, u, path.Dir(path.Dir(n.Path)), name, r, size)
}

// storeResource writes a file into a notebook's _resources (made when
// missing).
func (s *Service) storeResource(ctx context.Context, u files.User, notebook, name string, r io.Reader, size int64) (NoteResource, error) {
	dir := notebook + "/" + resourceDir
	if _, err := s.files.Mkdir(ctx, u, dir); err != nil && !errors.Is(err, files.ErrExists) {
		return NoteResource{}, err
	}
	stored := resourceName(name)
	n, _, err := s.files.Write(ctx, u, dir+"/"+stored, r, size, files.WriteOptions{IfNoneMatch: "*"})
	if err != nil {
		return NoteResource{}, err
	}
	return NoteResource{Src: "../" + resourceDir + "/" + stored, Path: n.Path, ETag: n.ETag}, nil
}

// storeBytes is storeResource for content in memory.
func (s *Service) storeBytes(ctx context.Context, u files.User, notebook, name string, b []byte) (NoteResource, error) {
	return s.storeResource(ctx, u, notebook, name, bytes.NewReader(b), int64(len(b)))
}
