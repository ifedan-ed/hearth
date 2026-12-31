package files

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/fault"
	"hearth/internal/storage"
)

// Uploads in chunks, resumable: the web app and the sync apps'
// chunked upload (v2) both use these. Chunks wait in the primary store under
// uploads/<user>/<id>/ until the upload is finished, when they are joined,
// streamed, into the target through Write (so versions, quota and the
// virus scan apply once, to the whole file). A dropped connection loses
// only the chunk in flight; UploadStatus says which chunks arrived.
//
// An upload whose sender says where every chunk goes (StartUploadInPlace,
// PutPart: the web app) is put together as it arrives: the chunks are
// written at their places in one staged file, and the finish reads that
// file once, for its hash and the scan, instead of copying every byte a
// second time (docs/performance.md, "Transfer speed"). Where the primary
// store cannot do this (S3, or a place sealed at rest) the same calls
// keep the chunks as files, as above.
//
// What such an upload rests on:
//
//   - A chunk is recorded by an empty file whose name says its number,
//     place and length and the staged file it went into (partName),
//     written only after the chunk's bytes are flushed there. A record
//     therefore stands for bytes that are in that very staged file, and
//     only records of the upload's own staged file count.
//   - The recorded chunks are always part of one cut of the file: a
//     chunk that overlaps them, or whose number cannot lie where it says
//     among them, is refused (planned).
//   - An id is started once. A second start never gives an upload a new,
//     empty staged file under records of the old one.
//   - The finish seals the staged file before its hash is taken
//     (storage.PartStager.SealParts): it waits until no chunk is being
//     written, by any process, checks with the writers shut out that the
//     records tile the announced length, and from then on no chunk is
//     taken. So no byte can change after it was hashed and scanned,
//     whatever a sender holds open.
//
// Waiting chunks are in no storage's count, so each is bounded as it
// arrives (chunkRoom, partRoom): by the length the upload announced, and
// by the room its place has left less what the person's unfinished
// uploads already hold (uploadsHeld; for a staged file, what was written
// into it, recorded or cut short). A door open to people without an
// account (a link's uploads) makes the announced length compulsory.

// UploadTTL is how long an unfinished upload is kept.
const UploadTTL = 24 * time.Hour

// MaxChunks bounds the chunks of one upload (the sync apps' limit).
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

// partName is the record of chunk n of an upload put together in place:
// size bytes at off of the staged file ref. The number comes first,
// padded as a chunk file's, so the records sort in number order too; the
// staged file's own name comes last, so a record can never be read as
// proof of bytes in another file.
func partName(n int, off, size int64, ref string) string {
	return fmt.Sprintf("%020d.%d.%d.%s", n, off, size, path.Base(ref))
}

// chunkRec is one chunk an upload holds, as its folder's listing tells
// it: a chunk kept as a file (placed false), or the record of one written
// in place, with where it lies and in which staged file (in).
type chunkRec struct {
	n      int
	off    int64
	size   int64
	placed bool
	in     string
}

