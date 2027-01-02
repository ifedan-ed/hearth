package files

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/atrest"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/e2ee"
	"hearth/internal/fault"
	"hearth/internal/files/section"
	"hearth/internal/sealstream"
	"hearth/internal/storage"
)

// File encryption, as the file tree sees it (decisions.md, "file
// encryption"). A folder (or a whole account or team folder, by its root)
// is marked in crypt_folders:
//
//   - mode "rest": what is written there is sealed by internal/atrest under
//     the storage owner's key. Turning it on or off converts the files
//     already there in the background (Convert), so nothing changes behind
//     the owner's back and nothing is left half done;
//   - mode "e2ee": the browser encrypts. Only names the browser made (32
//     hex digits) may be written there, the folder's signed metadata is
//     kept here for its members, and the server never makes previews.
//
// The mark hangs on the folder's entry, so it moves with the folder. The
// owner of a storage's keys is its storage key ("home:5", "tf:3").

// Encryption modes and states as stored and shown.
const (
	CryptRest = "rest"
	CryptE2EE = "e2ee"
	CryptNone = "none"

	cryptOn         = "on"
	cryptEncrypting = "encrypting"
	cryptDecrypting = "decrypting"
)

// Refusals about encryption.
var (
	ErrCryptNotEmpty  = fault.Conflict("crypt_not_empty", "End-to-end encryption can only be turned on for an empty folder")
	ErrCryptInside    = fault.Conflict("crypt_inside", "This folder is already inside an encrypted folder")
	ErrCryptE2EEName  = fault.Conflict("crypt_e2ee_folder", "This folder is end-to-end encrypted: add and change files from the web app")
	ErrCryptNotSealed = fault.Conflict("crypt_not_sealed", "This folder is end-to-end encrypted: only files encrypted on your device can be stored in it")
	ErrCryptBoundary  = fault.Conflict("crypt_boundary", "Files cannot be moved or copied into or out of an end-to-end encrypted folder here")
	ErrCryptNoKeys    = fault.Conflict("crypt_no_keys", "Set up your encryption keys first")
	ErrCryptCounter   = fault.Conflict("crypt_counter", "The folder changed meanwhile; reload it and try again")
	ErrCryptMetadata  = fault.Invalid("crypt_metadata", "The folder's encryption metadata is not valid")
	ErrCryptNotHere   = fault.Invalid("crypt_unsupported", "Encryption can be turned on only for your own files and libraries that were team folders")
	ErrCryptBusy      = fault.Conflict("crypt_busy", "The folder is still being converted; try again when it is done")
	errCryptConverted = errors.New("files: some files were busy; conversion continues later")
)

// e2eeName is the only name allowed inside an end-to-end folder: what the
// browser makes for each file and folder.
var e2eeName = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Crypt is a folder's encryption as the API shows it: on the folder
// listed (whatever it is inside) and on each child that is itself marked.
type Crypt struct {
	Mode  string `json:"mode"`
	State string `json:"state"`
	// Root is the marked folder in the asker's tree ("" when it is above
	// what they can see, as for a share of a folder inside it); RootID its
	// id.
	Root   string `json:"root"`
	RootID int64  `json:"rootId"`
	// Own: the node itself is the marked folder.
	Own   bool  `json:"own"`
	Done  int64 `json:"done"`
	Total int64 `json:"total"`
}

// marker is one encrypted folder of a storage.
type marker struct {
	entryID     int64
	mode, state string
	path        string
	done, total int64
}

func markersOf(ctx context.Context, q *store.Queries, key string) ([]marker, error) {
	rows, err := q.CryptFoldersOfStorage(ctx, key)
	if err != nil {
		return nil, err
	}
	out := make([]marker, len(rows))
	for i, r := range rows {
		out[i] = marker{entryID: r.EntryID, mode: r.Mode, state: r.State, path: r.Path, done: r.Done, total: r.Total}
	}
	return out, nil
}

// nearest is the deepest marker of mode (any mode: "") at inner or above;
// strict leaves inner itself out.
func nearest(ms []marker, inner, mode string, strict bool) *marker {
	var best *marker
	for i := range ms {
		m := &ms[i]
		if (mode != "" && m.mode != mode) || !storage.Within(inner, m.path) || (strict && m.path == inner) {
			continue
		}
		if best == nil || len(m.path) > len(best.path) {
			best = m
		}
	}
	return best
}

// sealsAt says whether a file written at inner is sealed at rest.
func sealsAt(ms []marker, inner string) bool {
	m := nearest(ms, inner, CryptRest, false)
	return m != nil && m.state != cryptDecrypting
}

// ------------------------------------------------------------- the policy --

// CryptPolicy tells internal/atrest which writes to seal. It reads the
// layout of the primary store (homePrefix, teamPrefix, previews, versions,
// uploads) and the marks in Postgres; it needs nothing else, so it is made
// before the files service and handed to the store wrapper.
type CryptPolicy struct {
	pool *pgxpool.Pool
	keys interface {
		Has(ctx context.Context, owner string) (bool, error)
	}
}

// NewCryptPolicy makes the policy.
func NewCryptPolicy(pool *pgxpool.Pool, keys interface {
	Has(ctx context.Context, owner string) (bool, error)
}) *CryptPolicy {
	return &CryptPolicy{pool: pool, keys: keys}
}

// uploadsOwner seals every chunk of a chunked upload: they are never
// anyone's files, so they need no choice, and an upload into an encrypted
// folder never lies on disk in the clear while it assembles.
const uploadsOwner = "uploads"

