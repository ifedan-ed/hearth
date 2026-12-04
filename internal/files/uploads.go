package files

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/fault"
	"hearth/internal/storage"
)

// Uploads in chunks, resumable: the web app and Nextcloud's chunked upload
// (v2) both use these. Chunks wait in the primary store under
// uploads/<user>/<id>/ until the upload is finished, when they are joined,
// streamed, into the target through Write (so versions, quota and the
// virus scan apply once, to the whole file). A dropped connection loses
// only the chunk in flight; UploadStatus says which chunks arrived.
//
// Waiting chunks are in no storage's count, so each is bounded as it
// arrives (chunkRoom): by the length the upload announced, and by the
// room its place has left less what the person's unfinished uploads
// already hold. A door open to people without an account (a link's
// uploads) makes the announced length compulsory.

// UploadTTL is how long an unfinished upload is kept.
const UploadTTL = 24 * time.Hour

// MaxChunks bounds the chunks of one upload (Nextcloud's limit).
const MaxChunks = 10000

// Upload is one upload in progress.
type Upload struct {
	ID      string       `json:"id"`
	Path    string       `json:"path"` // where it will go, if known yet
	Size    int64        `json:"size"` // total, -1 when not known
	Created time.Time    `json:"created"`
	Chunks  []UploadPart `json:"chunks"`
}

// UploadPart is one chunk that arrived.
type UploadPart struct {
	N    int   `json:"n"`
	Size int64 `json:"size"`
}

func uploadDir(uid int64, id string) string {
	return "uploads/" + strconv.FormatInt(uid, 10) + "/" + id
}

// chunkName pads chunk numbers so names sort in number order: chunk
// numbers 1 to 10000 (chunking v2), or byte offsets (the older chunking,
// whose names are offsets).
func chunkName(n int) string { return fmt.Sprintf("%020d", n) }

// validUploadID accepts the ids clients make (Nextcloud: up to 64 letters,
// digits, - and _).
func validUploadID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return id != "." && id != ".."
}

// StartUpload begins an upload with a client's id. dest and size may be
// empty and -1 (Nextcloud names them only at the end).
func (s *Service) StartUpload(ctx context.Context, u User, id, dest string, size int64) (Upload, error) {
	if !validUploadID(id) {
		return Upload{}, fault.Invalid("upload_id", "Not a valid upload id")
	}
	if dest != "" {
		l, err := s.resolve(ctx, u, dest)
		if err != nil {
			return Upload{}, err
		}
		if !l.m.perm.Has(PermCreate) && !l.m.perm.Has(PermUpdate) {
			return Upload{}, ErrForbidden
		}
		if size > 0 {
			if err := s.read().checkQuota(ctx, l.m, size); err != nil {
				return Upload{}, err
			}
		}
		dest = l.user
	}
	up := Upload{ID: id, Path: dest, Size: size, Created: time.Now().UTC(), Chunks: []UploadPart{}}
	dir := uploadDir(u.ID, id)
	if err := s.primary.MakeDir(ctx, dir); err != nil {
		return Upload{}, mapStorageErr(err)
	}
	raw, _ := json.Marshal(up)
	if _, err := s.primary.Write(ctx, dir+"/meta.json", bytes.NewReader(raw), int64(len(raw))); err != nil {
		return Upload{}, mapStorageErr(err)
	}
	return up, nil
}

// UploadStatus says which chunks of an upload arrived.
func (s *Service) UploadStatus(ctx context.Context, u User, id string) (Upload, error) {
	if !validUploadID(id) {
		return Upload{}, ErrNotFound
	}
	dir := uploadDir(u.ID, id)
	r, err := s.primary.Read(ctx, dir+"/meta.json", 0, -1)
	if err != nil {
		return Upload{}, ErrNotFound
	}
	var up Upload
	err = json.NewDecoder(r).Decode(&up)
	r.Close()
	if err != nil {
		return Upload{}, err
	}
	list, err := s.primary.List(ctx, dir)
	if err != nil {
		return Upload{}, mapStorageErr(err)
	}
	up.Chunks = up.Chunks[:0]
	for _, c := range list {
		if n, err := strconv.Atoi(c.Name); err == nil && !c.IsDir {
			up.Chunks = append(up.Chunks, UploadPart{N: n, Size: c.Size})
		}
	}
	sort.Slice(up.Chunks, func(i, j int) bool { return up.Chunks[i].N < up.Chunks[j].N })
	return up, nil
}