// recOf reads a listing's entry of an upload's folder; ok false for
// anything that is not a chunk (meta.json).
func recOf(c storage.Info) (h chunkRec, ok bool) {
	if c.IsDir {
		return chunkRec{}, false
	}
	if n, err := strconv.Atoi(c.Name); err == nil {
		return chunkRec{n: n, size: c.Size}, true
	}
	f := strings.Split(c.Name, ".")
	if len(f) != 4 {
		return chunkRec{}, false
	}
	n, err1 := strconv.Atoi(f[0])
	off, err2 := strconv.ParseInt(f[1], 10, 64)
	size, err3 := strconv.ParseInt(f[2], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || n < 1 || off < 0 || size < 0 {
		return chunkRec{}, false
	}
	return chunkRec{n: n, off: off, size: size, placed: true, in: f[3]}, true
}

// validUploadID accepts the ids clients make (the sync apps': up to 64 letters,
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

// upload is an upload as its folder keeps it: what Upload shows, where its
// chunks are put together (Staged; empty when they are kept as files), and
// every chunk it holds with its place.
type upload struct {
	Upload
	Staged string `json:"staged,omitempty"`
	recs   []chunkRec
}

// StartUpload begins an upload with a client's id. dest and size may be
// empty and -1 (the sync apps name them only at the end).
func (s *Service) StartUpload(ctx context.Context, u User, id, dest string, size int64) (Upload, error) {
	return s.startUpload(ctx, u, id, dest, size, false)
}

// StartUploadInPlace is StartUpload for a sender that will say where each
// chunk goes (PutPart) and names the destination and the length now: the
// file is then put together as its chunks arrive, where the primary store
// can do that for the destination.
func (s *Service) StartUploadInPlace(ctx context.Context, u User, id, dest string, size int64) (Upload, error) {
	return s.startUpload(ctx, u, id, dest, size, true)
}

// ErrUploadExists refuses a second start of an upload's id.
var ErrUploadExists = fault.Conflict("upload_exists", "An upload with this id was started already")

func (s *Service) startUpload(ctx context.Context, u User, id, dest string, size int64, inPlace bool) (Upload, error) {
	if !validUploadID(id) {
		return Upload{}, fault.Invalid("upload_id", "Not a valid upload id")
	}
	// An id is started once: a second start would put a new description,
	// and a new, empty staged file, under the chunks the first one holds.
	// (Two first starts of one id at the same instant can both pass
	// here; the later description then stands, and records made for the
	// other staged file do not count under it: upload.)
	if _, err := s.upload(ctx, u.ID, id); err == nil {
		return Upload{}, ErrUploadExists
	} else if err != ErrNotFound {
		return Upload{}, err
	}
	up := upload{Upload: Upload{ID: id, Size: size, Created: time.Now().UTC(), Chunks: []UploadPart{}}}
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
			// And beside what the person's unfinished uploads hold: an
			// upload that cannot fit is told so now, not at its chunks.
			left, err := s.roomBeside(ctx, u, l.user, id)
			if err != nil {
				return Upload{}, err
			}
			if left >= 0 && size > left {
				return Upload{}, ErrQuota
			}
		}
		up.Path = l.user
		if inPlace && size > 0 && s.parts != nil {
			full, _ := stagingOf(l)
			st, ok, err := s.parts.StageParts(ctx, full, size)
			if err != nil {
				return Upload{}, mapStorageErr(err)
			}
			if ok {
				up.Staged = st.Ref
			}
		}
	}
	dir := uploadDir(u.ID, id)
	err := s.primary.MakeDir(ctx, dir)
	if err == nil {
		raw, _ := json.Marshal(up)
		_, err = s.primary.Write(ctx, dir+"/meta.json", bytes.NewReader(raw), int64(len(raw)))
	}
	if err != nil {
		if up.Staged != "" {
			_ = s.store.Unstage(context.WithoutCancel(ctx), up.Staged)
		}
		return Upload{}, mapStorageErr(err)
	}
	return up.Upload, nil
}

// UploadStatus says which chunks of an upload arrived.
func (s *Service) UploadStatus(ctx context.Context, u User, id string) (Upload, error) {
	up, err := s.upload(ctx, u.ID, id)
	return up.Upload, err
}

// upload reads an upload by its owner and id.
func (s *Service) upload(ctx context.Context, uid int64, id string) (upload, error) {
	if !validUploadID(id) {
		return upload{}, ErrNotFound
	}
	return s.uploadIn(ctx, uploadDir(uid, id))
}