// placeOf splits a full path of the primary store: the storage key and
// path inside it for people's and team folders' files; the file id for
// previews and versions; "uploads" for chunks.
func placeOf(full string) (key, inner string, fileID int64, uploads bool) {
	parts := strings.SplitN(full, "/", 4)
	switch {
	case len(parts) >= 3 && parts[0] == "users" && parts[2] == "files":
		key = "home:" + parts[1]
	case len(parts) >= 3 && parts[0] == "teamfolders" && parts[2] == "files":
		key = "tf:" + parts[1]
	case len(parts) >= 2 && (parts[0] == "previews" || parts[0] == "versions"):
		id, err := strconv.ParseInt(parts[1], 10, 64)
		if err == nil {
			return "", "", id, false
		}
		return "", "", 0, false
	case len(parts) >= 1 && parts[0] == "uploads":
		return "", "", 0, true
	default:
		return "", "", 0, false
	}
	if _, err := strconv.ParseInt(parts[1], 10, 64); err != nil {
		return "", "", 0, false
	}
	if len(parts) == 4 {
		inner = parts[3]
	}
	return key, inner, 0, false
}

// SealFor implements atrest.Policy.
func (p *CryptPolicy) SealFor(ctx context.Context, full string) (string, bool, error) {
	key, inner, fileID, uploads := placeOf(full)
	if uploads {
		return uploadsOwner, true, nil
	}
	q := store.New(p.pool)
	if fileID != 0 {
		e, err := q.GetEntryByID(ctx, fileID)
		if db.NotFound(err) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		key, inner = e.StorageKey, e.Path
	}
	if key == "" || !(strings.HasPrefix(key, "home:") || strings.HasPrefix(key, "tf:")) {
		return "", false, nil
	}
	if has, err := p.keys.Has(ctx, key); err != nil || !has {
		return "", false, err
	}
	ms, err := markersOf(ctx, q, key)
	if err != nil {
		return "", false, err
	}
	return key, sealsAt(ms, inner), nil
}

// MaySeal implements atrest.Policy: only storages that have a key can hold
// files sealed at rest; previews, versions, trash and uploads may always.
func (p *CryptPolicy) MaySeal(ctx context.Context, dir string) (bool, error) {
	key, _, _, _ := placeOf(dir)
	parts := strings.SplitN(dir, "/", 2)
	switch parts[0] {
	case "previews", "versions", "trash", "uploads":
		return true, nil
	}
	if key == "" {
		return false, nil
	}
	return p.keys.Has(ctx, key)
}

// ------------------------------------------------- what the API shows --

// annotate sets Crypt on a listed folder and on its marked children.
func (s *Service) annotate(ctx context.Context, l loc, dir *Node, children []Node) error {
	if !strings.HasPrefix(l.m.key, "home:") && !strings.HasPrefix(l.m.key, "tf:") {
		return nil
	}
	ms, err := markersOf(ctx, store.New(s.pool), l.m.key)
	if err != nil || len(ms) == 0 {
		return err
	}
	if m := nearest(ms, l.inner, "", false); m != nil {
		dir.Crypt = s.cryptOf(l.m, m, m.path == l.inner)
	}
	for i := range children {
		c := &children[i]
		if c.Mount != "" || !c.IsDir {
			continue
		}
		inner := joinPath(l.inner, c.Name)
		for j := range ms {
			if ms[j].path == inner {
				c.Crypt = s.cryptOf(l.m, &ms[j], true)
			}
		}
	}
	return nil
}

func (s *Service) cryptOf(m *mount, mk *marker, own bool) *Crypt {
	c := &Crypt{Mode: mk.mode, State: mk.state, RootID: mk.entryID, Own: own, Done: mk.done, Total: mk.total}
	if storage.Within(mk.path, m.root) {
		c.Root = userPathOf(m, mk.path)
	}
	return c
}

// CryptOf is the encryption of one path, for the folder details.
func (s *Service) CryptOf(ctx context.Context, u User, p string) (*Crypt, error) {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return nil, err
	}
	ms, err := markersOf(ctx, store.New(s.pool), l.m.key)
	if err != nil {
		return nil, err
	}
	m := nearest(ms, l.inner, "", false)
	if m == nil {
		return nil, nil
	}
	return s.cryptOf(l.m, m, m.path == l.inner), nil
}

// e2eeRoot is the end-to-end folder that contains inner (strictly above
// it), or nil.
func (s *Service) e2eeRoot(ctx context.Context, key, inner string) (*marker, error) {
	if !strings.HasPrefix(key, "home:") && !strings.HasPrefix(key, "tf:") {
		return nil, nil
	}
	ms, err := markersOf(ctx, store.New(s.pool), key)
	if err != nil {
		return nil, err
	}
	return nearest(ms, inner, CryptE2EE, true), nil
}

// checkE2EEName refuses a name the browser did not make inside an
// end-to-end folder (a sync client's upload, a plain new folder): such a
// file could be read by the server, and no member could see its name. It
// says whether l is inside one, where a file's bytes must be sealed too
// (checkSealed).
func (s *Service) checkE2EEName(ctx context.Context, l loc) (inside bool, err error) {
	m, err := s.e2eeRoot(ctx, l.m.key, l.inner)
	if err != nil || m == nil {
		return false, err
	}
	if !e2eeName.MatchString(storage.Name(l.inner)) {
		return true, ErrCryptE2EEName
	}
	return true, nil
}

// headOf reads the first bytes of a file's content, enough for
// checkSealed, and gives the whole content back as body. A read that
// fails meets its error again in body, after what came before it.
func headOf(r io.Reader) (head []byte, body io.Reader) {
	head = make([]byte, sealstream.HeaderLen)
	n, err := io.ReadFull(r, head)
	head = head[:n]
	if err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			err = io.EOF
		}
		return head, io.MultiReader(bytes.NewReader(head), failing{err})
	}
	return head, io.MultiReader(bytes.NewReader(head), r)
}

// failing is a reader that only fails.
type failing struct{ err error }

func (f failing) Read([]byte) (int, error) { return 0, f.err }

