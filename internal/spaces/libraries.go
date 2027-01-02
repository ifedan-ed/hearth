package spaces

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/acl"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/shares"
	"hearth/internal/tables"
	"hearth/internal/tables/cols"
)

// Document libraries: storages of the files system (key "lib:<id>", or
// "tf:<id>" for a library that was a team folder before sharing step S5;
// space_libraries.storage_key says which), so
// uploads, versions, trash, previews, the virus scan, WebDAV and sharing
// are the files code itself. Spaces adds the SharePoint parts on top:
// columns kept per file id, views, check-out and check-in, content
// approval, retention and holds. Check-out, retention and holds are
// enforced by a guard inside internal/files, so the sync apps and
// WebDAV meet the same rules as the web app.

// Library is a library as its space shows it.
type Library struct {
	ID              int64     `json:"id"`
	SpaceID         int64     `json:"spaceId"`
	Title           string    `json:"title"`
	Description     string    `json:"description"`
	RequireCheckout bool      `json:"requireCheckout"`
	ContentApproval bool      `json:"contentApproval"`
	ShowInFiles     bool      `json:"showInFiles"`
	RetentionDays   int       `json:"retentionDays"`
	Hold            bool      `json:"hold"`
	Unique          bool      `json:"unique"`
	Level           string    `json:"level" enum:"none,read,edit,full"`
	CreatedAt       time.Time `json:"createdAt"`
}

func libraryOut(l store.SpaceLibrary, lv acl.Level) Library {
	out := Library{ID: l.ID, SpaceID: l.SpaceID, Title: l.Title, Description: l.Description, RequireCheckout: l.RequireCheckout,
		ContentApproval: l.ContentApproval, ShowInFiles: l.ShowInFiles, Hold: l.Hold, Unique: l.ScopeID != nil, Level: lv.String(),
		CreatedAt: l.CreatedAt}
	if l.RetentionDays != nil {
		out.RetentionDays = int(*l.RetentionDays)
	}
	return out
}

// LibraryEdit makes or changes a library.
type LibraryEdit struct {
	Title           string `json:"title" maxLength:"100"`
	Description     string `json:"description,omitempty" maxLength:"1000"`
	RequireCheckout bool   `json:"requireCheckout,omitempty"`
	ContentApproval bool   `json:"contentApproval,omitempty"`
	ShowInFiles     bool   `json:"showInFiles,omitempty"`
	// RetentionDays: files are kept at least this many days after they
	// were added (0: no retention).
	RetentionDays int `json:"retentionDays,omitempty" minimum:"0" maximum:"36500"`
	// Hold: nothing in the library may be deleted.
	Hold bool `json:"hold,omitempty"`
}

func (e *LibraryEdit) clean() (*int32, error) {
	e.Title, e.Description = strings.TrimSpace(e.Title), strings.TrimSpace(e.Description)
	if e.Title == "" || len([]rune(e.Title)) > 100 || strings.ContainsAny(e.Title, "/\\") {
		return nil, fault.Invalid("library_title", "Use 1 to 100 characters, no slashes")
	}
	if e.RetentionDays <= 0 {
		return nil, nil
	}
	d := int32(e.RetentionDays)
	return &d, nil
}

// CreateLibrary makes a library with an "All documents" view (full
// control).
func (s *Service) CreateLibrary(ctx context.Context, actor Actor, spaceID int64, e LibraryEdit) (Library, error) {
	days, err := e.clean()
	if err != nil {
		return Library{}, err
	}
	var out Library
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, err := s.open(ctx, q, actor, spaceID)
		if err != nil {
			return err
		}
		if err := acl.Need(a.at(), acl.Full); err != nil {
			return err
		}
		l, err := q.CreateLibrary(ctx, store.CreateLibraryParams{SpaceID: spaceID, Title: e.Title, Description: e.Description,
			RequireCheckout: e.RequireCheckout, ContentApproval: e.ContentApproval, ShowInFiles: e.ShowInFiles, RetentionDays: days})
		if db.IsUniqueViolation(err) {
			return fault.Conflict("library_taken", "A library with this name exists")
		}
		if err != nil {
			return err
		}
		if _, err := q.CreateView(ctx, store.CreateViewParams{LibraryID: l.ID, Title: "All documents", Columns: []string{"name", "modified", "size"},
			Filters: []byte("[]"), Sort: []byte("[]"), IsDefault: true}); err != nil {
			return err
		}
		out = libraryOut(l, a.at())
		return nil
	})
	if err == nil {
		s.files.Invalidate()
	}
	return out, err
}

// UpdateLibrary changes a library's settings (full control).
func (s *Service) UpdateLibrary(ctx context.Context, actor Actor, spaceID, id int64, e LibraryEdit) (Library, error) {
	days, err := e.clean()
	if err != nil {
		return Library{}, err
	}
	var out Library
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, l, err := s.library(ctx, q, actor, spaceID, id)
		if err != nil {
			return err
		}
		if err := acl.Need(a.at(l.ScopeID), acl.Full); err != nil {
			return err
		}
		was, err := q.LockLibraryApproval(ctx, store.LockLibraryApprovalParams{ID: id, SpaceID: spaceID})
		if err != nil {
			return err
		}
		err = q.UpdateLibrary(ctx, store.UpdateLibraryParams{ID: id, SpaceID: spaceID, Title: e.Title, Description: e.Description,
			RequireCheckout: e.RequireCheckout, ContentApproval: e.ContentApproval, ShowInFiles: e.ShowInFiles, RetentionDays: days, Hold: e.Hold})
		if db.IsUniqueViolation(err) {
			return fault.Conflict("library_taken", "A library with this name exists")
		}
		if err != nil {
			return err
		}
		if e.ContentApproval != was {
			if err := q.CancelLibraryContentApprovals(ctx, id); err != nil {
				return err
			}
		}
		if e.ContentApproval && !was {
			if err := q.PinLibraryFiles(ctx, store.PinLibraryFilesParams{LibraryID: id, StorageKey: l.StorageKey}); err != nil {
				return err
			}
		}
		l, err = q.GetLibrary(ctx, store.GetLibraryParams{ID: id, SpaceID: spaceID})
		out = libraryOut(l, a.at(l.ScopeID))
		return err
	})
	if err == nil {
		s.files.Invalidate()
	}
	return out, err
}

// DeleteLibrary removes a library (full control); its files go with it
// (the sweep removes them from storage), unless it or a file in it is held.
func (s *Service) DeleteLibrary(ctx context.Context, actor Actor, spaceID, id int64) error {
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		a, l, err := s.library(ctx, q, actor, spaceID, id)
		if err != nil {
			return err
		}
		if err := acl.Need(a.at(l.ScopeID), acl.Full); err != nil {
			return err
		}
		if err := s.deletable(ctx, q, l, l.StorageKey, "", a.actor.ID); err != nil {
			return err
		}
		// An admin's legal hold on the space (O7) keeps its libraries;
		// files in them still go to the trash, which it keeps.
		if held, err := q.SpaceHeld(ctx, spaceID); err != nil || held {
			if err != nil {
				return err
			}
			return ErrSpaceHeld
		}
		return q.DeleteLibrary(ctx, store.DeleteLibraryParams{ID: id, SpaceID: spaceID})
	})
	if err == nil {
		s.files.Invalidate()
		s.sweepSoon(ctx)
	}
	return err
}

func (s *Service) library(ctx context.Context, q *store.Queries, actor Actor, spaceID, id int64) (access, store.SpaceLibrary, error) {
	a, err := s.open(ctx, q, actor, spaceID)
	if err != nil {
		return access{}, store.SpaceLibrary{}, err
	}
	l, err := q.GetLibrary(ctx, store.GetLibraryParams{ID: id, SpaceID: spaceID})
	if db.NotFound(err) {
		return access{}, l, fault.NotFound
	}
	return a, l, err
}

