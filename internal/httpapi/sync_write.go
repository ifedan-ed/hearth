package httpapi

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	"golang.org/x/text/unicode/norm"

	"hearth/internal/changes"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// The sync API's writes (docs/sync-api.md sections 8 and 9): thin
// handlers over internal/files, which makes every one of them atomic with
// its conditions (docs/sync-server.md).
//
// What this file keeps, and nothing else decides:
//
//   - No write without a condition: a request that carries none of the
//     conditions its operation requires is answered 428 before anything
//     is read (8.1).
//   - Entries are named by id only; names are one path element, checked
//     by the rules of section 13 and never repaired.
//   - A success answers the entry as the write's own transaction recorded
//     it (F8); a refusal that the present state decides (412, 409, 423)
//     carries that state (8.4), when the caller may see it.

// The refusals of this API that no other door has.
var (
	errSyncPrecondRequired = fault.New(428, "precondition_required", "This change needs a condition")
	errSyncLengthRequired  = fault.New(411, "length_required", "Send a Content-Length")
	errSyncBadRequest      = fault.New(400, "bad_request", "Not a valid request")
	errSyncInvalid         = fault.Invalid("invalid", "Not a valid value")
	errSyncTooLarge        = fault.New(413, "too_large", "Too large for one request: use an upload session")
	errSyncNameRefused     = fault.Invalid("name_refused", "Not a valid name")
)

// syncEtag reads a quoted strong validator (1.7): `"5d0a1c3e"`. Empty
// when the header is absent. Weak validators, lists and `*` are refused:
// a client that does not know the version must not write over it.
func syncEtag(h string) (string, error) {
	if h == "" {
		return "", nil
	}
	if len(h) < 3 || h[0] != '"' || h[len(h)-1] != '"' || strings.ContainsAny(h[1:len(h)-1], `", `) {
		return "", errSyncBadRequest
	}
	return h[1 : len(h)-1], nil
}

// syncHash reads `sha256:` and 64 lower-case hexadecimal digits (1.5);
// nil when s is empty. Anything else is 422.
func syncHash(s string) ([]byte, error) {
	if s == "" {
		return nil, nil
	}
	h, ok := strings.CutPrefix(s, "sha256:")
	if !ok || len(h) != 64 || strings.ToLower(h) != h {
		return nil, errSyncInvalid
	}
	sum, err := hex.DecodeString(h)
	if err != nil {
		return nil, errSyncInvalid
	}
	return sum, nil
}

// syncTime is a time of this API: microseconds since 1970 (1.6).
func syncTime(us int64) time.Time { return time.UnixMicro(us).UTC() }

// syncTimeEnd is the first microsecond of the year 10000: a time of this
// API is before it. A later one has no place in JSON's or HTTP's dates,
// and a file dated so made every listing of its folder fail, for
// everyone who shares it.
const syncTimeEnd = 253402300800000000

// syncTimeOK says whether us is a time this API takes: after 1970 and
// before the year 10000.
func syncTimeOK(us int64) bool { return us > 0 && us < syncTimeEnd }