// checkSealed refuses content for an end-to-end folder that does not
// begin as the sealed format does (docs/encryption.md): a program without
// the keys that writes over a file there would otherwise store it in the
// clear. Only the header is looked at, so this stops a mistake, not
// someone who sets out to store a file nobody can open.
func checkSealed(head []byte) error {
	if _, keyed, err := sealstream.ParseFixed(head); err != nil || keyed {
		return ErrCryptNotSealed
	}
	return nil
}

// checkUntrash is both checks for an item coming back from the trash to
// inner: it may have been deleted before the folder was end to end, when
// its name and content were plain. A folder is judged by that time alone,
// its files are not read.
func (h *held) checkUntrash(ctx context.Context, key, inner string, it store.TrashItem) error {
	if !strings.HasPrefix(key, "home:") && !strings.HasPrefix(key, "tf:") {
		return nil
	}
	ms, err := markersOf(ctx, h.q, key)
	if err != nil {
		return err
	}
	m := nearest(ms, inner, CryptE2EE, true)
	if m == nil {
		return nil
	}
	if !e2eeName.MatchString(storage.Name(inner)) {
		return ErrCryptE2EEName
	}
	if it.IsDir {
		on, err := h.q.CryptFolder(ctx, m.entryID)
		if err != nil {
			return err
		}
		if it.DeletedAt.Before(on.SetAt) {
			return ErrCryptNotSealed
		}
		return nil
	}
	r, err := h.s.store.Read(ctx, trashPath(it.ID), 0, sealstream.HeaderLen)
	if err != nil {
		return mapStorageErr(err)
	}
	defer r.Close()
	head, _ := headOf(r)
	return checkSealed(head)
}

// checkE2EEMove refuses moving or copying across an end-to-end folder's
// edge, copying an end-to-end folder (the copy would lose its keys), and
// moving one where no folder can be end to end (a library that was no team
// folder): nothing there would treat it as one.
func (s *Service) checkE2EEMove(ctx context.Context, src, dst loc, copying bool) error {
	a, err := s.e2eeRoot(ctx, src.m.key, src.inner)
	if err != nil {
		return err
	}
	b, err := s.e2eeRoot(ctx, dst.m.key, dst.inner)
	if err != nil {
		return err
	}
	if (a == nil) != (b == nil) || (a != nil && a.entryID != b.entryID) {
		return ErrCryptBoundary
	}
	if a != nil && !e2eeName.MatchString(storage.Name(dst.inner)) {
		return ErrCryptE2EEName
	}
	if strings.HasPrefix(src.m.key, "home:") || strings.HasPrefix(src.m.key, "tf:") {
		ms, err := markersOf(ctx, store.New(s.pool), src.m.key)
		if err != nil {
			return err
		}
		for _, m := range ms {
			if m.mode == CryptE2EE && storage.Within(m.path, src.inner) {
				if copying || !strings.HasPrefix(dst.m.key, "home:") && !strings.HasPrefix(dst.m.key, "tf:") {
					return ErrCryptBoundary
				}
			}
		}
	}
	return nil
}

// inE2EE reports whether a file is inside an end-to-end folder (no server
// previews).
func (s *Service) inE2EE(ctx context.Context, key, inner string) bool {
	m, err := s.e2eeRoot(ctx, key, inner)
	return err == nil && m != nil
}

// EndToEnd says whether the item at p is inside an end-to-end encrypted
// folder (sealed bytes the server cannot read: never watermarked, never
// previewed). Unknown paths answer false; the read that follows refuses
// them.
func (s *Service) EndToEnd(ctx context.Context, u User, p string) bool {
	l, err := s.resolve(ctx, u, p)
	return err == nil && s.inE2EE(ctx, l.m.key, l.inner)
}

// ------------------------------------------------ turning it on and off --

// ConvertJob is a background conversion: the files under Path of storage
// Key made to match their folders' encryption; Entry, when set, is the
// mark whose state finishes with it.
type ConvertJob struct {
	Key   string `json:"key"`
	Path  string `json:"path"`
	Entry int64  `json:"entry,omitempty"`
}

// SetCryptJobs installs how conversions are queued (internal/app, on the
// job runner).
func (s *Service) SetCryptJobs(enqueue func(ctx context.Context, j ConvertJob) error) {
	s.cryptJobs = enqueue
}

// rest is the at-rest wrapper of the primary store, or nil when it is not
// wrapped (tests of other parts).
func (s *Service) rest() *atrest.Backend {
	b, _ := s.primary.(*atrest.Backend)
	return b
}