// uploadIn reads the upload kept in the folder dir: its meta.json and,
// from the folder's listing, the chunks it holds, in number order.
func (s *Service) uploadIn(ctx context.Context, dir string) (upload, error) {
	r, err := s.primary.Read(ctx, dir+"/meta.json", 0, -1)
	if err != nil {
		return upload{}, ErrNotFound
	}
	var up upload
	err = json.NewDecoder(r).Decode(&up)
	r.Close()
	if err != nil {
		return upload{}, err
	}
	list, err := s.primary.List(ctx, dir)
	if err != nil {
		return upload{}, mapStorageErr(err)
	}
	in := path.Base(up.Staged)
	for _, c := range list {
		// A record counts only in an upload put together in place, and
		// only for the staged file it has; a chunk file only in an
		// upload that keeps them.
		h, ok := recOf(c)
		if !ok || h.placed != (up.Staged != "") || (h.placed && h.in != in) {
			continue
		}
		up.recs = append(up.recs, h)
	}
	sort.Slice(up.recs, func(i, j int) bool { return up.recs[i].n < up.recs[j].n })
	up.Chunks = make([]UploadPart, len(up.recs))
	for i, h := range up.recs {
		up.Chunks[i] = UploadPart{N: h.n, Size: h.size}
	}
	return up, nil
}

// whole checks that the chunks an upload holds make the whole file, of
// size bytes when the finish names a length (-1: it does not), and gives
// its length.
func (up upload) whole(size int64) (int64, error) {
	var total int64
	for i, c := range up.recs {
		if c.n != i+1 && up.recs[0].n == 1 {
			return 0, fault.Conflict("upload_incomplete", "Chunks are missing")
		}
		// Written in place, the chunks must lie one after the other from
		// the start: what their records tile is what was flushed.
		if c.placed && (c.n != i+1 || c.off != total) {
			return 0, fault.Conflict("upload_incomplete", "Chunks are missing")
		}
		total += c.size
	}
	if (size >= 0 && total != size) || (up.Size >= 0 && total != up.Size) {
		return 0, fault.Conflict("upload_incomplete", "The upload is incomplete")
	}
	return total, nil
}

// planned says whether chunk n, size bytes at off, can be a chunk of the
// one cut of the file that the recorded chunks belong to: itself again,
// or a chunk that touches its recorded neighbours and leaves at least a
// byte for every chunk not yet sent between it and the others. Anything
// else (another place for a number that was sent, a range over recorded
// bytes, a number that cannot lie there) is ErrPartOther.
func planned(recs []chunkRec, n int, off, size int64) error {
	// Chunks 1 to n-1 lie before it, a byte each at least.
	if size < 1 || off < int64(n-1) {
		return ErrPartOther
	}
	for _, h := range recs {
		var gap int64
		var between int
		switch {
		case h.n == n:
			if h.off != off || h.size != size {
				return ErrPartOther
			}
			continue
		case h.n < n:
			gap, between = off-(h.off+h.size), n-h.n-1
		default:
			gap, between = h.off-(off+size), h.n-n-1
		}
		if gap < int64(between) || (between == 0 && gap != 0) {
			return ErrPartOther
		}
	}
	return nil
}

// Refusals of an upload put together in place.
var (
	ErrPartOffset = fault.Invalid("chunk_offset", "This upload's chunks must say where they go and how long they are")
	ErrPartRange  = fault.Invalid("chunk_range", "The chunk does not lie inside the upload")
	ErrPartOther  = fault.Conflict("chunk_mismatch", "This chunk does not fit the chunks the upload already has")
	// ErrUploadFinishing refuses a chunk of an upload whose finish has
	// begun: its bytes are hashed, or published.
	ErrUploadFinishing = fault.Conflict("upload_finishing", "This upload is being finished and takes no more chunks")
	// ErrUploadBusy refuses a finish while a chunk is still arriving.
	ErrUploadBusy = fault.Conflict("upload_busy", "A chunk of this upload is still arriving")
)

// sealWait is how long a finish waits for chunks that are still being
// written before it gives up (ErrUploadBusy): a sender finishes only when
// its chunks were answered, so anything still arriving is a chunk whose
// answer was lost, or a connection held open on purpose.
const sealWait = 30 * time.Second

// PutChunk stores chunk n (1 to MaxChunks) of an upload; sending one again
// replaces it.
func (s *Service) PutChunk(ctx context.Context, u User, id string, n int, r io.Reader, size int64) error {
	if n < 1 || n > MaxChunks {
		return fault.Invalid("chunk", "Chunk numbers run from 1 to 10000")
	}
	return s.putChunk(ctx, u, id, n, r, size)
}