// syncName checks one path element by the rules of section 13. The name
// is never repaired: one that is not NFC is refused, so a client that
// forgot to normalise finds out at once.
func syncName(name string) error {
	refuse := func(reason string) error {
		d := map[string]any{"reason": reason}
		if reason == "too_long" {
			d["limit"] = syncNameMax
		}
		return errSyncNameRefused.With(d)
	}
	switch {
	case !utf8.ValidString(name):
		return refuse("not_utf8")
	case name == "":
		return refuse("empty")
	case !norm.NFC.IsNormalString(name):
		return refuse("not_nfc")
	case name == "." || name == "..":
		return refuse("dot")
	case len(name) > syncNameMax:
		return refuse("too_long")
	case strings.ContainsAny(name, `/\`):
		return refuse("separator")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return refuse("control")
		}
	}
	if strings.TrimSpace(name) == "" {
		return refuse("blank")
	}
	switch strings.ToLower(name) {
	case ".htaccess", ".part":
		return refuse("reserved")
	}
	return nil
}

// syncID reads an entry id of this API; one this server never made is
// simply not found.
func syncID(s string) (int64, error) {
	n, ok := changes.ParseEntryID(s)
	if !ok {
		return 0, fault.NotFound
	}
	return n, nil
}

// syncRefusal gives a refusal of internal/files the shape this API fixes
// (8.4, section 14): the present entry where the present state decided,
// the lock where one stands in the way, "exists" for a create that found
// the name taken.
func (s *Server) syncRefusal(ctx context.Context, u files.User, err error) error {
	f, ok := fault.As(err)
	if !ok {
		return err
	}
	ref, has := files.RefusedOf(err)
	details, entryID := s.refusedEntry(ctx, u, ref)
	switch {
	case errors.Is(err, files.ErrPrecondition):
		if has && ref.Failed == files.FailedIfNoneMatch {
			return files.ErrExists.With(details)
		}
		if has {
			details["failed"] = ref.Failed
		}
		return files.ErrPrecondition.With(details)
	case errors.Is(err, files.ErrLocked):
		if entryID != "" {
			if lk, lerr := s.syncLockOf(ctx, u, entryID); lerr == nil && lk != nil {
				return files.ErrLocked.With(map[string]any{"lock": lk})
			}
		}
		return files.ErrLocked
	case errors.Is(err, files.ErrCryptE2EEName):
		return errSyncNameRefused.With(map[string]any{"reason": "e2ee_name"})
	case errors.Is(err, files.ErrInvalid):
		// internal/files refused a name this file's own check let pass.
		return errSyncNameRefused.With(map[string]any{"reason": "refused"})
	case has:
		return f.With(details)
	}
	return err
}

// refusedEntry is the details of a refusal that names an entry
// (files.Refused.Entry), in the one shape both this API and the web API
// give them (8.4): "entry", the entry as the feed shapes it, when u may
// read it; empty when it names none or u may not (as when someone writes
// into a folder of theirs that a mount of another person's sits in). id
// is that entry's id, "" when absent. A failure to shape it leaves it
// out: the refusal itself is what the caller must hear.
func (s *Server) refusedEntry(ctx context.Context, u files.User, ref files.Refused) (details map[string]any, id string) {
	details = map[string]any{}
	if ref.Entry != nil {
		if loc, ok, err := s.feed.Shape(ctx, u, *ref.Entry); err == nil && ok {
			details["entry"], id = loc.Entry, loc.Entry.ID
		}
	}
	return details, id
}

// webRefusal gives a refusal of internal/files that names an entry the
// sync API's details (refusedEntry) on a door of the web API, in place of
// files.Refused's own, which keep the entry out of JSON: a restore from
// the trash refused for a mount's name says which mount (docs/sync-api.md
// section 4). The condition that failed, when one did, stays as
// files.Refused gives it. Any other error passes unchanged.
func (s *Server) webRefusal(ctx context.Context, u files.User, err error) error {
	f, ok := fault.As(err)
	ref, has := files.RefusedOf(err)
	if !ok || !has {
		return err
	}
	details, _ := s.refusedEntry(ctx, u, ref)
	if ref.Failed != "" {
		details["failed"] = ref.Failed
	}
	return f.With(details)
}

// syncEntryAnswer is every write's success (section 9): the entry, and
// for a file the headers that repeat it for hosts that see only headers.
type syncEntryAnswer struct {
	Status int
	ETag   string `header:"ETag"`
	FileID string `header:"X-Hearth-File-Id"`
	Hash   string `header:"X-Hearth-Hash"`
	Seq    string `header:"X-Hearth-Seq"`
	Body   struct {
		Entry changes.Entry `json:"entry"`
	}
}

// syncAnswer shapes a recorded row for its writer.
func (s *Server) syncAnswer(ctx context.Context, u files.User, row store.FsEntry, status int) (*syncEntryAnswer, error) {
	loc, ok, err := s.feed.Shape(ctx, u, row)
	if err != nil {
		return nil, err
	}
	if !ok {
		// Written, and no longer visible to its writer (the share was
		// withdrawn in that instant): as for any lost answer, the client
		// asks again and is told what is there now.
		return nil, fault.NotFound
	}
	out := &syncEntryAnswer{Status: status}
	out.Body.Entry = loc.Entry
	if e := loc.Entry; e.Type == "file" {
		out.ETag, out.FileID, out.Seq = `"`+*e.ETag+`"`, e.ID, strconv.FormatInt(e.Seq, 10)
		if e.Hash != nil {
			out.Hash = *e.Hash
		}
	}
	return out, nil
}

// SyncBody is the body of a one-request upload with its headers (9.1,
// 9.2): read as a stream, never buffered. Exported because Huma reads the
// parameters of an embedded struct only when its type is exported: as
// syncBody every header here was silently empty.
type SyncBody struct {
	IfMatch     string `header:"If-Match" maxLength:"200"`
	IfNoneMatch string `header:"If-None-Match" maxLength:"200"`
	IfHash      string `header:"X-Hearth-If-Hash" maxLength:"100"`
	Hash        string `header:"X-Hearth-Hash" maxLength:"100" doc:"sha256:<hex> of the body"`
	MTime       string `header:"X-Hearth-MTime" maxLength:"20" doc:"Microseconds since 1970"`
	Exec        string `header:"X-Hearth-Exec" enum:"0,1,"`
	streamBody
}

// options turns the headers into a write's options. create says which
// conditions the operation requires.
func (b *SyncBody) options(create bool) (files.WriteOptions, error) {
	var o files.WriteOptions
	etag, err := syncEtag(b.IfMatch)
	if err != nil {
		return o, err
	}
	ifHash, err := syncHash(b.IfHash)
	if err != nil {
		return o, err
	}
	switch {
	case create && b.IfNoneMatch == "":
		return o, errSyncPrecondRequired
	case create && (b.IfNoneMatch != "*" || etag != "" || ifHash != nil):
		return o, errSyncBadRequest
	case !create && etag == "" && ifHash == nil:
		return o, errSyncPrecondRequired
	case !create && b.IfNoneMatch != "":
		return o, errSyncBadRequest
	}
	o.IfMatch, o.IfHash = etag, ifHash
	if create {
		o.IfNoneMatch = "*"
	}
	if b.size < 0 {
		return o, errSyncLengthRequired
	}
	if b.size > syncBodyMax {
		return o, errSyncTooLarge.With(map[string]int64{"limit": syncBodyMax})
	}
	if o.Hash, err = syncHash(b.Hash); err != nil || o.Hash == nil {
		return o, errSyncInvalid
	}
	us, err := strconv.ParseInt(b.MTime, 10, 64)
	if err != nil || !syncTimeOK(us) {
		return o, errSyncInvalid
	}
	o.MTime = syncTime(us)
	switch b.Exec {
	case "1", "0":
		x := b.Exec == "1"
		o.Exec = &x
	case "":
		if create {
			x := false
			o.Exec = &x
		}
	}
	return o, nil
}

type syncCreateInput struct {
	SyncEpoch
	Parent string `query:"parent" required:"true" maxLength:"64"`
	Name   string `query:"name" required:"true" maxLength:"1024"`
	SyncBody
}

type syncReplaceInput struct {
	SyncEpoch
	ID string `path:"id" maxLength:"64"`
	SyncBody
}

type syncPatchInput struct {
	SyncEpoch
	ID   string `path:"id" maxLength:"64"`
	Body struct {
		IfMatch string `json:"ifMatch,omitempty" maxLength:"64"`
		IfHash  string `json:"ifHash,omitempty" maxLength:"100"`
		MTime   *int64 `json:"mtime,omitempty" minimum:"1"`
		Exec    *bool  `json:"exec,omitempty"`
	}
}

type syncFolderInput struct {
	SyncEpoch
	Body struct {
		Parent string `json:"parent" maxLength:"64"`
		Name   string `json:"name" maxLength:"1024"`
	}
}

type syncMoveInput struct {
	SyncEpoch
	ID   string `path:"id" maxLength:"64"`
	Body struct {
		Parent  string `json:"parent" maxLength:"64"`
		Name    string `json:"name" maxLength:"1024"`
		IfMatch string `json:"ifMatch,omitempty" maxLength:"64"`
		IfHash  string `json:"ifHash,omitempty" maxLength:"100"`
		IfSeq   *int64 `json:"ifSeq,omitempty" minimum:"0"`
		Replace *struct {
			ID      string `json:"id" maxLength:"64"`
			IfMatch string `json:"ifMatch,omitempty" maxLength:"64"`
			IfHash  string `json:"ifHash,omitempty" maxLength:"100"`
		} `json:"replace,omitempty"`
	}
}

type syncCopyInput struct {
	SyncEpoch
	ID   string `path:"id" maxLength:"64"`
	Body struct {
		Parent string `json:"parent" maxLength:"64"`
		Name   string `json:"name" maxLength:"1024"`
		IfHash string `json:"ifHash" maxLength:"100"`
		MTime  *int64 `json:"mtime,omitempty" minimum:"1"`
		Exec   *bool  `json:"exec,omitempty"`
	}
}

type syncDeleteInput struct {
	SyncEpoch
	ID             string `path:"id" maxLength:"64"`
	IfMatch        string `header:"If-Match" maxLength:"200"`
	IfHash         string `header:"X-Hearth-If-Hash" maxLength:"100"`
	UnchangedSince string `header:"X-Hearth-If-Unchanged-Since" maxLength:"512"`
}

type syncGoneOutput struct {
	Body struct {
		Gone struct {
			ID     string `json:"id"`
			Seq    int64  `json:"seq"`
			Reason string `json:"reason" enum:"trashed,deleted"`
		} `json:"gone"`
	}
}

// fileCond reads the conditions a JSON body puts on a file (8.1).
func fileCond(ifMatch, ifHash string) (files.Cond, error) {
	sum, err := syncHash(ifHash)
	if err != nil {
		return files.Cond{}, err
	}
	return files.Cond{IfMatch: ifMatch, IfHash: sum}, nil
}

func (s *Server) registerSyncWrites(op func(id, method, path, summary string) huma.Operation) {
	register(s, op("create", http.MethodPut, "/files", "Create a file in one request"), Sync,
		func(ctx context.Context, in *syncCreateInput) (*syncEntryAnswer, error) {
			u := syncFiles(ctx)
			ctx, err := s.syncEpochs(ctx, in.Epoch)
			if err != nil {
				return nil, err
			}
			opt, err := in.options(true)
			if err != nil {
				return nil, err
			}
			parent, err := syncID(in.Parent)
			if err != nil {
				return nil, err
			}
			if err := syncName(in.Name); err != nil {
				return nil, err
			}
			d, err := s.files.WriteTo(ctx, u, files.Target{Parent: parent, Name: in.Name}, in.body, in.size, opt)
			if err != nil {
				return nil, s.syncRefusal(ctx, u, err)
			}
			return s.syncAnswer(ctx, u, d.Row, http.StatusCreated)
		})

	register(s, op("replace", http.MethodPut, "/files/{id}/content", "Replace a file's content in one request"), Sync,
		func(ctx context.Context, in *syncReplaceInput) (*syncEntryAnswer, error) {
			u := syncFiles(ctx)
			ctx, err := s.syncEpochs(ctx, in.Epoch)
			if err != nil {
				return nil, err
			}
			opt, err := in.options(false)
			if err != nil {
				return nil, err
			}
			id, err := syncID(in.ID)
			if err != nil {
				return nil, err
			}
			d, err := s.files.WriteTo(ctx, u, files.Target{File: id}, in.body, in.size, opt)
			if err != nil {
				return nil, s.syncRefusal(ctx, u, err)
			}
			return s.syncAnswer(ctx, u, d.Row, http.StatusOK)
		})

	register(s, op("patch", http.MethodPatch, "/files/{id}", "Change a file's time or execute bit"), Sync,
		func(ctx context.Context, in *syncPatchInput) (*syncEntryAnswer, error) {
			u := syncFiles(ctx)
			ctx, err := s.syncEpochs(ctx, in.Epoch)
			if err != nil {
				return nil, err
			}
			id, err := syncID(in.ID)
			if err != nil {
				return nil, err
			}
			cond, err := fileCond(in.Body.IfMatch, in.Body.IfHash)
			if err != nil {
				return nil, err
			}
			if cond.IfMatch == "" && cond.IfHash == nil {
				return nil, errSyncPrecondRequired
			}
			if in.Body.MTime == nil && in.Body.Exec == nil {
				return nil, errSyncInvalid
			}
			opt := files.MetaOptions{Cond: cond, Exec: in.Body.Exec}
			if in.Body.MTime != nil {
				if !syncTimeOK(*in.Body.MTime) {
					return nil, errSyncInvalid
				}
				t := syncTime(*in.Body.MTime)
				opt.MTime = &t
			}
			d, err := s.files.SetMetaOf(ctx, u, id, opt)
			if err != nil {
				return nil, s.syncRefusal(ctx, u, err)
			}
			return s.syncAnswer(ctx, u, d.Row, http.StatusOK)
		})

	register(s, op("folder", http.MethodPost, "/folders", "Make a folder"), Sync,
		func(ctx context.Context, in *syncFolderInput) (*syncEntryAnswer, error) {
			u := syncFiles(ctx)
			ctx, err := s.syncEpochs(ctx, in.Epoch)
			if err != nil {
				return nil, err
			}
			parent, err := syncID(in.Body.Parent)
			if err != nil {
				return nil, err
			}
			if err := syncName(in.Body.Name); err != nil {
				return nil, err
			}
			// The organisation's encryption policy holds (a plain folder at
			// the top may be refused: e2ee_required).
			d, err := s.files.MkdirInPerson(ctx, u, parent, in.Body.Name)
			if err != nil {
				return nil, s.syncRefusal(ctx, u, err)
			}
			return s.syncAnswer(ctx, u, d.Row, http.StatusCreated)
		})

	register(s, op("move", http.MethodPost, "/files/{id}/move", "Move or rename, optionally taking a file's place"), Sync,
		func(ctx context.Context, in *syncMoveInput) (*syncEntryAnswer, error) {
			u := syncFiles(ctx)
			ctx, err := s.syncEpochs(ctx, in.Epoch)
			if err != nil {
				return nil, err
			}
			id, err := syncID(in.ID)
			if err != nil {
				return nil, err
			}
			parent, err := syncID(in.Body.Parent)
			if err != nil {
				return nil, err
			}
			if err := syncName(in.Body.Name); err != nil {
				return nil, err
			}
			_, row, err := s.files.PathOfID(ctx, u, id)
			if err != nil {
				return nil, err
			}
			cond, err := fileCond(in.Body.IfMatch, in.Body.IfHash)
			if err != nil {
				return nil, err
			}
			// A file moves on its etag or hash, a folder on its own number
			// (5.1: a folder has no etag here).
			if row.IsDir {
				if in.Body.IfSeq == nil {
					return nil, errSyncPrecondRequired
				}
				cond = files.Cond{IfSeq: in.Body.IfSeq}
			} else if cond.IfMatch == "" && cond.IfHash == nil {
				return nil, errSyncPrecondRequired
			}
			opt := files.MoveOptions{Cond: cond}
			if r := in.Body.Replace; r != nil {
				rid, err := syncID(r.ID)
				if err != nil {
					return nil, err
				}
				rc, err := fileCond(r.IfMatch, r.IfHash)
				if err != nil {
					return nil, err
				}
				if rc.IfMatch == "" && rc.IfHash == nil {
					return nil, errSyncPrecondRequired
				}
				if _, _, err := s.files.PathOfID(ctx, u, rid); errors.Is(err, files.ErrNotFound) {
					// The file to replace is gone: the caller plans again
					// (9.5), which is a 412 without an entry.
					return nil, files.ErrPrecondition.With(map[string]any{"failed": files.FailedReplaceID})
				}
				opt.Replace = &files.Replace{ID: rid, Cond: rc}
			}
			d, err := s.files.MoveTo(ctx, u, id, parent, in.Body.Name, opt)
			if err != nil {
				return nil, s.syncRefusal(ctx, u, err)
			}
			return s.syncAnswer(ctx, u, d.Row, http.StatusOK)
		})

	register(s, op("copy", http.MethodPost, "/files/{id}/copy", "Copy a file on the server, if it still has these bytes"), Sync,
		func(ctx context.Context, in *syncCopyInput) (*syncEntryAnswer, error) {
			u := syncFiles(ctx)
			ctx, err := s.syncEpochs(ctx, in.Epoch)
			if err != nil {
				return nil, err
			}
			id, err := syncID(in.ID)
			if err != nil {
				return nil, err
			}
			parent, err := syncID(in.Body.Parent)
			if err != nil {
				return nil, err
			}
			if err := syncName(in.Body.Name); err != nil {
				return nil, err
			}
			sum, err := syncHash(in.Body.IfHash)
			if err != nil {
				return nil, err
			}
			if sum == nil {
				return nil, errSyncPrecondRequired
			}
			opt := files.CopyOptions{IfHash: sum, Exec: in.Body.Exec}
			if in.Body.MTime != nil {
				if !syncTimeOK(*in.Body.MTime) {
					return nil, errSyncInvalid
				}
				t := syncTime(*in.Body.MTime)
				opt.MTime = &t
			}
			d, err := s.files.CopyTo(ctx, u, id, parent, in.Body.Name, opt)
			if err != nil {
				return nil, s.syncRefusal(ctx, u, err)
			}
			return s.syncAnswer(ctx, u, d.Row, http.StatusCreated)
		})

	register(s, op("delete", http.MethodDelete, "/files/{id}", "Delete a file, or a folder nothing changed in"), Sync,
		func(ctx context.Context, in *syncDeleteInput) (*syncGoneOutput, error) {
			u := syncFiles(ctx)
			ctx, err := s.syncEpochs(ctx, in.Epoch)
			if err != nil {
				return nil, err
			}
			id, err := syncID(in.ID)
			if err != nil {
				return nil, err
			}
			_, row, err := s.files.PathOfID(ctx, u, id)
			if err != nil {
				return nil, err
			}
			opt := files.DeleteOptions{KeepUnlisted: true}
			if row.IsDir {
				// A folder goes only if nothing at or below it changed
				// since the client's cursor (9.7). A cursor that is not a
				// good one of this folder's mount is no proof of that.
				if in.UnchangedSince == "" {
					return nil, errSyncPrecondRequired
				}
				seq, ok, err := s.feed.CursorSeq(ctx, u, row, in.UnchangedSince)
				if err != nil {
					return nil, err
				}
				if !ok {
					return nil, s.syncRefusal(ctx, u, files.ErrPrecondition.With(files.Refused{Failed: files.FailedUnchangedSince, Entry: &row}))
				}
				opt.Cond.UnchangedSince, opt.Cond.UnchangedIn = &seq, row.StorageKey
			} else {
				etag, err := syncEtag(in.IfMatch)
				if err != nil {
					return nil, err
				}
				sum, err := syncHash(in.IfHash)
				if err != nil {
					return nil, err
				}
				if etag == "" && sum == nil {
					return nil, errSyncPrecondRequired
				}
				opt.Cond.IfMatch, opt.Cond.IfHash = etag, sum
			}
			g, err := s.files.DeleteOf(ctx, u, id, opt)
			if err != nil {
				return nil, s.syncRefusal(ctx, u, err)
			}
			out := &syncGoneOutput{}
			out.Body.Gone.ID, out.Body.Gone.Seq, out.Body.Gone.Reason = changes.EntryID(g.ID), g.Seq, "deleted"
			if g.Trashed {
				out.Body.Gone.Reason = "trashed"
			}
			return out, nil
		})
}