// SetEncryption turns a folder's encryption to mode (CryptRest, CryptE2EE
// or CryptNone). End to end needs the folder empty and the first metadata
// (counter 1) signed by the asker. Returns the folder's new state.
func (s *Service) SetEncryption(ctx context.Context, u User, p, mode string, envelope []byte) (*Crypt, error) {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return nil, err
	}
	if u.Guest || u.scope != nil {
		return nil, ErrForbidden
	}
	switch l.m.kind {
	case MountHome:
		if l.m.point != "" || l.m.root != "" {
			return nil, ErrCryptNotHere
		}
	case MountLibrary:
		// Only a library that was a team folder ("tf:"), for those who can
		// edit it, as the team folder allowed before sharing step S5 made
		// it a space's library. Other libraries never could.
		if !strings.HasPrefix(l.m.key, "tf:") {
			return nil, ErrCryptNotHere
		}
		if !l.m.perm.Has(PermUpdate | PermCreate | PermDelete) {
			return nil, ErrForbidden
		}
	default:
		return nil, ErrCryptNotHere
	}
	e, err := s.ensure(ctx, l.m.key, l.m.backend, l.inner)
	if err != nil {
		return nil, err
	}
	if !e.IsDir {
		return nil, ErrNotDir
	}
	q := store.New(s.pool)
	ms, err := markersOf(ctx, q, l.m.key)
	if err != nil {
		return nil, err
	}
	var own *marker
	for i := range ms {
		if ms[i].entryID == e.ID {
			own = &ms[i]
		}
	}
	if own != nil && own.state != cryptOn {
		// Asked again for what is under way: its job is queued again, in
		// case it was never queued or gave up.
		switch {
		case mode == CryptRest && own.state == cryptEncrypting:
			if _, _, err := s.keyring.Current(ctx, l.m.key); err != nil {
				return nil, err
			}
		case mode == CryptNone && own.state == cryptDecrypting:
		default:
			return nil, ErrCryptBusy
		}
		if err := s.queueConvert(ctx, ConvertJob{Key: l.m.key, Path: l.inner, Entry: e.ID}); err != nil {
			return nil, err
		}
		return s.CryptOf(ctx, u, p)
	}
	switch mode {
	case CryptRest:
		if own != nil && own.mode == CryptRest {
			return s.CryptOf(ctx, u, p)
		}
		if own != nil || nearest(ms, l.inner, "", true) != nil {
			return nil, ErrCryptInside
		}
		if s.rest() == nil {
			return nil, ErrCryptNotHere
		}
		// The folder's "crypt" changes for sync clients: numbered with the
		// change, and so are the marks merged into it (feed.go).
		err = s.feedTx(ctx, func(q *store.Queries, t *numbers) error {
			// Marks inside merge into this one.
			below, err := q.CryptFoldersBelow(ctx, store.CryptFoldersBelowParams{StorageKey: l.m.key, Path: l.inner})
			if err != nil {
				return err
			}
			var merged []int64
			for _, b := range below {
				if b.Mode == CryptRest {
					if err := q.DeleteCryptFolder(ctx, b.EntryID); err != nil {
						return err
					}
					merged = append(merged, b.EntryID)
				}
			}
			uid := u.ID
			if err := q.SetCryptFolder(ctx, store.SetCryptFolderParams{EntryID: e.ID, Mode: CryptRest, State: cryptEncrypting, SetBy: &uid}); err != nil {
				return err
			}
			for _, id := range append(merged, e.ID) {
				if err := t.entry(ctx, q, id); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		// The owner's key exists from now on, so listings look for it.
		if _, _, err := s.keyring.Current(ctx, l.m.key); err != nil {
			return nil, err
		}
		if err := s.queueConvert(ctx, ConvertJob{Key: l.m.key, Path: l.inner, Entry: e.ID}); err != nil {
			return nil, err
		}
	case CryptE2EE:
		if l.m.kind != MountHome || l.inner == "" {
			return nil, ErrCryptNotHere
		}
		// A folder made end to end at birth (folderpolicy.go) takes its
		// first metadata here, once; one that has it is done already.
		if own != nil && own.mode == CryptE2EE {
			if _, err := q.CryptMetadata(ctx, e.ID); !db.NotFound(err) {
				if err != nil {
					return nil, err
				}
				return s.CryptOf(ctx, u, p)
			}
		} else if own != nil || nearest(ms, l.inner, CryptE2EE, true) != nil {
			return nil, ErrCryptInside
		}
		if err := s.checkEmpty(ctx, l); err != nil {
			return nil, err
		}
		id, err := q.CryptIdentity(ctx, u.ID)
		if db.NotFound(err) {
			return nil, ErrCryptNoKeys
		}
		if err != nil {
			return nil, err
		}
		if !e2ee.CheckEnvelope(envelope, e.ID, 1, [][]byte{id.PublicBundle}) {
			return nil, ErrCryptMetadata
		}
		err = s.feedTx(ctx, func(q *store.Queries, t *numbers) error {
			uid := u.ID
			if err := q.SetCryptFolder(ctx, store.SetCryptFolderParams{EntryID: e.ID, Mode: CryptE2EE, State: cryptOn, SetBy: &uid}); err != nil {
				return err
			}
			if err := q.InsertCryptMetadata(ctx, store.InsertCryptMetadataParams{EntryID: e.ID, Counter: 1, Envelope: envelope, UpdatedBy: &uid, SignerPublic: id.PublicBundle}); err != nil {
				return err
			}
			return t.entry(ctx, q, e.ID)
		})
		if err != nil {
			if db.IsUniqueViolation(err) {
				return nil, ErrCryptCounter
			}
			return nil, err
		}
	case CryptNone:
		switch {
		case own == nil:
			if nearest(ms, l.inner, "", true) != nil {
				return nil, ErrCryptInside
			}
			return nil, nil
		case own.mode == CryptE2EE:
			if err := s.checkEmpty(ctx, l); err != nil {
				return nil, fault.Conflict("crypt_not_empty", "Empty the folder before turning end-to-end encryption off")
			}
			if err := s.feedTx(ctx, func(q *store.Queries, t *numbers) error {
				if err := q.DeleteCryptFolder(ctx, e.ID); err != nil {
					return err
				}
				return t.entry(ctx, q, e.ID)
			}); err != nil {
				return nil, err
			}
		default:
			if err := q.SetCryptFolderState(ctx, store.SetCryptFolderStateParams{EntryID: e.ID, State: cryptDecrypting}); err != nil {
				return nil, err
			}
			if err := s.queueConvert(ctx, ConvertJob{Key: l.m.key, Path: l.inner, Entry: e.ID}); err != nil {
				return nil, err
			}
		}
	default:
		return nil, fault.Invalid("crypt_mode", "Unknown encryption mode")
	}
	s.audit(ctx, u, l, mode)
	return s.CryptOf(ctx, u, p)
}

// audit records the change in the folder's activity.
func (s *Service) audit(ctx context.Context, u User, l loc, mode string) {
	e, _ := s.entry(ctx, l.m.key, l.inner)
	s.activity(ctx, u, l, "encryption", e, map[string]any{"mode": mode})
}

// checkEmpty refuses a folder with anything in it, on storage or in the
// cache.
func (s *Service) checkEmpty(ctx context.Context, l loc) error {
	infos, err := l.m.backend.List(ctx, l.inner)
	if err != nil {
		return mapStorageErr(err)
	}
	if len(infos) > 0 {
		return ErrCryptNotEmpty
	}
	return nil
}

func (s *Service) queueConvert(ctx context.Context, j ConvertJob) error {
	if s.cryptJobs == nil {
		// No job runner (a test): convert now.
		return s.Convert(ctx, j)
	}
	return s.cryptJobs(ctx, j)
}

// afterTransfer queues a conversion of something moved or copied into a
// storage that encrypts, or out of one: its files then match their new
// folder. Until it runs they stay readable (a sealed file opens wherever
// it is).
func (s *Service) afterTransfer(ctx context.Context, src, dst loc) {
	if s.rest() == nil || !dst.m.versioned {
		return
	}
	for _, key := range []string{src.m.key, dst.m.key} {
		if has, err := s.keyring.Has(ctx, key); err == nil && has {
			if err := s.queueConvert(ctx, ConvertJob{Key: dst.m.key, Path: dst.inner}); err != nil {
				s.log.ErrorContext(ctx, "encryption: conversion not queued", "key", dst.m.key, "path", dst.inner, "err", err)
			}
			return
		}
	}
}

// KeyJob is a background look for files sealed under the key of another
// storage than the one they are in; Owner, when set, is the storage that
// is gone, whose keys go once nothing needs them.
type KeyJob struct {
	Owner string `json:"owner,omitempty"`
}

// SetKeyJobs installs how key jobs are queued (internal/app).
func (s *Service) SetKeyJobs(enqueue func(ctx context.Context, j KeyJob) error) {
	s.keyJobs = enqueue
}

// dropKeys has the keys of a storage that was removed deleted, once no
// file outside it is sealed under them.
func (s *Service) dropKeys(ctx context.Context, owner string) error {
	if s.rest() == nil {
		return nil
	}
	if has, err := s.keyring.Has(ctx, owner); err != nil || !has {
		return err
	}
	if s.keyJobs == nil {
		// No job runner (a test): now.
		return s.SettleKeys(ctx, KeyJob{Owner: owner})
	}
	return s.keyJobs(ctx, KeyJob{Owner: owner})
}

// settlePasses bounds how often one run of SettleKeys goes over the files;
// the job's next attempt goes on.
const settlePasses = 4

// SettleKeys makes every stored file that is sealed under another
// storage's key match the place it is in: opened, or sealed under that
// place's own key. A move takes the sealed bytes along and its conversion
// (afterTransfer) may not have been made: cut short, or, for libraries
// before 2 January 2027, never. With j.Owner only that storage's keys are
// looked for, and they are deleted when a whole pass over every file row
// finds none sealed under them. Rows are walked by id, which a move
// keeps, so nothing slips past by moving. Running it again is harmless.
func (s *Service) SettleKeys(ctx context.Context, j KeyJob) error {
	r := s.rest()
	if r == nil {
		return nil
	}
	q := store.New(s.pool)
	keys, err := q.CryptKeyOwners(ctx)
	if err != nil {
		return err
	}
	owners := map[[sealstream.KeyIDLen]byte]string{}
	for _, k := range keys {
		if j.Owner == "" || k.Owner == j.Owner {
			owners[[sealstream.KeyIDLen]byte(k.ID)] = k.Owner
		}
	}
	if len(owners) == 0 {
		return nil
	}
	// The regular scan leaves the libraries out: files there that have no
	// row yet get one.
	libs, err := q.LibraryStorages(ctx)
	if err != nil {
		return err
	}
	for _, key := range libs {
		if _, err := s.Scan(ctx, key); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	for range settlePasses {
		found, err := s.settlePass(ctx, r, owners, j.Owner == "")
		if err != nil {
			return err
		}
		if !found {
			if j.Owner == "" {
				return nil
			}
			return q.DeleteCryptKeys(ctx, j.Owner)
		}
	}
	return errCryptConverted
}

// settlePass looks at every file once and converts what is sealed under a
// key of owners and is not in that owner's storage; found says there was
// any. A file that cannot be converted now fails the pass at its end. With
// all, owners are the keys of everybody, and a file whose key is not among
// them is written to the log: only a database backup still has it.
func (s *Service) settlePass(ctx context.Context, r *atrest.Backend, owners map[[sealstream.KeyIDLen]byte]string, all bool) (found bool, err error) {
	q, pol := store.New(s.pool), NewCryptPolicy(s.pool, s.keyring)
	changed := map[string]bool{}
	var failed error
	for after := int64(0); ; {
		rows, err := q.StoredFilesAfter(ctx, after)
		if err != nil {
			return found, err
		}
		if len(rows) == 0 {
			break
		}
		for _, f := range rows {
			after = f.ID
			full, ok := fullPath(f.StorageKey, f.Path)
			if !ok {
				continue
			}
			left, err := s.leftSealed(ctx, r, owners, f, full, all)
			if err == nil && left {
				found = true
				// What is in the trash is sealed when its storage has a key.
				owner := f.Home
				var seal bool
				if f.Home != f.StorageKey {
					seal, err = s.keyring.Has(ctx, f.Home)
				} else {
					owner, seal, err = pol.SealFor(ctx, full)
				}
				if err == nil {
					_, err = s.convertFile(ctx, r, f.StorageKey, f.Path, f.ID, full, owner, seal)
				}
				changed[f.StorageKey] = true
			}
			if ctx.Err() != nil {
				return found, ctx.Err()
			}
			if err != nil {
				if !errors.Is(err, ErrLocked) {
					s.log.ErrorContext(ctx, "encryption: a file sealed under another storage's key was not converted", "file", full, "err", err)
				}
				failed = errCryptConverted
			}
		}
	}
	for key := range changed {
		if _, ok := StoragePrefix(key); ok {
			if err := s.relook(ctx, key); err != nil {
				return found, err
			}
		}
	}
	return found, failed
}

// leftSealed says whether a file or a version of it is sealed under a key
// of owners, other than its own storage's.
func (s *Service) leftSealed(ctx context.Context, r *atrest.Backend, owners map[[sealstream.KeyIDLen]byte]string, f store.StoredFilesAfterRow, full string, all bool) (bool, error) {
	paths := []string{full}
	for _, v := range f.Versions {
		paths = append(paths, versionPath(f.ID, v))
	}
	for _, p := range paths {
		id, sealed, err := r.SealedBy(ctx, p)
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return false, err
		}
		switch owner, ok := owners[id]; {
		case !sealed:
		case ok && owner != f.Home:
			return true, nil
		case !ok && all:
			s.log.ErrorContext(ctx, "encryption: the key of a stored file is gone", "file", p, "storage", f.StorageKey, "path", f.Path)
		}
	}
	return false, nil
}

// fullPath is where a storage's path, or a path in a trash item ("trash:7"),
// is in the primary store.
func fullPath(key, inner string) (string, bool) {
	base, ok := StoragePrefix(key)
	if idText, trash := strings.CutPrefix(key, "trash:"); trash {
		id, err := strconv.ParseInt(idText, 10, 64)
		base, ok = trashPath(id), err == nil
	}
	if !ok {
		return "", false
	}
	if inner == "" {
		return base, true
	}
	return base + "/" + inner, true
}

// Convert makes the files under a path match their folders' encryption:
// each file, its versions and its previews are sealed or opened as their
// folder now says, under the owner's current key. Files busy (locked by
// someone) are left for the job's next attempt. Finishes the mark's state
// when the job carries one.
func (s *Service) Convert(ctx context.Context, j ConvertJob) error {
	r := s.rest()
	if r == nil {
		return nil
	}
	q := store.New(s.pool)
	if j.Entry != 0 {
		// The folder may have moved since the job was queued.
		e, err := q.GetEntryByID(ctx, j.Entry)
		if db.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		j.Key, j.Path = e.StorageKey, e.Path
	}
	if _, ok := StoragePrefix(j.Key); !ok {
		return nil // in the trash meanwhile
	}
	pol := NewCryptPolicy(s.pool, s.keyring)
	files, err := q.FilesBelow(ctx, store.FilesBelowParams{StorageKey: j.Key, Path: j.Path})
	if err != nil {
		return err
	}
	total := int64(len(files))
	busy, changed := false, false
	for i, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		full, _ := fullPath(j.Key, f.Path)
		owner, seal, err := pol.SealFor(ctx, full)
		if err != nil {
			return err
		}
		switch did, err := s.convertFile(ctx, r, j.Key, f.Path, f.ID, full, owner, seal); {
		case errors.Is(err, ErrLocked):
			busy = true
			continue
		case errors.Is(err, atrest.ErrNoKey):
			// Nobody can open it any more: the rest is still converted.
			s.log.ErrorContext(ctx, "encryption: the key of a stored file is gone", "file", full)
		case err != nil:
			return err
		default:
			changed = changed || did
		}
		if j.Entry != 0 && (i%50 == 49 || i == len(files)-1) {
			_ = q.SetCryptFolderProgress(ctx, store.SetCryptFolderProgressParams{EntryID: j.Entry, Done: int64(i + 1), Total: total})
		}
	}
	if changed {
		if err := s.relook(ctx, j.Key); err != nil {
			return err
		}
	}
	if busy {
		return errCryptConverted
	}
	if j.Entry != 0 {
		row, err := q.CryptFolder(ctx, j.Entry)
		if db.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		switch row.State {
		case cryptEncrypting:
			err = q.SetCryptFolderState(ctx, store.SetCryptFolderStateParams{EntryID: j.Entry, State: cryptOn})
		case cryptDecrypting:
			// The folder is plain again: its "crypt" goes, numbered with it.
			err = s.feedTx(ctx, func(q *store.Queries, t *numbers) error {
				if err := q.DeleteCryptFolder(ctx, j.Entry); err != nil {
					return err
				}
				return t.entry(ctx, q, j.Entry)
			})
		}
		if err != nil {
			return err
		}
		s.log.InfoContext(ctx, "encryption: folder converted", "entry", j.Entry, "state", row.State, "files", total)
	}
	return nil
}

// convertFile makes one stored file, its versions and its previews sealed
// under owner's key, or opened, and says whether any was not so yet.
// ErrLocked: somebody has it open.
func (s *Service) convertFile(ctx context.Context, r *atrest.Backend, key, inner string, id int64, full, owner string, seal bool) (changed bool, err error) {
	lk, err := s.locks.Acquire(ctx, 0, key, inner, false, false, "Hearth encryption", 2*time.Minute)
	if err != nil {
		return false, err
	}
	defer func() { _ = s.locks.Release(ctx, lk.Token) }()
	// The file itself last: a conversion cut short is then seen by it.
	if changed, err = s.reencodeAside(ctx, r, id, owner, seal); err != nil {
		return changed, err
	}
	// Rewritten under an exclusive hold of its place, and only if the
	// file is still the one at it: otherwise a write that was already
	// past its lock check could publish between this rewrite's read
	// and its write, and be overwritten with the older bytes.
	err = s.hold(ctx, section.Set{Excl: []section.Place{place(key, inner)}}, func(h *held) error {
		cur, err := h.entry(ctx, key, inner)
		if err != nil || cur == nil || cur.ID != id {
			return err // moved or gone: the conversion queued for its new place finds it
		}
		did, err := s.reencode(ctx, r, full, owner, seal)
		changed = changed || did
		return err
	})
	if errors.Is(err, storage.ErrNotFound) {
		err = nil
	}
	return changed, err
}

// relook records the sizes again after a conversion in a storage that has
// no key of its own: its listings never look for sealed files (MaySeal),
// so one made before the files were opened took their sealed sizes.
func (s *Service) relook(ctx context.Context, key string) error {
	if has, err := s.keyring.Has(ctx, key); err != nil || has {
		return err
	}
	_, err := s.Scan(ctx, key)
	return err
}

// reencodeAside converts a file's versions and cached previews as the file
// itself.
func (s *Service) reencodeAside(ctx context.Context, r *atrest.Backend, fileID int64, owner string, seal bool) (changed bool, err error) {
	vids, err := store.New(s.pool).VersionIDsOf(ctx, fileID)
	if err != nil {
		return false, err
	}
	paths := make([]string, 0, len(vids))
	for _, v := range vids {
		paths = append(paths, versionPath(fileID, v))
	}
	list, err := r.Base().List(ctx, "previews/"+strconv.FormatInt(fileID, 10))
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return false, err
	}
	for _, p := range list {
		if !p.IsDir {
			paths = append(paths, p.Path)
		}
	}
	for _, p := range paths {
		did, err := s.reencode(ctx, r, p, owner, seal)
		// One whose key is gone stays as it is: nobody can open it.
		if err != nil && !errors.Is(err, storage.ErrNotFound) && !errors.Is(err, atrest.ErrNoKey) {
			return changed, err
		}
		changed = changed || did
	}
	return changed, nil
}