// permOf is what a level lets one do with files: read; edit adds
// changing, adding and deleting, and sharing where the space lets its
// members share (members_share); full control adds sharing always.
func permOf(lv acl.Level, membersShare bool) files.Perm {
	switch lv {
	case acl.Read:
		return files.PermRead
	case acl.Edit:
		if membersShare {
			return files.PermAll
		}
		return files.PermAll &^ files.PermShare
	case acl.Full:
		return files.PermAll
	}
	return 0
}

// opened is a library opened for one request: the space, the library, one's
// level and the files user that sees the library at "/".
type opened struct {
	a   access
	lib store.SpaceLibrary
	lv  acl.Level
	fu  files.User
}

func (s *Service) openLibrary(ctx context.Context, q *store.Queries, actor Actor, spaceID, id int64, want acl.Level) (opened, error) {
	a, l, err := s.library(ctx, q, actor, spaceID, id)
	if err != nil {
		return opened{}, err
	}
	lv := a.at(l.ScopeID)
	if err := acl.Need(lv, want); err != nil {
		return opened{}, err
	}
	fu, err := s.files.StorageUser(ctx, actor.files(), l.StorageKey, permOf(lv, a.space.MembersShare))
	return opened{a: a, lib: l, lv: lv, fu: fu}, err
}

// Doc is a file or folder of a library with its columns and state.
type Doc struct {
	// ReviewETag binds an editor's actions to the selected revision.
	ReviewETag string `json:"reviewEtag,omitempty"`
	// ETag names the content one is shown: for a reader under content
	// approval, the approved version's.
	ETag  string    `json:"etag,omitempty"`
	ID    int64     `json:"id"`
	Name  string    `json:"name"`
	Path  string    `json:"path"`
	IsDir bool      `json:"isDir"`
	Size  int64     `json:"size"`
	MTime time.Time `json:"mtime"`
	Mime  string    `json:"mime"`
	// Data: the library's column values.
	Data           map[string]any `json:"data"`
	CheckedOutBy   int64          `json:"checkedOutBy,omitempty"`
	CheckedOutName string         `json:"checkedOutName,omitempty"`
	CheckedOutAt   *time.Time     `json:"checkedOutAt,omitempty"`
	CheckinComment string         `json:"checkinComment,omitempty"`
	// Approval: pending, approved or rejected where the library asks for
	// content approval.
	Approval        string    `json:"approval,omitempty" enum:"pending,approved,rejected,"`
	ApprovalComment string    `json:"approvalComment,omitempty"`
	Hold            bool      `json:"hold"`
	AddedAt         time.Time `json:"addedAt"`
}

// Folder is one folder of a library as a view shows it.
type Folder struct {
	Library Library       `json:"library"`
	Path    string        `json:"path"`
	Columns []cols.Column `json:"columns"`
	Views   []SpaceView   `json:"views"`
	ViewID  int64         `json:"viewId,omitempty"`
	Items   []Doc         `json:"items"`
	// People names those the values mention; Lookups the looked-up items.
	People  map[string]string            `json:"people"`
	Lookups map[string]map[string]string `json:"lookups"`
}

// Folder lists a folder of a library through a view: its filters, sort
// and grouping apply to the folder's items (folders first).
func (s *Service) Folder(ctx context.Context, actor Actor, spaceID, id int64, path string, viewID int64, limit int) (Folder, error) {
	q := store.New(s.pool)
	o, err := s.openLibrary(ctx, q, actor, spaceID, id, acl.Read)
	if err != nil {
		return Folder{}, err
	}
	return s.folder(ctx, q, o, path, viewID, limit, actor.ID)
}

// folder is Folder for a library already opened (o): a member's, or a
// public link's with a reader's rights (publichome.go); me is whom a
// view's "me" means (0: nobody).
func (s *Service) folder(ctx context.Context, q *store.Queries, o opened, path string, viewID int64, limit int, me int64) (Folder, error) {
	have, err := libColumns(ctx, q, o.lib.ID)
	if err != nil {
		return Folder{}, err
	}
	views, err := libViews(ctx, q, o.lib.ID)
	if err != nil {
		return Folder{}, err
	}
	dir, nodes, err := s.files.List(ctx, o.fu, path)
	if err != nil {
		return Folder{}, err
	}
	if !dir.IsDir {
		return Folder{}, files.ErrNotDir
	}
	out := Folder{Library: libraryOut(o.lib, o.lv), Path: dir.Path, Columns: have, Views: views, People: map[string]string{},
		Lookups: map[string]map[string]string{}}
	docs, err := s.docs(ctx, q, o, nodes)
	if err != nil {
		return Folder{}, err
	}
	var filters []cols.Filter
	var sorts []cols.Sort
	if v := pickView(views, viewID); v != nil {
		out.ViewID, filters, sorts = v.ID, v.Filters, v.Sort
		if v.GroupBy != "" {
			sorts = append([]cols.Sort{{Column: v.GroupBy}}, sorts...)
		}
	}
	docs = applyView(docs, have, filters, sorts, me)
	if limit > 0 && viewID == 0 {
		// A few of a folder, with no order chosen (a page's Latest files):
		// the files changed last, then its folders.
		sort.SliceStable(docs, func(i, j int) bool {
			if docs[i].IsDir != docs[j].IsDir {
				return docs[j].IsDir
			}
			return !docs[i].IsDir && docs[i].MTime.After(docs[j].MTime)
		})
	}
	if limit > 0 && len(docs) > limit {
		docs = docs[:limit]
	}
	out.Items = docs
	rows := make([]tables.Row, len(docs))
	for i, d := range docs {
		rows[i] = tables.Row{Data: d.Data}
	}
	if err := tables.Names(ctx, q, have, rows, out.People, out.Lookups); err != nil {
		return Folder{}, err
	}
	return out, nil
}

// docs joins files to their library state, leaving out what readers may
// not see yet (never approved files under content approval).
func (s *Service) docs(ctx context.Context, q *store.Queries, o opened, nodes []files.Node) ([]Doc, error) {
	ids := make([]int64, len(nodes))
	for i, n := range nodes {
		ids[i] = n.ID
	}
	meta, err := q.DocMeta(ctx, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]store.DocMetaRow, len(meta))
	var controlled []int64
	for _, m := range meta {
		byID[m.FileID] = m
		if o.lv < acl.Edit && o.lib.ContentApproval && m.LibraryID == o.lib.ID {
			controlled = append(controlled, m.FileID)
		}
	}
	selected, err := approvedFiles(ctx, q, controlled)
	if err != nil {
		return nil, err
	}
	out := make([]Doc, 0, len(nodes))
	for _, n := range nodes {
		d := Doc{ID: n.ID, Name: n.Name, Path: n.Path, IsDir: n.IsDir, Size: n.Size, MTime: n.MTime, Mime: n.Mime, ETag: n.ETag, Data: map[string]any{}}
		if o.lv >= acl.Edit && !n.IsDir {
			d.ReviewETag = n.ETag
		}
		if o.lv < acl.Edit && o.lib.ContentApproval && !n.IsDir {
			m, ok := byID[n.ID]
			if !ok || m.LibraryID != o.lib.ID {
				continue
			}
			v, found := selected[n.ID]
			if !found || v.LibraryID != o.lib.ID || v.Etag != n.ETag {
				continue
			}
			d.Size, d.MTime = v.Size, v.Mtime
			if v.VersionID != 0 {
				d.ETag = versionTag(v.VersionID)
			}
		}
		if m, ok := byID[n.ID]; ok {
			if hiddenFrom(o, m.Approval, m.ApprovedAt, m.CheckedOutBy) {
				continue
			}
			_ = json.Unmarshal(m.Data, &d.Data)
			d.CheckedOutName, d.CheckedOutAt, d.CheckinComment, d.ApprovalComment, d.Hold, d.AddedAt =
				m.CheckedOutName, m.CheckedOutAt, m.CheckinComment, m.ApprovalComment, m.Hold, m.AddedAt
			if m.CheckedOutBy != nil {
				d.CheckedOutBy = *m.CheckedOutBy
			}
			if m.Approval != nil {
				d.Approval = *m.Approval
				// The newer version's, which a reader does not see.
				if o.lv < acl.Edit && o.lib.ContentApproval && d.Approval != "approved" {
					d.Approval, d.ApprovalComment, d.CheckinComment = "", "", ""
				}
			}
		}
		out = append(out, d)
	}
	return out, nil
}