// PutChunk stores chunk n (1 to MaxChunks) of an upload; sending one again
// replaces it.
func (s *Service) PutChunk(ctx context.Context, u User, id string, n int, r io.Reader, size int64) error {
	if n < 1 || n > MaxChunks {
		return fault.Invalid("chunk", "Chunk numbers run from 1 to 10000")
	}
	return s.putChunk(ctx, u, id, n, r, size)
}

// PutChunkAt stores a chunk named by its byte offset (Nextcloud's older
// chunked upload names chunks so); the chunks are joined in offset order.
func (s *Service) PutChunkAt(ctx context.Context, u User, id string, offset int64, r io.Reader, size int64) error {
	if offset < 0 {
		return fault.Invalid("chunk", "Not a chunk offset")
	}
	return s.putChunk(ctx, u, id, int(offset), r, size)
}

// ErrUploadTooLong refuses bytes past the length an upload announced.
var ErrUploadTooLong = fault.New(413, "upload_too_long", "More was sent than the upload announced")

// putChunk stores one chunk, bounded before and while it is received
// (chunkRoom): chunks wait in the primary store outside every quota, so an
// upload that never finishes must not be able to hold more than the file
// it announced, or more than its place has room for.
func (s *Service) putChunk(ctx context.Context, u User, id string, n int, r io.Reader, size int64) error {
	up, err := s.UploadStatus(ctx, u, id)
	if err != nil {
		return err
	}
	allow, over, err := s.chunkRoom(ctx, u, up, n)
	if err != nil {
		return err
	}
	var c *capped
	if allow >= 0 {
		if size > allow {
			return over
		}
		// The announced length is the sender's word: the body is cut off
		// where the room ends, whatever it said (or did not say).
		c = &capped{r: r, left: allow, over: over}
		r = c
	}
	_, err = s.primary.Write(ctx, uploadDir(u.ID, id)+"/"+chunkName(n), r, size)
	if c != nil && c.hit {
		return over
	}
	return mapStorageErr(err)
}

// chunkRoom is how many bytes chunk n of up may have (-1: any number) and
// the refusal for more. Two bounds, the smaller counts: what the upload
// announced, less its other chunks; and the room its place has left (the
// person's own files when no place is named yet), less everything the
// person's unfinished uploads already hold. A file being replaced gives
// its own size back, as the write will judge it.
func (s *Service) chunkRoom(ctx context.Context, u User, up Upload, n int) (int64, error, error) {
	var have int64
	for _, c := range up.Chunks {
		if c.N != n {
			have += c.Size
		}
	}
	allow, over := int64(-1), error(nil)
	if up.Size >= 0 {
		allow, over = max(up.Size-have, 0), ErrUploadTooLong
	}
	dest := up.Path
	if dest == "" {
		dest = "/"
	}
	l, err := s.resolve(ctx, u, dest)
	if err != nil {
		return 0, nil, err
	}
	rd := s.read()
	room, err := rd.room(ctx, l.m)
	if err != nil || room < 0 {
		return allow, over, err
	}
	if up.Path != "" {
		old, err := rd.entry(ctx, l.m.key, l.inner)
		if err != nil {
			return 0, nil, err
		}
		room += sizeOf(old)
	}
	waiting, err := s.uploadsHeld(ctx, u.ID)
	if err != nil {
		return 0, nil, err
	}
	// This chunk's earlier bytes, if it is sent again, are replaced.
	for _, c := range up.Chunks {
		if c.N == n {
			waiting -= c.Size
		}
	}
	if left := max(room-waiting, 0); allow < 0 || left < allow {
		allow, over = left, ErrQuota
	}
	return allow, over, nil
}