// reencode rewrites one stored file sealed (under owner's current key) or
// opened, unless it already is; its time is kept, so sync clients see no
// change. It says whether it rewrote it.
func (s *Service) reencode(ctx context.Context, r *atrest.Backend, full, owner string, seal bool) (bool, error) {
	id, sealed, err := r.SealedBy(ctx, full)
	if err != nil {
		return false, err
	}
	if seal && sealed {
		cur, _, err := s.keyring.Current(ctx, owner)
		if err != nil {
			return false, err
		}
		if cur == id {
			return false, nil
		}
	}
	if !seal && !sealed {
		return false, nil
	}
	raw, err := r.Base().Stat(ctx, full)
	if err != nil {
		return false, err
	}
	info, err := r.Stat(ctx, full)
	if err != nil {
		return false, err
	}
	in, err := r.Read(ctx, full, 0, -1)
	if err != nil {
		return false, err
	}
	defer in.Close()
	if seal {
		_, err = r.WriteSealed(ctx, full, in, info.Size, owner)
	} else {
		_, err = r.Base().Write(ctx, full, in, info.Size)
	}
	if err != nil {
		return false, err
	}
	if !raw.ModTime.IsZero() {
		_ = r.SetModTime(ctx, full, raw.ModTime)
	}
	return true, nil
}