// hiddenFrom: a reader (below edit) does not see a file under content
// approval that was never approved.
func hiddenFrom(o opened, approval *string, approvedAt *time.Time, _ *int64) bool {
	return o.lv < acl.Edit && o.lib.ContentApproval && approval != nil && *approval != "approved" && approvedAt == nil
}

// applyView filters and sorts a folder's documents as a view says,
// folders first.
func applyView(docs []Doc, have []cols.Column, filters []cols.Filter, sorts []cols.Sort, me int64) []Doc {
	kinds := cols.KindsOf(cols.LibraryBuiltIns, have)
	get := func(d Doc, key string) any {
		switch key {
		case "name":
			return d.Name
		case "size":
			return float64(d.Size)
		case "modified":
			return d.MTime.UTC().Format(time.RFC3339)
		}
		return d.Data[key]
	}
	out := docs[:0]
	for _, d := range docs {
		ok := true
		for _, f := range filters {
			if !d.IsDir && !matches(get(d, f.Column), kinds[f.Column], f, me) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, d)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		for _, so := range sorts {
			c := compareAny(get(out[i], so.Column), get(out[j], so.Column))
			if c != 0 {
				return (c < 0) != so.Desc
			}
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// matches is one view filter applied in Go (libraries; lists filter in
// SQL).
func matches(v any, kind string, f cols.Filter, me int64) bool {
	val := f.Value
	switch strings.ToLower(val) {
	case "[me]":
		val = strconv.FormatInt(me, 10)
	case "[today]":
		val = time.Now().Format("2006-01-02")
	}
	empty := v == nil || v == "" || (func() bool { a, ok := v.([]any); return ok && len(a) == 0 })()
	switch f.Op {
	case "empty":
		return empty
	case "notempty":
		return !empty
	case "contains":
		return strings.Contains(strings.ToLower(cols.Text(v)), strings.ToLower(val))
	}
	var c int
	switch kind {
	case "number", "currency", "rating", "lookup":
		want, err := strconv.ParseFloat(val, 64)
		if err != nil || empty {
			return f.Op == "ne"
		}
		c = cmp.Compare(cols.Number(v), want)
	case "boolean":
		have := cols.Truth(v)
		want := val == "true" || val == "yes" || val == "1"
		if have == want {
			c = 0
		} else {
			c = 1
		}
	case "person", "multichoice":
		has := false
		for _, x := range append([]any{}, flat(v)...) {
			if cols.Text(x) == val {
				has = true
			}
		}
		if f.Op == "eq" {
			return has
		}
		return f.Op == "ne" && !has
	case "date", "datetime":
		if empty {
			return f.Op == "ne"
		}
		have := cols.Text(v)
		if len(val) == len(time.DateOnly) && len(have) > len(val) {
			have = have[:len(val)] // a filter on a day takes the whole day
		}
		c = strings.Compare(have, val)
	default:
		c = strings.Compare(strings.ToLower(cols.Text(v)), strings.ToLower(val))
	}
	switch f.Op {
	case "eq":
		return c == 0
	case "ne":
		return c != 0
	case "lt":
		return c < 0
	case "gt":
		return c > 0
	case "le":
		return c <= 0
	case "ge":
		return c >= 0
	}
	return false
}

func flat(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return []any{v}
}

func compareAny(a, b any) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	if x, ok := a.(float64); ok {
		if y, ok := b.(float64); ok {
			return cmp.Compare(x, y)
		}
	}
	return strings.Compare(strings.ToLower(cols.Text(a)), strings.ToLower(cols.Text(b)))
}

// doc is one file of a library with its state.
func (s *Service) doc(ctx context.Context, q *store.Queries, o opened, path string) (Doc, error) {
	n, err := s.files.Stat(ctx, o.fu, path)
	if err != nil {
		return Doc{}, err
	}
	ds, err := s.docs(ctx, q, o, []files.Node{n})
	if err != nil {
		return Doc{}, err
	}
	if len(ds) == 0 {
		return Doc{}, fault.NotFound
	}
	return ds[0], nil
}

// Doc is one file or folder of a library.
func (s *Service) Doc(ctx context.Context, actor Actor, spaceID, id int64, path string) (Doc, error) {
	q := store.New(s.pool)
	o, err := s.openLibrary(ctx, q, actor, spaceID, id, acl.Read)
	if err != nil {
		return Doc{}, err
	}
	return s.doc(ctx, q, o, path)
}

// Upload stores a file in a library (editors). Check-out and content
// approval apply through the files guard and observer.
func (s *Service) Upload(ctx context.Context, actor Actor, spaceID, id int64, path string, r io.Reader, size int64) (Doc, error) {
	q := store.New(s.pool)
	o, err := s.openLibrary(ctx, q, actor, spaceID, id, acl.Edit)
	if err != nil {
		return Doc{}, err
	}
	if _, _, err := s.files.Write(ctx, o.fu, path, r, size, files.WriteOptions{}); err != nil {
		return Doc{}, err
	}
	return s.doc(ctx, q, o, path)
}

// Mkdir makes a folder in a library (editors).
func (s *Service) Mkdir(ctx context.Context, actor Actor, spaceID, id int64, path string) (Doc, error) {
	q := store.New(s.pool)
	o, err := s.openLibrary(ctx, q, actor, spaceID, id, acl.Edit)
	if err != nil {
		return Doc{}, err
	}
	if _, err := s.files.Mkdir(ctx, o.fu, path); err != nil {
		return Doc{}, err
	}
	return s.doc(ctx, q, o, path)
}

// Move renames or moves within a library (editors).
func (s *Service) Move(ctx context.Context, actor Actor, spaceID, id int64, from, to string, expectedID int64, expectedETag string) (Doc, error) {
	q := store.New(s.pool)
	o, err := s.openLibrary(ctx, q, actor, spaceID, id, acl.Edit)
	if err != nil {
		return Doc{}, err
	}
	cond := files.Cond{ID: expectedID, IfMatch: expectedETag}
	if _, err := s.files.MoveEntry(ctx, o.fu, from, to, files.MoveOptions{Cond: cond}); err != nil {
		return Doc{}, files.SelectionError(err)
	}
	return s.doc(ctx, q, o, to)
}

// DeleteDoc moves a file or folder of a library to its trash (editors),
// unless retention, a hold or someone's check-out keeps it.
func (s *Service) DeleteDoc(ctx context.Context, actor Actor, spaceID, id int64, path string, expectedID int64, expectedETag string) error {
	o, err := s.openLibrary(ctx, store.New(s.pool), actor, spaceID, id, acl.Edit)
	if err != nil {
		return err
	}
	cond := files.Cond{ID: expectedID, IfMatch: expectedETag}
	_, err = s.files.DeleteEntry(ctx, o.fu, path, files.DeleteOptions{Cond: cond})
	return files.SelectionError(err)
}

// Download opens a file to read. A reader of a library under content
// approval gets the last approved version of a file changed since.
func (s *Service) Download(ctx context.Context, actor Actor, spaceID, id int64, path string, expectedFileID int64, expectedETag string) (io.ReadCloser, files.Node, error) {
	q := store.New(s.pool)
	o, err := s.openLibrary(ctx, q, actor, spaceID, id, acl.Read)
	if err != nil {
		return nil, files.Node{}, err
	}
	return s.download(ctx, q, o, path, expectedFileID, expectedETag)
}

// download is Download for a library already opened (o): a member's, or
// a public link's with a reader's rights (publichome.go).
func (s *Service) download(ctx context.Context, q *store.Queries, o opened, path string, expectedFileID int64, expectedETag string) (io.ReadCloser, files.Node, error) {
	n, vid, err := s.selectedDocument(ctx, q, o, path, expectedFileID, expectedETag)
	if err != nil {
		return nil, files.Node{}, err
	}
	if vid != 0 {
		vn, v, r, err := s.files.ReadVersion(ctx, o.fu, path, vid)
		if err != nil {
			return nil, files.Node{}, err
		}
		if vn.ID != n.ID {
			r.Close()
			return nil, files.Node{}, fault.NotFound
		}
		vn.Size, vn.MTime, vn.ETag = v.Size, v.MTime, n.ETag
		return r, vn, nil
	}
	r, err := s.files.ReadSelected(ctx, o.fu, n)
	return r, n, err
}

// selectedDocument binds a read to both the file and the version the
// caller saw. Check the authorised version before rendering a thumbnail,
// opening the download or handing the document to Office.
func (s *Service) selectedDocument(ctx context.Context, q *store.Queries, o opened, path string, expectedFileID int64, expectedETag string) (files.Node, int64, error) {
	n, err := s.files.Stat(ctx, o.fu, path)
	if err != nil {
		return files.Node{}, 0, err
	}
	if expectedFileID != 0 && n.ID != expectedFileID {
		return files.Node{}, 0, fault.NotFound
	}
	var vid int64
	if o.lv < acl.Edit && o.lib.ContentApproval {
		// A gap in history never authorises a fallback to the draft.
		rows, err := q.ApprovedSpaceFiles(ctx, []int64{n.ID})
		if err != nil {
			return files.Node{}, 0, err
		}
		if len(rows) != 1 || rows[0].LibraryID != o.lib.ID || rows[0].Etag != n.ETag {
			return files.Node{}, 0, fault.NotFound
		}
		v := rows[0]
		vid = v.VersionID
		if vid != 0 {
			n.Size, n.MTime, n.ETag = v.Size, v.Mtime, versionTag(vid)
		}
	}
	if expectedETag != "" && n.ETag != expectedETag {
		return files.Node{}, 0, fault.NotFound
	}
	return n, vid, nil
}

// versionTag is the etag of a kept version shown in place of a draft.
func versionTag(id int64) string { return "version-" + strconv.FormatInt(id, 10) }

// approvedFiles resolves a whole listing in one query. Do not publish a
// draft's size or date alongside a link that serves the approved version.
func approvedFiles(ctx context.Context, q *store.Queries, ids []int64) (map[int64]store.ApprovedSpaceFilesRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := q.ApprovedSpaceFiles(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]store.ApprovedSpaceFilesRow, len(rows))
	for _, v := range rows {
		out[v.ID] = v
	}
	return out, nil
}

// Seen is a library's file as the actor sees it (its rights in Perm) and
// whether it is in an end-to-end folder: what the organisation's
// watermarks are decided on (internal/httpapi watermark.go), asked only
// under a policy that marks.
func (s *Service) Seen(ctx context.Context, actor Actor, spaceID, id int64, path string) (files.Node, bool, error) {
	o, err := s.openLibrary(ctx, store.New(s.pool), actor, spaceID, id, acl.Read)
	if err != nil {
		return files.Node{}, false, err
	}
	n, err := s.files.Stat(ctx, o.fu, path)
	if err != nil {
		return files.Node{}, false, err
	}
	return n, s.files.EndToEnd(ctx, o.fu, path), nil
}

// Preview is a file's thumbnail, for those who may see the file.
func (s *Service) Preview(ctx context.Context, actor Actor, spaceID, id int64, path string, w, h int, expectedFileID int64, expectedETag string) ([]byte, string, string, error) {
	q := store.New(s.pool)
	o, err := s.openLibrary(ctx, q, actor, spaceID, id, acl.Read)
	if err != nil {
		return nil, "", "", err
	}
	return s.preview(ctx, q, o, path, w, h, expectedFileID, expectedETag)
}

// preview applies the same version choice to library and published blocks.
func (s *Service) preview(ctx context.Context, q *store.Queries, o opened, path string, w, h int, expectedFileID int64, expectedETag string) ([]byte, string, string, error) {
	n, vid, err := s.selectedDocument(ctx, q, o, path, expectedFileID, expectedETag)
	if err != nil {
		return nil, "", "", err
	}
	if o.lv < acl.Edit && o.lib.ContentApproval {
		return s.files.VersionPreview(ctx, o.fu, n, vid, w, h)
	}
	return s.files.PreviewSelected(ctx, o.fu, n, w, h)
}

// Versions lists a file's kept versions (editors).
func (s *Service) Versions(ctx context.Context, actor Actor, spaceID, id int64, path string) ([]files.Version, error) {
	o, err := s.openLibrary(ctx, store.New(s.pool), actor, spaceID, id, acl.Edit)
	if err != nil {
		return nil, err
	}
	return s.files.Versions(ctx, o.fu, path)
}

// RestoreVersion brings back a kept version (editors; check-out applies).
func (s *Service) RestoreVersion(ctx context.Context, actor Actor, spaceID, id int64, path string, vid int64) (Doc, error) {
	q := store.New(s.pool)
	o, err := s.openLibrary(ctx, q, actor, spaceID, id, acl.Edit)
	if err != nil {
		return Doc{}, err
	}
	if _, err := s.files.RestoreVersion(ctx, o.fu, path, vid); err != nil {
		return Doc{}, err
	}
	return s.doc(ctx, q, o, path)
}

// editDoc loads a file to change its library state, with its state row.
func (s *Service) editDoc(ctx context.Context, q *store.Queries, actor Actor, spaceID, id int64, path string, want acl.Level) (opened, files.Node, store.SpaceDocMetum, error) {
	o, err := s.openLibrary(ctx, q, actor, spaceID, id, want)
	if err != nil {
		return o, files.Node{}, store.SpaceDocMetum{}, err
	}
	n, err := s.files.Stat(ctx, o.fu, path)
	if err != nil {
		return o, n, store.SpaceDocMetum{}, err
	}
	m, err := q.EnsureDocMeta(ctx, store.EnsureDocMetaParams{FileID: n.ID, LibraryID: id})
	return o, n, m, err
}

// SetValues changes a file's column values (editors; not while someone
// else has it checked out, nor without checking out where the library
// requires it).
func (s *Service) SetValues(ctx context.Context, actor Actor, spaceID, id int64, path string, data map[string]any) (Doc, error) {
	var o opened
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		// editDoc's row is held from here on: another change of the same
		// file's values waits and starts from these.
		var n files.Node
		var m store.SpaceDocMetum
		var err error
		if o, n, m, err = s.editDoc(ctx, q, actor, spaceID, id, path, acl.Edit); err != nil {
			return err
		}
		if err := checkoutAllows(o.lib, m, actor.ID); err != nil {
			return err
		}
		have, err := libColumns(ctx, q, o.lib.ID)
		if err != nil {
			return err
		}
		old := map[string]any{}
		_ = json.Unmarshal(m.Data, &old)
		vals, err := tables.Check(ctx, q, have, func(table int64) tables.Open { return s.openList(actor, spaceID, table) }, data, old)
		if err != nil {
			return err
		}
		raw, _ := json.Marshal(vals)
		return q.SetDocValues(ctx, store.SetDocValuesParams{FileID: n.ID, Data: raw})
	})
	if err != nil {
		return Doc{}, err
	}
	return s.doc(ctx, store.New(s.pool), o, path)
}