// PutChunkAt stores a chunk named by its byte offset (the older
// chunked upload names chunks so); the chunks are joined in offset order.
func (s *Service) PutChunkAt(ctx context.Context, u User, id string, offset int64, r io.Reader, size int64) error {
	if offset < 0 {
		return fault.Invalid("chunk", "Not a chunk offset")
	}
	return s.putChunk(ctx, u, id, int(offset), r, size)
}

// PutPart stores chunk n of an upload started with StartUploadInPlace:
// size bytes that lie at off of the whole. Where the upload is put
// together in place the bytes are written there, flushed, and only then
// recorded; a chunk recorded already is not written again (its bytes are
// on disk: the sender asks again only when the answer was lost), and a
// chunk that does not fit the recorded ones is refused (planned). Once
// the finish has begun no chunk is taken (ErrUploadFinishing). Where the
// upload keeps its chunks as files this is PutChunk, and off says nothing.
func (s *Service) PutPart(ctx context.Context, u User, id string, n int, off int64, r io.Reader, size int64) error {
	if n < 1 || n > MaxChunks {
		return fault.Invalid("chunk", "Chunk numbers run from 1 to 10000")
	}
	up, err := s.upload(ctx, u.ID, id)
	if err != nil {
		return err
	}
	if up.Staged == "" {
		return s.storeChunk(ctx, u, up, n, r, size)
	}
	if s.parts == nil {
		// Staged by a store this one is not (never in one deployment).
		return ErrNotFound
	}
	if off < 0 || size < 0 {
		return ErrPartOffset
	}
	if off > up.Size-size {
		return ErrPartRange
	}
	if err := planned(up.recs, n, off, size); err != nil {
		return err
	}
	for _, h := range up.recs {
		if h.n == n {
			// Read to its end, so the answer finds a sender that is
			// still sending.
			_, err := io.Copy(io.Discard, r)
			return err
		}
	}
	if err := s.partRoom(ctx, u, up); err != nil {
		return err
	}
	if err := s.parts.WritePart(ctx, up.Staged, off, r, size); err != nil {
		if errors.Is(err, storage.ErrSealed) {
			return ErrUploadFinishing
		}
		return mapStorageErr(err)
	}
	s.crash("upload:part-written")
	// Chunks written at the same instant were each judged without the
	// other: the one that comes second here is not recorded if the two do
	// not fit one cut, so the records never contradict each other. The
	// record names the staged file the bytes went into; an upload that
	// is another one by now (dropped and started again meanwhile) gets
	// no record of them.
	now, err := s.upload(ctx, u.ID, id)
	if err != nil {
		return err
	}
	if now.Staged != up.Staged {
		return ErrNotFound
	}
	if err := planned(now.recs, n, off, size); err != nil {
		return err
	}
	// Recorded meanwhile by the same chunk sent again: left alone, since a
	// finish that lists the records while one is replaced can miss it.
	if slices.ContainsFunc(now.recs, func(h chunkRec) bool { return h.n == n }) {
		return nil
	}
	_, err = s.primary.Write(ctx, uploadDir(u.ID, id)+"/"+partName(n, off, size, up.Staged), bytes.NewReader(nil), 0)
	return mapStorageErr(err)
}

// partRoom refuses (ErrQuota) a chunk of an upload put together in place
// when the whole file no longer fits its place beside what the person's
// other unfinished uploads hold. The upload's own staged file is judged
// by the length it announced, never by what lies in it: a chunk sent
// again after it was cut short takes no new room.
func (s *Service) partRoom(ctx context.Context, u User, up upload) error {
	left, err := s.roomBeside(ctx, u, up.Path, up.ID)
	if err != nil {
		return err
	}
	if left >= 0 && up.Size > left {
		return ErrQuota
	}
	return nil
}

// ErrUploadTooLong refuses bytes past the length an upload announced.
var ErrUploadTooLong = fault.New(413, "upload_too_long", "More was sent than the upload announced")