// RotateKey gives an owner ("home:5", "tf:3") a new key and re-encrypts
// everything sealed with an older one: files, versions, previews and the
// trash. The old key stays (retired), so nothing becomes unreadable even
// if a file is missed.
func (s *Service) RotateKey(ctx context.Context, owner string) error {
	r := s.rest()
	if r == nil {
		return errors.New("files: the primary store is not wrapped for encryption")
	}
	if err := s.keyring.Rotate(ctx, owner); err != nil {
		return err
	}
	if err := s.Convert(ctx, ConvertJob{Key: owner, Path: ""}); err != nil {
		return err
	}
	items, err := store.New(s.pool).TrashOfOwner(ctx, owner)
	if err != nil {
		return err
	}
	for _, it := range items {
		if err := s.rotateTree(ctx, r, trashPath(it.ID), owner); err != nil && !errors.Is(err, storage.ErrNotFound) {
			return err
		}
	}
	return nil
}

// rotateTree re-seals, under owner's current key, every sealed file in a
// stored tree (a trashed folder); plain files stay plain.
func (s *Service) rotateTree(ctx context.Context, r *atrest.Backend, full, owner string) error {
	info, err := r.Base().Stat(ctx, full)
	if err != nil {
		return err
	}
	if !info.IsDir {
		if _, sealed, err := r.SealedBy(ctx, full); err != nil || !sealed {
			return err
		}
		_, err := s.reencode(ctx, r, full, owner, true)
		return err
	}
	list, err := r.Base().List(ctx, full)
	if err != nil {
		return err
	}
	for _, c := range list {
		if err := s.rotateTree(ctx, r, c.Path, owner); err != nil {
			return err
		}
	}
	return nil
}