var (
	errCheckedOut    = fault.New(423, "checked_out", "Someone else has this file checked out")
	errCheckOutFirst = fault.New(423, "check_out_first", "Check the file out before changing it")
)

// checkoutAllows: nobody else has the file out, and one has it out where
// the library requires check-out.
func checkoutAllows(lib store.SpaceLibrary, m store.SpaceDocMetum, user int64) error {
	if m.CheckedOutBy != nil && *m.CheckedOutBy != user {
		return errCheckedOut
	}
	if lib.RequireCheckout && (m.CheckedOutBy == nil || *m.CheckedOutBy != user) {
		return errCheckOutFirst
	}
	return nil
}

// CheckOut takes a file for oneself (editors): nobody else may change it
// until it is checked in or the check-out is discarded.
func (s *Service) CheckOut(ctx context.Context, actor Actor, spaceID, id int64, path string) (Doc, error) {
	q := store.New(s.pool)
	o, n, m, err := s.editDoc(ctx, q, actor, spaceID, id, path, acl.Edit)
	if err != nil {
		return Doc{}, err
	}
	if n.IsDir {
		return Doc{}, files.ErrIsDir
	}
	if m.CheckedOutBy != nil {
		if *m.CheckedOutBy == actor.ID {
			return s.doc(ctx, q, o, path)
		}
		return Doc{}, errCheckedOut
	}
	etag := n.ETag
	got, err := q.CheckOutDoc(ctx, store.CheckOutDocParams{FileID: n.ID, CheckedOutBy: &actor.ID, CheckoutEtag: &etag})
	if err != nil {
		return Doc{}, err
	}
	if got == 0 {
		return Doc{}, errCheckedOut // by someone else at the same moment
	}
	return s.doc(ctx, q, o, path)
}