// putChunk stores one chunk of an upload that keeps its chunks as files.
// An upload put together in place takes its chunks through PutPart only:
// without its place a chunk cannot be written.
func (s *Service) putChunk(ctx context.Context, u User, id string, n int, r io.Reader, size int64) error {
	up, err := s.upload(ctx, u.ID, id)
	if err != nil {
		return err
	}
	if up.Staged != "" {
		return ErrPartOffset
	}
	return s.storeChunk(ctx, u, up, n, r, size)
}

// storeChunk stores one chunk as a file, bounded before and while it is
// received (chunkRoom): chunks wait in the primary store outside every
// quota, so an upload that never finishes must not be able to hold more
// than the file it announced, or more than its place has room for.
func (s *Service) storeChunk(ctx context.Context, u User, up upload, n int, r io.Reader, size int64) error {
	allow, over, err := s.chunkRoom(ctx, u, up.Upload, n)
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
	_, err = s.primary.Write(ctx, uploadDir(u.ID, up.ID)+"/"+chunkName(n), r, size)
	if c != nil && c.hit {
		return over
	}
	return mapStorageErr(err)
}

// chunkRoom is how many bytes chunk n of up, an upload that keeps its
// chunks as files, may have (-1: any number) and the refusal for more.
// Two bounds, the smaller counts: what the upload announced, less its
// other chunks; and the room its place has left beside the person's
// other unfinished uploads (roomBeside), less its other chunks too.
func (s *Service) chunkRoom(ctx context.Context, u User, up Upload, n int) (int64, error, error) {
	// This chunk's earlier bytes, if it is sent again, are replaced.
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
	left, err := s.roomBeside(ctx, u, up.Path, up.ID)
	if err != nil || left < 0 {
		return allow, over, err
	}
	if left = max(left-have, 0); allow < 0 || left < allow {
		allow, over = left, ErrQuota
	}
	return allow, over, nil
}

// roomBeside is how many bytes an upload of u going to dest (the person's
// own files when it names no place yet) may hold in all: the room the
// place has left, less what the person's other unfinished uploads hold
// (skip is the upload's own id). -1 where the place has no limit. A file
// being replaced gives its own size back, as the write will judge it.
func (s *Service) roomBeside(ctx context.Context, u User, dest, skip string) (int64, error) {
	named := dest != ""
	if !named {
		dest = "/"
	}
	l, err := s.resolve(ctx, u, dest)
	if err != nil {
		return 0, err
	}
	rd := s.read()
	room, err := rd.room(ctx, l.m)
	if err != nil || room < 0 {
		return -1, err
	}
	if named {
		old, err := rd.entry(ctx, l.m.key, l.inner)
		if err != nil {
			return 0, err
		}
		room += sizeOf(old)
	}
	held, err := s.uploadsHeld(ctx, u.ID, skip)
	if err != nil {
		return 0, err
	}
	return max(room-held, 0), nil
}

// uploadsHeld is how many bytes a person's unfinished uploads hold in the
// primary store, the upload skip left out.
func (s *Service) uploadsHeld(ctx context.Context, uid int64, skip string) (int64, error) {
	ups, err := s.primary.List(ctx, "uploads/"+strconv.FormatInt(uid, 10))
	if err != nil {
		if mapStorageErr(err) == ErrNotFound {
			return 0, nil
		}
		return 0, mapStorageErr(err)
	}
	var total int64
	for _, d := range ups {
		if !d.IsDir || d.Name == skip {
			continue
		}
		up, err := s.uploadIn(ctx, d.Path)
		if err != nil {
			// Finished or dropped since it was listed.
			continue
		}
		total += s.held(ctx, up)
	}
	return total, nil
}