// ------------------------------------------------------ end-to-end data --

// E2EEFolder is an end-to-end folder's metadata as its members fetch it.
type E2EEFolder struct {
	// Root is the folder in the asker's tree; ID its server id (what the
	// metadata names).
	Root     string `json:"root"`
	ID       int64  `json:"id"`
	Counter  int64  `json:"counter"`
	Envelope []byte `json:"envelope"`
	// SignerPublic is the public keys the envelope was signed with, as they
	// were then: the signer may have new ones since, or no account. Absent
	// where it was not kept (migration 00315).
	SignerPublic []byte `json:"signerPublic,omitempty"`
	// Write: the asker may change it.
	Write bool `json:"write"`
	// Links are the folder's end-to-end public links, as a member's
	// device needs them to seal a link's manifest again after a change
	// (internal/elinks; docs/encryption.md, "Keep").
	Links []E2EELinkKeep `json:"links" nullable:"false"`
}

// E2EELinkKeep is one end-to-end link of a folder as its members see it:
// which item, made under which generation, and its keep (the link's
// secrets sealed under that generation's folder key).
type E2EELinkKeep struct {
	ID    int64  `json:"id"`
	Token string `json:"token"`
	Entry int64  `json:"entry"`
	// Name is the item's name on the server (32 hex digits; the folder's
	// own name for a link of the whole folder).
	Name string `json:"name"`
	Gen  int64  `json:"gen"`
	Dir  bool   `json:"dir"`
	Keep []byte `json:"keep"`
}