// uploadsHeld is how many bytes the chunks of a person's unfinished
// uploads hold in the primary store.
func (s *Service) uploadsHeld(ctx context.Context, uid int64) (int64, error) {
	ups, err := s.primary.List(ctx, "uploads/"+strconv.FormatInt(uid, 10))
	if err != nil {
		if mapStorageErr(err) == ErrNotFound {
			return 0, nil
		}
		return 0, mapStorageErr(err)
	}
	var total int64
	for _, up := range ups {
		if !up.IsDir {
			continue
		}
		chunks, err := s.primary.List(ctx, up.Path)
		if err != nil {
			// Finished or dropped since it was listed.
			continue
		}
		for _, c := range chunks {
			if _, err := strconv.Atoi(c.Name); err == nil && !c.IsDir {
				total += c.Size
			}
		}
	}
	return total, nil
}

// capped passes a body on until more than left bytes have come, then
// fails with over: a sender is held to a bound whatever length it gave.
type capped struct {
	r    io.Reader
	left int64
	over error
	// hit says the bound was passed (the store wraps the error it is
	// given; the caller answers over itself).
	hit bool
}

func (c *capped) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if c.left -= int64(n); c.left < 0 {
		c.hit = true
		return n, c.over
	}
	return n, err
}

// FinishUpload joins the chunks into dest (the upload's own when dest is
// empty) and removes the upload. size, when the client sends one, must
// match.
func (s *Service) FinishUpload(ctx context.Context, u User, id, dest string, size int64, opt WriteOptions) (Node, bool, error) {
	up, err := s.UploadStatus(ctx, u, id)
	if err != nil {
		return Node{}, false, err
	}
	if dest == "" {
		dest = up.Path
	}
	if dest == "" {
		return Node{}, false, fault.Invalid("upload_dest", "No destination for the upload")
	}
	var total int64
	for i, c := range up.Chunks {
		if c.N != i+1 && up.Chunks[0].N == 1 {
			return Node{}, false, fault.Conflict("upload_incomplete", "Chunks are missing")
		}
		total += c.Size
	}
	if (size >= 0 && total != size) || (up.Size >= 0 && total != up.Size) {
		return Node{}, false, fault.Conflict("upload_incomplete", "The upload is incomplete")
	}
	dir := uploadDir(u.ID, id)
	r := &chunkReader{ctx: ctx, b: s.primary, dir: dir, chunks: up.Chunks}
	defer r.Close()
	n, created, err := s.Write(ctx, u, dest, r, total, opt)
	if err != nil {
		return Node{}, false, err
	}
	_ = s.primary.Remove(ctx, dir)
	return n, created, nil
}

// AbortUpload drops an upload and its chunks.
func (s *Service) AbortUpload(ctx context.Context, u User, id string) error {
	if !validUploadID(id) {
		return ErrNotFound
	}
	if err := s.primary.Remove(ctx, uploadDir(u.ID, id)); err != nil {
		return mapStorageErr(err)
	}
	return nil
}

// ExpireUploads removes uploads left unfinished for UploadTTL.
func (s *Service) ExpireUploads(ctx context.Context) (int, error) {
	users, err := s.primary.List(ctx, "uploads")
	if err != nil {
		if mapStorageErr(err) == ErrNotFound {
			return 0, nil
		}
		return 0, err
	}
	n := 0
	for _, ud := range users {
		ups, err := s.primary.List(ctx, ud.Path)
		if err != nil {
			continue
		}
		for _, up := range ups {
			info, err := s.primary.Stat(ctx, up.Path+"/meta.json")
			if err == nil && time.Since(info.ModTime) < UploadTTL {
				continue
			}
			if err := s.primary.Remove(ctx, up.Path); err == nil {
				n++
			}
		}
	}
	return n, nil
}

// chunkReader reads the chunks one after another, opening each only when
// the one before is done.
type chunkReader struct {
	ctx    context.Context
	b      storage.Backend
	dir    string
	chunks []UploadPart
	cur    io.ReadCloser
}

func (c *chunkReader) Read(p []byte) (int, error) {
	for {
		if c.cur == nil {
			if len(c.chunks) == 0 {
				return 0, io.EOF
			}
			r, err := c.b.Read(c.ctx, c.dir+"/"+chunkName(c.chunks[0].N), 0, -1)
			if err != nil {
				return 0, err
			}
			c.cur, c.chunks = r, c.chunks[1:]
		}
		n, err := c.cur.Read(p)
		if err == io.EOF {
			c.cur.Close()
			c.cur = nil
			if n > 0 {
				return n, nil
			}
			continue
		}
		return n, err
	}
}