// CheckIn gives a file back with a comment (its holder, or an owner
// taking it back).
func (s *Service) CheckIn(ctx context.Context, actor Actor, spaceID, id int64, path, comment string) (Doc, error) {
	q := store.New(s.pool)
	o, n, m, err := s.editDoc(ctx, q, actor, spaceID, id, path, acl.Edit)
	if err != nil {
		return Doc{}, err
	}
	if err := holderOrOwner(o, m, actor.ID); err != nil {
		return Doc{}, err
	}
	if err := q.CheckInDoc(ctx, store.CheckInDocParams{FileID: n.ID, CheckinComment: strings.TrimSpace(comment)}); err != nil {
		return Doc{}, err
	}
	return s.doc(ctx, q, o, path)
}

func holderOrOwner(o opened, m store.SpaceDocMetum, user int64) error {
	if m.CheckedOutBy == nil {
		return fault.Conflict("not_checked_out", "The file is not checked out")
	}
	if *m.CheckedOutBy != user && o.lv < acl.Full {
		return errCheckedOut
	}
	return nil
}

// DiscardCheckOut gives a file back as it was at check-out: changes made
// meanwhile are undone (they stay as versions).
func (s *Service) DiscardCheckOut(ctx context.Context, actor Actor, spaceID, id int64, path string) (Doc, error) {
	q := store.New(s.pool)
	o, n, m, err := s.editDoc(ctx, q, actor, spaceID, id, path, acl.Edit)
	if err != nil {
		return Doc{}, err
	}
	if err := holderOrOwner(o, m, actor.ID); err != nil {
		return Doc{}, err
	}
	at := *m.CheckedOutAt
	if m.CheckoutEtag == nil || *m.CheckoutEtag != n.ETag {
		vs, err := s.files.Versions(ctx, o.fu, path)
		if err != nil {
			return Doc{}, err
		}
		first := int64(0)
		for _, v := range vs {
			if v.ID >= at.UnixMicro() && (first == 0 || v.ID < first) {
				first = v.ID
			}
		}
		if first == 0 {
			return Doc{}, fault.Conflict("checkout_version_gone", "The version from check-out is no longer kept. Check the file in instead.")
		}
		// An owner taking it back holds it while it is restored: the
		// check-out refuses everybody else's change. It stays checked out
		// until the file is as it was.
		if *m.CheckedOutBy != actor.ID {
			if err := q.HandCheckOut(ctx, store.HandCheckOutParams{FileID: n.ID, CheckedOutBy: &actor.ID}); err != nil {
				return Doc{}, err
			}
		}
		if _, err := s.files.RestoreVersion(ctx, o.fu, path, first); err != nil {
			if *m.CheckedOutBy != actor.ID {
				err = errors.Join(err, q.HandCheckOut(ctx, store.HandCheckOutParams{FileID: n.ID, CheckedOutBy: m.CheckedOutBy}))
			}
			return Doc{}, err
		}
	}
	if err := q.CheckInDoc(ctx, store.CheckInDocParams{FileID: n.ID, CheckinComment: m.CheckinComment}); err != nil {
		return Doc{}, err
	}
	return s.doc(ctx, q, o, path)
}

// Approve decides the reviewed file. A replacement needs its own review.
// Take the same file lock as the observer before settling the request.
func (s *Service) Approve(ctx context.Context, actor Actor, spaceID, id int64, path string, approve bool, comment string, expectedID int64, expectedETag string) (Doc, error) {
	q := store.New(s.pool)
	o, err := s.openLibrary(ctx, q, actor, spaceID, id, acl.Full)
	if err != nil {
		return Doc{}, err
	}
	n, err := s.files.Stat(ctx, o.fu, path)
	if err != nil {
		return Doc{}, err
	}
	changed := fault.Conflict("file_changed", "The document changed. Open it again before deciding.")
	if n.IsDir || (expectedID != 0 && n.ID != expectedID) || (expectedETag != "" && n.ETag != expectedETag) {
		return Doc{}, changed
	}
	decision := "rejected"
	if approve {
		decision = "approved"
	}
	comment = strings.TrimSpace(comment)
	var after func()
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		etag, err := q.LockApprovalFile(ctx, store.LockApprovalFileParams{FileID: n.ID, LibraryID: id})
		if db.NotFound(err) || (err == nil && etag != n.ETag) {
			return changed
		}
		if err != nil {
			return err
		}
		// A grant can change while the reviewer is waiting on the file lock.
		a, library, err := s.library(ctx, q, actor, spaceID, id)
		if err != nil {
			return err
		}
		if err := acl.Need(a.at(library.ScopeID), acl.Full); err != nil {
			return err
		}
		if _, err := q.EnsureDocMeta(ctx, store.EnsureDocMetaParams{FileID: n.ID, LibraryID: id}); err != nil {
			return err
		}
		ap, err := q.LockFileContentApproval(ctx, store.LockFileContentApprovalParams{TargetID: n.ID, ContainerID: id})
		if err == nil {
			if ap.FileEtag != nil && *ap.FileEtag == etag {
				after, err = s.settle(ctx, q, ap, decision, actor, comment)
				return err
			}
			// A prior revision or a request made before version tracking.
			// This direct decision applies only to the file just reviewed.
			if err := q.SetApprovalStatus(ctx, store.SetApprovalStatusParams{ID: ap.ID, Status: "cancelled"}); err != nil {
				return err
			}
		} else if !db.NotFound(err) {
			return err
		}
		return s.decideFile(ctx, q, actor, n.ID, id, n.Name, decision, comment)
	})
	if err != nil {
		return Doc{}, err
	}
	if after != nil {
		after()
	}
	return s.doc(ctx, q, o, path)
}