// held is how many bytes one unfinished upload holds. Chunks kept as
// files hold their sizes. A staged file holds what was written into it,
// which a chunk cut short adds to without ever being recorded: so it is
// asked of the store, and never taken for less than the recorded chunks
// say (a store may keep written bytes in less room than their length).
// A staged file that is gone (the finish published it and died before it
// removed the upload) holds nothing.
func (s *Service) held(ctx context.Context, up upload) int64 {
	var recorded int64
	for _, h := range up.recs {
		recorded += h.size
	}
	if up.Staged == "" || s.parts == nil {
		return recorded
	}
	written, err := s.parts.PartsHeld(ctx, up.Staged)
	if errors.Is(err, storage.ErrNotFound) {
		return 0
	}
	if err != nil {
		// Not readable: the whole announced length, the most it can hold.
		return up.Size
	}
	return min(max(recorded, written), up.Size)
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

// FinishUpload makes the file at dest (the upload's own when dest is
// empty) and removes the upload: the chunks kept as files are joined,
// streamed, into the one write path; an upload put together in place is
// sealed, so that nothing can write to it any more, and then published
// as it lies, read once for its hash. size, when the client sends one,
// must match. A refusal keeps the upload for another finish.
func (s *Service) FinishUpload(ctx context.Context, u User, id, dest string, size int64, opt WriteOptions) (Node, bool, error) {
	up, err := s.upload(ctx, u.ID, id)
	if err != nil {
		return Node{}, false, err
	}
	if dest == "" {
		dest = up.Path
	}
	if dest == "" {
		return Node{}, false, fault.Invalid("upload_dest", "No destination for the upload")
	}
	dir := uploadDir(u.ID, id)
	if up.Staged != "" {
		total, err := s.sealUpload(ctx, u, up, size)
		if err != nil {
			return Node{}, false, err
		}
		d, err := s.writeStaged(ctx, u, dest, storage.Staged{Ref: up.Staged, Size: total}, opt)
		if err != nil {
			return Node{}, false, err
		}
		_ = s.primary.Remove(ctx, dir)
		return d.Node, d.Created, nil
	}
	total, err := up.whole(size)
	if err != nil {
		return Node{}, false, err
	}
	r := &chunkReader{ctx: ctx, b: s.primary, dir: dir, chunks: up.Chunks}
	defer r.Close()
	n, created, err := s.Write(ctx, u, dest, r, total, opt)
	if err != nil {
		return Node{}, false, err
	}
	_ = s.primary.Remove(ctx, dir)
	return n, created, nil
}

// sealUpload ends the writing of an upload put together in place and
// gives its length: it waits (sealWait at most) until none of its chunks
// is being written, then reads the upload again, with the writers shut
// out, and seals the staged file only if the chunks recorded for that
// file make the whole. What is hashed after this is what every writer
// left, and none can come back. An upload that is not whole stays open
// for its missing chunks; one sealed by an earlier finish that was then
// refused (the quota, a taken name) is found sealed and whole again.
func (s *Service) sealUpload(ctx context.Context, u User, up upload, size int64) (int64, error) {
	if s.parts == nil {
		// Staged by a store this one is not (never in one deployment).
		return 0, ErrNotFound
	}
	wait, cancel := context.WithTimeout(ctx, sealWait)
	defer cancel()
	var total int64
	err := s.parts.SealParts(wait, up.Staged, func() error {
		now, err := s.upload(ctx, u.ID, up.ID)
		if err != nil {
			return err
		}
		if now.Staged != up.Staged {
			return ErrNotFound
		}
		total, err = now.whole(size)
		return err
	})
	if err != nil && ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		return 0, ErrUploadBusy
	}
	return total, mapStorageErr(err)
}

// AbortUpload drops an upload and its chunks.
func (s *Service) AbortUpload(ctx context.Context, u User, id string) error {
	if !validUploadID(id) {
		return ErrNotFound
	}
	return mapStorageErr(s.dropUpload(ctx, uploadDir(u.ID, id)))
}

// dropUpload removes an upload's folder and, first, the staged bytes it
// was being put together in (left alone they would wait for the
// staged-bytes sweep).
func (s *Service) dropUpload(ctx context.Context, dir string) error {
	if r, err := s.primary.Read(ctx, dir+"/meta.json", 0, -1); err == nil {
		var up upload
		err = json.NewDecoder(r).Decode(&up)
		r.Close()
		if err == nil && up.Staged != "" {
			_ = s.store.Unstage(context.WithoutCancel(ctx), up.Staged)
		}
	}
	return s.primary.Remove(ctx, dir)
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
			if err := s.dropUpload(ctx, up.Path); err == nil {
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