func (c *chunkReader) Close() error {
	if c.cur != nil {
		return c.cur.Close()
	}
	return nil
}

// ------------------------------------------------------------------ zip --

// Marker draws a watermark over one entry of a zip (the sharing
// policy's, internal/httpapi watermark.go): name is the entry's file
// name, perm what the reader may do with it; ok false leaves the entry as
// it is. Entries inside end-to-end folders are never given to it.
type Marker func(ctx context.Context, name string, perm Perm, open func() (io.ReadCloser, error)) (r io.ReadCloser, ok bool, err error)

// Zip writes the given files and folders (each with everything in it) as
// one zip archive, streamed: nothing is gathered first. Media and archives
// are stored, everything else compressed. mark, when set, may watermark
// each file.
func (s *Service) Zip(ctx context.Context, u User, paths []string, w io.Writer, mark Marker) error {
	zw := zip.NewWriter(w)
	for _, p := range paths {
		l, err := s.resolve(ctx, u, p)
		if err != nil {
			return err
		}
		if !l.m.perm.Has(PermRead) {
			return ErrForbidden
		}
		name := path.Base(l.user)
		if l.user == "/" {
			name = "files"
		}
		if err := s.zipTree(ctx, zw, l, l.inner, name, mark, 0); err != nil {
			return err
		}
	}
	return zw.Close()
}

// zipTree writes inner (of l's storage) and everything below it. The
// marker, if any, is dropped at an end-to-end folder: what is below it is
// sealed.
func (s *Service) zipTree(ctx context.Context, zw *zip.Writer, l loc, inner, name string, mark Marker, depth int) error {
	if depth > 64 {
		return nil
	}
	b := l.m.backend
	info, err := b.Stat(ctx, inner)
	if err != nil {
		return mapStorageErr(err)
	}
	if info.IsDir {
		if mark != nil && s.inE2EE(ctx, l.m.key, inner) {
			mark = nil
		}
		if _, err := zw.CreateHeader(&zip.FileHeader{Name: name + "/", Modified: info.ModTime}); err != nil {
			return err
		}
		list, err := b.List(ctx, inner)
		if err != nil {
			return mapStorageErr(err)
		}
		for _, c := range list {
			if err := s.zipTree(ctx, zw, l, c.Path, name+"/"+c.Name, mark, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	open := func() (io.ReadCloser, error) {
		r, err := b.Read(ctx, inner, 0, -1)
		return r, mapStorageErr(err)
	}
	var r io.ReadCloser
	if mark != nil && !s.inE2EE(ctx, l.m.key, inner) {
		mr, ok, err := mark(ctx, path.Base(name), l.m.perm, open)
		if err != nil {
			return err
		}
		if ok {
			r = mr
		}
	}
	if r == nil {
		if r, err = open(); err != nil {
			return err
		}
	}
	defer r.Close()
	method := zip.Deflate
	if storedTypes[strings.ToLower(path.Ext(name))] {
		method = zip.Store
	}
	fw, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: method, Modified: info.ModTime})
	if err != nil {
		return err
	}
	_, err = io.Copy(fw, r)
	return err
}

// storedTypes are already compressed: compressing again costs time for
// nothing.
var storedTypes = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".heic": true, ".mp4": true, ".mov": true,
	".mkv": true, ".webm": true, ".mp3": true, ".m4a": true, ".ogg": true, ".opus": true, ".flac": true, ".zip": true,
	".gz": true, ".7z": true, ".rar": true, ".xz": true, ".zst": true, ".docx": true, ".xlsx": true, ".pptx": true,
	".odt": true, ".ods": true, ".odp": true, ".epub": true, ".pdf": true,
}

// ZipAs writes one file or folder as a zip whose top folder is called name
// (a link's visitor sees the shared folder as "/", which has no name of its
// own); mark as Zip's.
func (s *Service) ZipAs(ctx context.Context, u User, p, name string, w io.Writer, mark Marker) error {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return err
	}
	if !l.m.perm.Has(PermRead) {
		return ErrForbidden
	}
	zw := zip.NewWriter(w)
	if err := s.zipTree(ctx, zw, l, l.inner, name, mark, 0); err != nil {
		return err
	}
	return zw.Close()
}