// decideFile records a decision about a file's content and, when it is
// approved, tells the library's alerts: its readers heard nothing before.
func (s *Service) decideFile(ctx context.Context, q *store.Queries, by Actor, fileID, libraryID int64, name, decision, comment string) error {
	if err := q.SetDocApproval(ctx, store.SetDocApprovalParams{FileID: fileID, Approval: &decision, ApprovalComment: comment}); err != nil || decision != "approved" {
		return err
	}
	lib, err := q.LibraryByID(ctx, libraryID)
	if err != nil {
		return err
	}
	s.alert(ctx, q, nil, &libraryID, by, "approved "+name+" in "+lib.Title, nil)
	return nil
}

// SetHold puts a file (or folder) on hold, or takes it off (full
// control): held, it cannot be deleted or moved away.
func (s *Service) SetHold(ctx context.Context, actor Actor, spaceID, id int64, path string, on bool) (Doc, error) {
	q := store.New(s.pool)
	o, n, _, err := s.editDoc(ctx, q, actor, spaceID, id, path, acl.Full)
	if err != nil {
		return Doc{}, err
	}
	if err := q.SetDocHold(ctx, store.SetDocHoldParams{FileID: n.ID, Hold: on}); err != nil {
		return Doc{}, err
	}
	return s.doc(ctx, q, o, path)
}

// ---------------------------------------------------- files system hooks --

var (
	errHeld     = fault.New(423, "held", "This is on hold and cannot be deleted or moved")
	errRetained = fault.New(423, "retained", "The library's retention keeps this for now")
)

// deletable refuses to delete or move away what a hold, the library's
// retention or another person's check-out keeps.
func (s *Service) deletable(ctx context.Context, q *store.Queries, lib store.SpaceLibrary, key, inner string, user int64) error {
	if lib.Hold {
		return errHeld
	}
	rows, err := q.DocMetaUnder(ctx, store.DocMetaUnderParams{StorageKey: key, Path: inner})
	if err != nil {
		return err
	}
	for _, r := range rows {
		switch {
		case r.Hold:
			return errHeld
		case r.CheckedOutBy != nil && *r.CheckedOutBy != user:
			return errCheckedOut
		case lib.RetentionDays != nil && time.Since(r.AddedAt) < time.Duration(*lib.RetentionDays)*24*time.Hour:
			return errRetained
		}
	}
	return nil
}

// librariesDeletable is deletable for every library of a space about to be
// deleted.
func (s *Service) librariesDeletable(ctx context.Context, q *store.Queries, spaceID, user int64) error {
	libs, err := q.ListLibraries(ctx, spaceID)
	if err != nil {
		return err
	}
	for _, l := range libs {
		if err := s.deletable(ctx, q, l, l.StorageKey, "", user); err != nil {
			return err
		}
	}
	return nil
}

// libraryGuard is the files system's guard for libraries' storages ("lib:"
// and "tf:"; a "tf:" storage is always a library since step S5): whoever
// changes a library's file (the web app, WebDAV, a sync app), its
// check-out, holds and retention apply.
type libraryGuard struct{ s *Service }

func (g libraryGuard) CheckChange(ctx context.Context, u files.User, key, inner string, entryID int64, op files.Op) error {
	q := store.New(g.s.pool)
	row, err := q.LibraryByKey(ctx, key)
	if db.NotFound(err) {
		return files.ErrNotFound
	}
	if err != nil {
		return err
	}
	lib := store.SpaceLibrary{ID: row.ID, SpaceID: row.SpaceID, RequireCheckout: row.RequireCheckout, RetentionDays: row.RetentionDays, Hold: row.Hold}
	switch op {
	case files.OpDelete, files.OpMoveOut:
		return g.s.deletable(ctx, q, lib, key, inner, u.ID)
	case files.OpWrite:
		if entryID == 0 {
			return nil
		}
		m, err := q.DocMetaOne(ctx, entryID)
		if db.NotFound(err) {
			m = store.SpaceDocMetum{FileID: entryID}
		} else if err != nil {
			return err
		}
		return checkoutAllows(lib, m, u.ID)
	}
	return nil
}

// libraryObserver hears of every change in a library: a new file gets its
// state row (when it was added, for retention); under content approval, a
// file changed by someone without full control waits for approval; alerts
// are queued.
type libraryObserver struct{ s *Service }

func (o libraryObserver) Changed(ctx context.Context, u files.User, key, inner, action string, e *store.FsEntry) {
	if e == nil {
		return
	}
	s := o.s
	var id int64
	var after func()
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		row, err := q.LibraryForChange(ctx, key)
		if db.NotFound(err) {
			return nil // a storage of this kind that is no library (yet)
		}
		if err != nil {
			return err
		}
		id = row.ID
		name := e.Name
		switch action {
		case "deleted":
			hears, err := s.hearsOf(ctx, q, row, e)
			if err != nil {
				return err
			}
			s.alert(ctx, q, nil, &id, Actor{ID: u.ID}, "deleted "+name+" in "+row.Title, s.libraryHearers(ctx, q, id, hears))
			return nil
		case "created", "changed", "moved", "copied", "restored_version":
		default:
			return nil
		}
		if !e.IsDir {
			// Ignore an old, delayed observer. It must not pin the next
			// writer's draft or cancel a newer review request.
			tag, err := q.LockApprovalFile(ctx, store.LockApprovalFileParams{FileID: e.ID, LibraryID: id})
			if db.NotFound(err) || (err == nil && tag != e.Etag) {
				return nil
			}
			if err != nil {
				return err
			}
		}
		// What came from elsewhere is new here, also inside a folder: a
		// decision made in another library says nothing about this one.
		isNew, tells, err := s.arrived(ctx, q, u, row, e, action == "moved")
		if after = tells; err != nil || e.IsDir {
			return err
		}
		verb := "changed "
		if action == "created" {
			verb = "added "
		}
		// Told last, when the change's own approval is known.
		tell := func() error {
			hears, err := s.hearsOf(ctx, q, row, e)
			if err == nil {
				s.alert(ctx, q, nil, &id, Actor{ID: u.ID}, verb+name+" in "+row.Title, s.libraryHearers(ctx, q, id, hears))
			}
			return err
		}
		if isNew || action == "moved" {
			return tell()
		}
		if _, err := q.EnsureDocMeta(ctx, store.EnsureDocMetaParams{FileID: e.ID, LibraryID: id}); err != nil {
			return err
		}
		// Sign-offs also exist in libraries without content approval. A
		// request for this revision may already have arrived before its
		// observer, so only withdraw requests for different revisions.
		if err := q.CancelObsoleteFileApprovals(ctx, store.CancelObsoleteFileApprovalsParams{FileID: e.ID, Etag: e.Etag}); err != nil {
			return err
		}
		if row.ContentApproval {
			a, mayApprove, err := s.writers(ctx, q, u, row)
			if err != nil {
				return err
			}
			if after, err = s.judgeFile(ctx, q, a, mayApprove, row, e.ID, name, e.Etag); err != nil {
				return err
			}
		}
		return tell()
	})
	if err == nil && after != nil {
		after()
	}
	if err != nil {
		s.log.ErrorContext(ctx, "spaces: library change not recorded", "library", id, "err", err)
	}
}