// e2eeAt finds the end-to-end folder at or above p.
func (s *Service) e2eeAt(ctx context.Context, u User, p string) (loc, *marker, error) {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return loc{}, nil, err
	}
	if !l.m.perm.Has(PermRead) {
		return loc{}, nil, ErrForbidden
	}
	ms, err := markersOf(ctx, store.New(s.pool), l.m.key)
	if err != nil {
		return loc{}, nil, err
	}
	m := nearest(ms, l.inner, CryptE2EE, false)
	if m == nil || !storage.Within(m.path, l.m.root) {
		// Not end to end, or its top is not visible to the asker (a
		// share of something inside): the metadata is not theirs.
		return loc{}, nil, ErrNotFound
	}
	return l, m, nil
}

// E2EEMetadata gives the metadata of the end-to-end folder at or above p.
func (s *Service) E2EEMetadata(ctx context.Context, u User, p string) (E2EEFolder, error) {
	l, m, err := s.e2eeAt(ctx, u, p)
	if err != nil {
		return E2EEFolder{}, err
	}
	row, err := store.New(s.pool).CryptMetadataWithLinks(ctx, m.entryID)
	if err != nil {
		if db.NotFound(err) {
			// Marked at birth, its first metadata not yet sent.
			return E2EEFolder{}, ErrCryptUnset
		}
		return E2EEFolder{}, err
	}
	out := E2EEFolder{Root: userPathOf(l.m, m.path), ID: m.entryID, Counter: row.Counter, Envelope: row.Envelope, SignerPublic: row.SignerPublic,
		Write: l.m.perm.Has(PermUpdate), Links: []E2EELinkKeep{}}
	if err := json.Unmarshal(row.Links, &out.Links); err != nil {
		return E2EEFolder{}, err
	}
	return out, nil
}

// PutE2EEMetadata stores a new metadata envelope: the counter must be the
// next one, and the envelope signed by one of the people the folder is
// shared with (or its owner) whose keys the server holds. Members decide
// what they trust on their own devices; this check only keeps garbage
// and stale writes out.
func (s *Service) PutE2EEMetadata(ctx context.Context, u User, p string, counter int64, envelope []byte) (E2EEFolder, error) {
	l, m, err := s.e2eeAt(ctx, u, p)
	if err != nil {
		return E2EEFolder{}, err
	}
	if !l.m.perm.Has(PermUpdate) {
		return E2EEFolder{}, ErrForbidden
	}
	q := store.New(s.pool)
	id, err := q.CryptIdentity(ctx, u.ID)
	if db.NotFound(err) {
		return E2EEFolder{}, ErrCryptNoKeys
	}
	if err != nil {
		return E2EEFolder{}, err
	}
	if !e2ee.CheckEnvelope(envelope, m.entryID, counter, [][]byte{id.PublicBundle}) {
		return E2EEFolder{}, ErrCryptMetadata
	}
	uid := u.ID
	// The counter grows: the folder's "crypt" changes for sync clients,
	// numbered with it (feed.go).
	err = s.feedTx(ctx, func(q *store.Queries, t *numbers) error {
		// Locked in a statement of its own: the next one then sees a link
		// that was being made (elinks.Create) and ends it too.
		if _, err := q.LockCryptMetadata(ctx, m.entryID); db.NotFound(err) {
			return ErrCryptCounter
		} else if err != nil {
			return err
		}
		// A new generation ends the links of older ones in this statement.
		n, err := q.UpdateCryptMetadata(ctx, store.UpdateCryptMetadataParams{Folder: m.entryID, Counter: counter, Envelope: envelope, UpdatedBy: &uid,
			SignerPublic: id.PublicBundle, Gen: e2ee.EnvelopeGen(envelope)})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrCryptCounter
		}
		return t.entry(ctx, q, m.entryID)
	})
	if err != nil {
		return E2EEFolder{}, err
	}
	s.touchE2EE(ctx, u, l, m)
	return s.E2EEMetadata(ctx, u, p)
}

// touchE2EE tells the folder's viewers that it changed (names live in the
// metadata, so a rename changes no file).
func (s *Service) touchE2EE(ctx context.Context, u User, l loc, m *marker) {
	if err := s.retryDeadlock(ctx, "the folders above an encryption change", func() error { return s.read().propagate(ctx, l.m.key, m.path, 0) }); err != nil {
		s.log.WarnContext(ctx, "encryption: folder change not propagated", "err", err)
	}
	e, _ := s.entry(ctx, l.m.key, m.path)
	s.activity(ctx, u, l, "changed", e, map[string]any{"encrypted": true})
}

// ErrCryptShare: what end-to-end folders cannot be shared as.
var ErrCryptShare = fault.Conflict("crypt_share", "An end-to-end encrypted folder can be shared only as a whole, with people (each needs their own keys)")

// CheckShare refuses shares the end-to-end level cannot honour: links,
// groups, teams and other servers (no keys to wrap for them), and anything
// inside an end-to-end folder rather than the folder itself.
func (s *Service) CheckShare(ctx context.Context, u User, p string, withPerson bool) error {
	l, err := s.resolve(ctx, u, p)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(l.m.key, "home:") && !strings.HasPrefix(l.m.key, "tf:") {
		return nil
	}
	ms, err := markersOf(ctx, store.New(s.pool), l.m.key)
	if err != nil {
		return err
	}
	m := nearest(ms, l.inner, CryptE2EE, false)
	if m == nil {
		return nil
	}
	if m.path != l.inner || !withPerson {
		return ErrCryptShare
	}
	return nil
}