// judgeFile records a file's new content in a library under content
// approval: approved when its writers may approve it, otherwise waiting,
// with its owners asked. It returns what to call after commit.
func (s *Service) judgeFile(ctx context.Context, q *store.Queries, a access, mayApprove bool, lib store.LibraryForChangeRow, fileID int64, name, etag string) (func(), error) {
	state := "pending"
	if mayApprove {
		state = "approved"
	}
	if err := q.SetDocApproval(ctx, store.SetDocApprovalParams{FileID: fileID, Approval: &state}); err != nil || mayApprove {
		return nil, err
	}
	return s.askContentApproval(ctx, q, a, "file", fileID, lib.ID, lib.ScopeID, name, &etag)
}

// arrived treats the files that came with e (itself, or those in it) to a
// library from elsewhere as new ones: nothing decided about them before
// counts, and under content approval whoever brought them is judged as
// their writer. What was only renamed or changed inside the library keeps
// its state. It answers whether there were any, and what to call after
// commit.
func (s *Service) arrived(ctx context.Context, q *store.Queries, u files.User, lib store.LibraryForChangeRow, e *store.FsEntry, moved bool) (bool, func(), error) {
	rows, err := q.LockArrivedFiles(ctx, store.LockArrivedFilesParams{StorageKey: e.StorageKey, Path: e.Path, LibraryID: lib.ID,
		Moved: moved, RootID: e.ID, RootEtag: e.Etag})
	if err != nil || len(rows) == 0 {
		return false, nil, err
	}
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	if err := q.ResetArrivedDocs(ctx, store.ResetArrivedDocsParams{Ids: ids, LibraryID: lib.ID}); err != nil || !lib.ContentApproval {
		return true, nil, err
	}
	a, mayApprove, err := s.writers(ctx, q, u, lib)
	if err != nil {
		return true, nil, err
	}
	var tells []func()
	for _, r := range rows {
		tell, err := s.judgeFile(ctx, q, a, mayApprove, lib, r.ID, r.Name, r.Etag)
		if err != nil {
			return true, nil, err
		}
		if tell != nil {
			tells = append(tells, tell)
		}
	}
	return true, func() {
		for _, tell := range tells {
			tell()
		}
	}, nil
}

// hearsOf is the level at which someone may hear of a change to a file:
// under content approval its editors alone, until its content is approved.
func (s *Service) hearsOf(ctx context.Context, q *store.Queries, lib store.LibraryForChangeRow, e *store.FsEntry) (acl.Level, error) {
	if !lib.ContentApproval || e.IsDir {
		return acl.Read, nil
	}
	shown, err := q.DocShownToReaders(ctx, store.DocShownToReadersParams{FileID: e.ID, LibraryID: lib.ID})
	if err != nil || !shown {
		return acl.Edit, err
	}
	return acl.Read, nil
}

// writers answers whether a change to a library under content approval may
// go to its readers at once: everyone whose work it carries has full
// control. The person it is saved as is not enough: a document several
// people edit together is saved by one of them (files.Authors), a public
// link's visitor writes as the link's owner, and someone a file was shared
// with need not be in the space at all. a is the writer's own access, for
// the request the change makes.
func (s *Service) writers(ctx context.Context, q *store.Queries, u files.User, lib store.LibraryForChangeRow) (a access, mayApprove bool, err error) {
	a, err = s.open(ctx, q, Actor{ID: u.ID, Guest: u.Guest}, lib.SpaceID)
	if errors.Is(err, fault.NotFound) {
		space, err := q.GetSpace(ctx, lib.SpaceID)
		return access{space: space, actor: Actor{ID: u.ID, Guest: u.Guest}}, false, err
	}
	if err != nil || u.ThroughShare() || a.at(lib.ScopeID) < acl.Full {
		return a, false, err
	}
	for _, id := range files.Authors(ctx) {
		if id == u.ID {
			continue
		}
		if id == 0 {
			return a, false, nil
		}
		other, err := s.open(ctx, q, Actor{ID: id}, lib.SpaceID)
		if errors.Is(err, fault.NotFound) {
			return a, false, nil
		}
		if err != nil {
			return a, false, err
		}
		if other.at(lib.ScopeID) < acl.Full {
			return a, false, nil
		}
	}
	return a, true, nil
}

// libraryReach is files' question about a library outside someone's Files
// (files.SetReach): their level in it, as the space's own screen has it.
// A reader of a library under content approval gets nothing here: the
// files system knows only the newest content, and they may see only the
// approved one (Approved).
func (s *Service) libraryReach(ctx context.Context, u files.User, key string) (files.LibraryMount, error) {
	lib, a, err := s.libraryOfKey(ctx, store.New(s.pool), Actor{ID: u.ID, Guest: u.Guest}, key)
	if err != nil {
		return files.LibraryMount{}, err
	}
	lv := a.at(lib.ScopeID)
	if lv < acl.Read || (lib.ContentApproval && lv < acl.Edit) {
		return files.LibraryMount{}, files.ErrNotFound
	}
	limit := int64(-1)
	if lib.QuotaBytes != nil {
		limit = *lib.QuotaBytes
	}
	return files.LibraryMount{Name: lib.Title, Key: key, Perm: permOf(lv, a.space.MembersShare), Limit: limit,
		Space: a.space.Title, SpaceSlug: a.space.Slug}, nil
}

// libraryRights is files' question about the makers of shares of
// libraries' files (files.SetLibraryRights): their level now, as
// permOf has it.
func libraryRights(ctx context.Context, q *store.Queries, who []files.LibraryOf) (map[files.LibraryOf]files.Perm, error) {
	var p store.LibraryLevelsParams
	for _, w := range who {
		p.Users, p.Keys = append(p.Users, w.UserID), append(p.Keys, w.Key)
	}
	rows, err := q.LibraryLevels(ctx, p)
	if err != nil {
		return nil, err
	}
	out := make(map[files.LibraryOf]files.Perm, len(rows))
	for _, r := range rows {
		out[files.LibraryOf{Key: r.StorageKey, UserID: r.UserID}] = permOf(acl.Level(r.Level), r.MembersShare)
	}
	return out, nil
}

// libraryOfKey is the library kept on a storage, and one's access to its
// space; files.ErrNotFound when there is neither.
func (s *Service) libraryOfKey(ctx context.Context, q *store.Queries, actor Actor, key string) (store.LibraryByKeyRow, access, error) {
	lib, err := q.LibraryByKey(ctx, key)
	if db.NotFound(err) {
		return lib, access{}, files.ErrNotFound
	}
	if err != nil {
		return lib, access{}, err
	}
	a, err := s.open(ctx, q, actor, lib.SpaceID)
	if errors.Is(err, fault.NotFound) {
		err = files.ErrNotFound
	}
	return lib, a, err
}

// ApprovedFile is a file as a reader of a library under content approval
// is shown it: the approved content's size, time and etag, read only, at
// its place under files.SpaceRoot. Space, Library and Inner are what
// Download reads it by.
type ApprovedFile struct {
	Node           files.Node
	Space, Library int64
	Inner          string
}

// Approved is a file of a library under content approval by its id, for a
// reader. Everyone else reaches a library's file through the files system;
// they, and files never approved, get files.ErrNotFound.
func (s *Service) Approved(ctx context.Context, actor Actor, id int64) (ApprovedFile, error) {
	rows, err := store.New(s.pool).EntriesByIDs(ctx, []int64{id})
	if err != nil {
		return ApprovedFile{}, err
	}
	if len(rows) == 0 || rows[0].IsDir {
		return ApprovedFile{}, files.ErrNotFound
	}
	f, err := s.ApprovedAt(ctx, actor, rows[0].StorageKey, rows[0].Path)
	if err == nil && f.Node.ID != id {
		err = files.ErrNotFound
	}
	return f, err
}

// ApprovedAt is Approved for a file's place in its storage.
func (s *Service) ApprovedAt(ctx context.Context, actor Actor, key, inner string) (ApprovedFile, error) {
	if !strings.HasPrefix(key, "lib:") && !strings.HasPrefix(key, "tf:") {
		return ApprovedFile{}, files.ErrNotFound
	}
	q := store.New(s.pool)
	lib, a, err := s.libraryOfKey(ctx, q, actor, key)
	if err != nil {
		return ApprovedFile{}, err
	}
	if !lib.ContentApproval || a.at(lib.ScopeID) != acl.Read {
		return ApprovedFile{}, files.ErrNotFound
	}
	o, err := s.openLibrary(ctx, q, actor, lib.SpaceID, lib.ID, acl.Read)
	if err != nil {
		return ApprovedFile{}, err
	}
	at := "/" + strings.Trim(inner, "/")
	n, _, err := s.selectedDocument(ctx, q, o, at, 0, "")
	if err != nil {
		return ApprovedFile{}, err
	}
	if n.IsDir || s.files.EndToEnd(ctx, o.fu, at) {
		return ApprovedFile{}, files.ErrNotFound
	}
	n.Path, n.Perm, n.Foreign, n.MountKind, n.Mount = "/"+files.SpacePoint(key)+at, files.PermRead, true, files.MountLibrary, ""
	return ApprovedFile{Node: n, Space: lib.SpaceID, Library: lib.ID, Inner: at}, nil
}

// ApprovedFile and OpenApproved are Approved as Office asks for it
// (office.ApprovedFiles).
func (s *Service) ApprovedFile(ctx context.Context, u files.User, id int64) (files.Node, error) {
	f, err := s.Approved(ctx, Actor{ID: u.ID, Guest: u.Guest}, id)
	return f.Node, err
}

func (s *Service) OpenApproved(ctx context.Context, u files.User, id int64) (io.ReadCloser, files.Node, error) {
	a := Actor{ID: u.ID, Guest: u.Guest}
	f, err := s.Approved(ctx, a, id)
	if err != nil {
		return nil, files.Node{}, err
	}
	return s.Download(ctx, a, f.Space, f.Library, f.Inner, id, f.Node.ETag)
}

// filesMounts are the libraries of one's spaces that show in Files, for
// everyone who can at least view them (sharing step S5): "<space>" for a
// space's first library (its Documents), "<space> - <library>" for the
// others. A library under content approval shows only to its editors: a
// viewer must never sync a file still waiting for approval, which the
// library's own screen hides from them (hiddenFrom).
func (s *Service) filesMounts(ctx context.Context, u files.User) ([]files.LibraryMount, error) {
	q := store.New(s.pool)
	levels, err := s.myScopes(ctx, q, Actor{ID: u.ID, Guest: u.Guest})
	if err != nil || len(levels) == 0 {
		return nil, err
	}
	scopes := make([]int64, 0, len(levels))
	for sc := range levels {
		scopes = append(scopes, sc)
	}
	rows, err := q.FilesLibraries(ctx, scopes)
	if err != nil {
		return nil, err
	}
	out := []files.LibraryMount{}
	for _, r := range rows {
		sc := r.SpaceScopeID
		if r.ScopeID != nil {
			sc = *r.ScopeID
		}
		lv := levels[sc]
		if lv < acl.Read || (r.ContentApproval && lv < acl.Edit) {
			continue
		}
		name := r.SpaceTitle
		if r.ID != r.FirstID {
			name += " - " + r.Title
		}
		limit := int64(-1)
		if r.QuotaBytes != nil {
			limit = *r.QuotaBytes
		}
		out = append(out, files.LibraryMount{Name: strings.ReplaceAll(name, "/", "-"), Key: r.StorageKey,
			Perm: permOf(lv, r.MembersShare), Limit: limit, Space: r.SpaceTitle, SpaceSlug: r.SpaceSlug})
	}
	return out, nil
}

// libraryKeys are the storages of the libraries of a space one may read,
// for search.
func libraryKeys(a access, libs []store.SpaceLibrary) ([]string, map[string]store.SpaceLibrary) {
	keys := []string{}
	byKey := map[string]store.SpaceLibrary{}
	for _, l := range libs {
		if a.at(l.ScopeID) >= acl.Read {
			k := l.StorageKey
			keys = append(keys, k)
			byKey[k] = l
		}
	}
	slices.Sort(keys)
	return keys, byKey
}

// StorageAccess is the access list's rows for a library's storage
// (shares.StorageAccess): everyone the space, or the library when it is
// restricted, is open to, with their role and the space's name as the
// reason ("Through the space Cardiology"). Unknown storages answer ok
// false.
func (s *Service) StorageAccess(ctx context.Context, key string) ([]shares.Access, bool, error) {
	q := store.New(s.pool)
	lib, err := q.LibraryByKey(ctx, key)
	if db.NotFound(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	space, err := q.GetSpace(ctx, lib.SpaceID)
	if err != nil {
		return nil, false, err
	}
	scope := lib.SpaceScopeID
	if lib.ScopeID != nil {
		scope = *lib.ScopeID
	}
	grants, err := acl.Grants(ctx, q, scope)
	if err != nil {
		return nil, false, err
	}
	out := make([]shares.Access, 0, len(grants))
	for _, g := range grants {
		lv := acl.ParseLevel(g.Level)
		a := shares.Access{Kind: g.Kind, ID: g.ID, Name: g.Name, Reason: shares.ReasonSpace, Via: lib.SpaceTitle,
			Reshare: lv == acl.Full || (lv == acl.Edit && space.MembersShare)}
		switch lv {
		case acl.Read:
			a.Role = shares.RoleView
		case acl.Edit:
			a.Role = shares.RoleEdit
		default:
			a.Role = shares.RoleManage
		}
		if g.Kind == "everyone" {
			a.Name = "Everyone in Hearth"
		}
		out = append(out, a)
	}
	return out, true, nil
}

// InFiles is one space as Files' Spaces view lists it: the space, and its
// libraries with where each sits in one's Files.
type InFiles struct {
	Space     Space            `json:"space"`
	Libraries []LibraryInFiles `json:"libraries"`
}

// LibraryInFiles is a library and its folder in one's Files.
type LibraryInFiles struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Path  string `json:"path"`
}

// SpacesInFiles lists one's spaces whose libraries show in one's Files
// (filesMounts decides which), for Files' Spaces view: three statements
// whatever the number of spaces (the spaces, their libraries, the mount
// table, which is cached).
func (s *Service) SpacesInFiles(ctx context.Context, actor Actor) ([]InFiles, error) {
	mine, err := s.Mine(ctx, actor)
	if err != nil || len(mine) == 0 {
		return []InFiles{}, err
	}
	points, err := s.files.LibraryPoints(ctx, actor.files())
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(mine))
	for i, x := range mine {
		ids[i] = x.ID
	}
	libs, err := store.New(s.pool).LibrariesOfSpaces(ctx, ids)
	if err != nil {
		return nil, err
	}
	bySpace := map[int64][]LibraryInFiles{}
	for _, l := range libs {
		if p, ok := points[l.StorageKey]; ok {
			bySpace[l.SpaceID] = append(bySpace[l.SpaceID], LibraryInFiles{ID: l.ID, Title: l.Title, Path: p})
		}
	}
	out := []InFiles{}
	for _, x := range mine {
		if l := bySpace[x.ID]; len(l) > 0 {
			out = append(out, InFiles{Space: x, Libraries: l})
		}
	}
	return out, nil
}
