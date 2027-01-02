package office

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"hearth/internal/files"
)

// Reply is a WOPI answer, written by the HTTP layer (internal/httpapi)
// exactly as given: WOPI clients read status codes and X-WOPI-* headers,
// not Hearth's error bodies.
type Reply struct {
	Status int
	Header map[string]string
	// JSON, when set, is the body as JSON.
	JSON any
	// Body, when set, is streamed (and closed); Length is its size or -1.
	Body   io.ReadCloser
	Length int64
}

func reply(status int, kv ...string) Reply {
	r := Reply{Status: status, Header: map[string]string{}, Length: -1}
	for i := 0; i+1 < len(kv); i += 2 {
		r.Header[kv[i]] = kv[i+1]
	}
	return r
}

// conflict is 409 with the lock that is held, as the specification asks.
func conflict(current, reason string) Reply {
	r := reply(http.StatusConflict, "X-WOPI-Lock", current)
	if reason != "" {
		r.Header["X-WOPI-LockFailureReason"] = reason
	}
	return r
}

// wopiTime is the time format WOPI uses (ISO 8601 with seven decimals).
func wopiTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.0000000Z") }

// userIDOf is the stable id the editor shows co-editors: the person, or
// a link's visitor per browser.
func userIDOf(g *Grant) string {
	if g.UserID != 0 {
		return "u" + itoa(g.UserID)
	}
	return "link-" + itoa(g.ShareID) + "-" + g.Visitor
}

// canCreateBeside says whether a new file may be made next to this one
// ("save as", conversion): the person may create in its folder. A link to
// one file has no folder to write in.
func (s *Service) canCreateBeside(ctx context.Context, a *Access) bool {
	dir := path.Dir(a.Node.Path)
	if a.Node.Path == "/" || dir == a.Node.Path {
		return false
	}
	n, err := s.files.Stat(ctx, a.User, dir)
	return err == nil && n.IsDir && n.Perm.Has(files.PermCreate)
}

// canRename says whether the file may be renamed: editing, not through a
// link, and not the top item of someone else's share.
func canRename(a *Access) bool {
	return a.CanWrite && a.Link == nil && a.Node.Mount == ""
}

// shownTime is the time the engine is given for the file. An approved
// version's is moved by a tenth of a microsecond: Postgres keeps whole
// microseconds, so it never equals a draft's, and the engine, which finds
// a document opened to read by its id and time, never shows one for the
// other.
func shownTime(a *Access) time.Time {
	if a.Grant.Approved {
		return a.Node.MTime.Truncate(time.Microsecond).Add(100 * time.Nanosecond)
	}
	return a.Node.MTime
}

// canPick says whether this person may put pictures and links from their
// own Files in the document: they edit it, and are neither a link's
// visitor nor a guest.
func canPick(a *Access) bool { return a.CanWrite && a.Person != nil && a.Person.Kind != "guest" }

// folderName is the folder a file is in, as the editor names it; none for
// the top of a library reached outside one's Files (files.SpaceRoot),
// whose place is a number.
func folderName(p string) string {
	dir := path.Dir(p)
	if _, inner, ok := files.SpacePlace(dir); ok && inner == "" {
		return ""
	}
	return path.Base(dir)
}

// CheckFileInfo describes the file and what this person may do with it.
func (s *Service) CheckFileInfo(ctx context.Context, a *Access) (Reply, error) {
	n := a.Node
	brand := "Hearth"
	if s.theming != nil {
		if inst, err := s.theming.Effective(ctx, 0); err == nil && inst.Name != "" {
			brand = inst.Name
		}
	}
	owner := n.Owner
	if owner == "" && a.Person != nil {
		owner = a.Person.Username
	}
	info := map[string]any{
		"BaseFileName":     n.Name,
		"Size":             n.Size,
		"Version":          n.ETag,
		"LastModifiedTime": wopiTime(shownTime(a)),
		"OwnerId":          owner,
		"UserId":           userIDOf(&a.Grant),
		"UserFriendlyName": a.Grant.Name,
		// A link's visitor gave their name to Hearth (or is "Guest"), so
		// the editor shows it rather than asking again or naming nobody.
		"IsAnonymousUser":            false,
		"UserCanWrite":               a.CanWrite,
		"ReadOnly":                   !a.CanWrite,
		"UserCanRename":              canRename(a),
		"UserCanNotWriteRelative":    !(a.CanWrite && s.canCreateBeside(ctx, a)),
		"SupportsLocks":              true,
		"SupportsGetLock":            true,
		"SupportsExtendedLockLength": true,
		"SupportsUpdate":             true,
		"SupportsRename":             true,
		"SupportsDeleteFile":         false,
		// The editor's page posts its messages to Hearth's page only.
		"PostMessageOrigin":           s.origin,
		"ClosePostMessage":            true,
		"EditNotificationPostMessage": true,
		// Sharing and versions open Hearth's own panels; not for link
		// visitors, who can neither share nor see versions.
		"FileSharingPostMessage": a.Link == nil && n.Perm.Has(files.PermShare),
		"FileVersionPostMessage": a.Link == nil && !a.Grant.Approved,
		// "From Hearth" in the picture menus, and the button for a link to
		// a file: Hearth's page opens its own picker for them. Only for
		// people with Files of their own to pick from.
		"EnableInsertRemoteImage":   canPick(a),
		"HearthFileLinkPostMessage": canPick(a),
		// The same for a mail merge's list and a document to compare with.
		"HearthFilePostMessage": canPick(a) && s.givesSources(),
		// Mentions in comments and links to a place in the document
		// (mentions.go): Hearth's page answers both. Not for a link's
		// visitor, whom the page can name nobody to.
		"UserMentionPostMessage": a.Person != nil,
		"BreadcrumbBrandName":    brand,
		"BreadcrumbFolderName":   folderName(n.Path),
	}
	secure, _, err := s.secureView(ctx, a)
	if err != nil {
		return Reply{}, err
	}
	if secure {
		// A merge's letters could not be saved.
		info["HearthFilePostMessage"] = false
		// Secure view: nothing leaves the editor (the watermark itself
		// goes with the open request, open.go).
		info["DisableCopy"], info["CopyPasteRestrictions"] = true, "CurrentDocumentOnly"
	}
	if secure || hidesDownload(a) {
		info["DisablePrint"], info["HidePrintOption"], info["DisableExport"], info["HideExportOption"] = true, true, true, true
	}
	return Reply{Status: http.StatusOK, JSON: info, Header: map[string]string{}}, nil
}

// GetFile streams the file. maxExpected is X-WOPI-MaxExpectedSize (0:
// none).
func (s *Service) GetFile(ctx context.Context, a *Access, maxExpected int64) (Reply, error) {
	if maxExpected > 0 && a.Node.Size > maxExpected {
		return reply(http.StatusPreconditionFailed), nil
	}
	read := func() (io.ReadCloser, files.Node, error) { return s.files.Read(ctx, a.User, a.Node.Path, 0, -1) }
	if a.Grant.Approved {
		read = func() (io.ReadCloser, files.Node, error) { return s.approved.OpenApproved(ctx, a.User, a.Node.ID) }
	}
	r, n, err := read()
	if err != nil {
		return Reply{}, err
	}
	out := reply(http.StatusOK, "X-WOPI-ItemVersion", n.ETag, "Content-Type", "application/octet-stream")
	out.Body, out.Length = r, n.Size
	return out, nil
}

// PutFileRequest is a save.
type PutFileRequest struct {
	Lock string
	Body io.Reader
	Size int64
	// Unchanged: the engine's save after the last editor left, with nothing
	// changed since it last saved.
	Unchanged bool
}

// PutFile stores new content: through internal/files (so the quota, the
// virus scan, versions, activity and the sync clients see an ordinary
// write), presenting the Office file lock. The file must be locked with
// the same lock, or be empty and unlocked (a new file's first content).
func (s *Service) PutFile(ctx context.Context, a *Access, in PutFileRequest) (Reply, error) {
	if !a.CanWrite {
		return reply(http.StatusUnauthorized), nil
	}
	held, err := s.readLock(ctx, a.Node.ID)
	if err != nil {
		return Reply{}, err
	}
	switch {
	case held == nil && a.Node.Size > 0:
		return conflict("", "The file is not locked"), nil
	case held != nil && held.ID != in.Lock:
		return conflict(held.ID, "Locked by another editing session"), nil
	case a.Late && in.Unchanged:
		// The last editor left, and the last to type was somebody who lost
		// their access (ended.go): it is all in the file already.
		return Reply{Status: http.StatusOK, Header: map[string]string{"X-WOPI-ItemVersion": a.Node.ETag},
			JSON: map[string]string{"LastModifiedTime": wopiTime(a.Node.MTime)}}, nil
	case a.Late:
		s.log.WarnContext(ctx, "office: a save by somebody without access was refused", "file", a.Node.ID)
		return reply(http.StatusUnauthorized), nil
	}
	opt := files.WriteOptions{}
	if held != nil {
		opt.LockTokens = []string{held.Dav}
	}
	who, err := s.authors(ctx, a)
	if err != nil {
		return Reply{}, err
	}
	n, _, err := s.files.Write(files.WithAuthors(ctx, who), a.User, a.Node.Path, in.Body, in.Size, opt)
	switch {
	case errors.Is(err, files.ErrQuota):
		return reply(http.StatusInsufficientStorage), nil
	case errors.Is(err, files.ErrLocked):
		return conflict("", "The file is locked by another program"), nil
	case err != nil:
		return Reply{}, err
	}
	return Reply{Status: http.StatusOK, Header: map[string]string{"X-WOPI-ItemVersion": n.ETag},
		JSON: map[string]string{"LastModifiedTime": wopiTime(n.MTime)}}, nil
}

// Locking answers LOCK (with oldLock: UnlockAndRelock), REFRESH_LOCK,
// UNLOCK and GET_LOCK.
func (s *Service) Locking(ctx context.Context, a *Access, op, want, oldLock string) (Reply, error) {
	var res lockResult
	var err error
	switch op {
	case "GET_LOCK":
		held, err := s.readLock(ctx, a.Node.ID)
		if err != nil {
			return Reply{}, err
		}
		return reply(http.StatusOK, "X-WOPI-Lock", idOf(held)), nil
	case "LOCK":
		if want == "" {
			return reply(http.StatusBadRequest), nil
		}
		if !a.CanWrite {
			// A reader's editor locks nothing; it is told the file is free.
			return reply(http.StatusOK, "X-WOPI-ItemVersion", a.Node.ETag), nil
		}
		res, err = s.lock(ctx, a, want, oldLock)
	case "REFRESH_LOCK":
		if !a.CanWrite {
			return reply(http.StatusOK), nil
		}
		res, err = s.refreshLock(ctx, a, want)
	case "UNLOCK":
		if !a.CanWrite {
			return reply(http.StatusOK), nil
		}
		if res, err = s.unlock(ctx, a, want); err == nil && res.ok {
			err = s.leaveAuthors(ctx, a)
		}
	default:
		return reply(http.StatusNotImplemented), nil
	}
	if err != nil {
		return Reply{}, err
	}
	if !res.ok {
		return conflict(res.current, res.reason), nil
	}
	return reply(http.StatusOK, "X-WOPI-ItemVersion", a.Node.ETag), nil
}

// RelativeRequest is PutRelativeFile ("save as", and conversions): the new
// content and the target, suggested (Hearth may change it) or exact.
type RelativeRequest struct {
	Suggested, Relative string
	Overwrite           bool
	Body                io.Reader
	Size                int64
}

// PutRelative stores the body as a new file next to this one and answers
// with its WOPI address and a token for it.
func (s *Service) PutRelative(ctx context.Context, a *Access, in RelativeRequest) (Reply, error) {
	if !a.CanWrite || !s.canCreateBeside(ctx, a) {
		return reply(http.StatusNotImplemented), nil
	}
	if (in.Suggested == "") == (in.Relative == "") {
		return reply(http.StatusBadRequest), nil
	}
	dir := path.Dir(a.Node.Path)
	// name is the copy's here, wanted the one asked for.
	var name, wanted string
	if in.Suggested != "" {
		sug, err := decodeUTF7(in.Suggested)
		if err != nil {
			return reply(http.StatusBadRequest), nil
		}
		sug = copyName(sug, a.Node.Name)
		wanted = sug
		if name, err = s.files.FreeName(ctx, a.User, dir, sug); err != nil {
			return Reply{}, err
		}
	} else {
		rel, err := decodeUTF7(in.Relative)
		if err != nil || rel != path.Base("/"+rel) || !validName(rel) {
			return reply(http.StatusBadRequest, "X-WOPI-InvalidFileNameError", "Not a valid file name"), nil
		}
		name, wanted = rel, rel
		if existing, err := s.files.Stat(ctx, a.User, path.Join(dir, name)); err == nil {
			if !in.Overwrite {
				free, _ := s.files.FreeName(ctx, a.User, dir, name)
				return reply(http.StatusConflict, "X-WOPI-ValidRelativeTarget", free), nil
			}
			if held, err := s.readLock(ctx, existing.ID); err != nil {
				return Reply{}, err
			} else if held != nil {
				return conflict(held.ID, "The target is open in the editor"), nil
			}
		}
	}
	if !validName(name) {
		return reply(http.StatusBadRequest, "X-WOPI-InvalidFileNameError", "Not a valid file name"), nil
	}
	who, err := s.authors(ctx, a)
	if err != nil {
		return Reply{}, err
	}
	// A name that was free is taken only while it still is.
	opt := files.WriteOptions{}
	if !in.Overwrite || in.Suggested != "" {
		opt.IfNoneMatch = "*"
	}
	n, _, err := s.files.Write(files.WithAuthors(ctx, who), a.User, path.Join(dir, name), in.Body, in.Size, opt)
	switch {
	case errors.Is(err, files.ErrQuota):
		return reply(http.StatusInsufficientStorage), nil
	case errors.Is(err, files.ErrLocked):
		return conflict("", "The target is locked"), nil
	case opt.IfNoneMatch != "" && errors.Is(err, files.ErrPrecondition):
		return conflict("", "A file with this name was made meanwhile"), nil
	case err != nil:
		return Reply{}, err
	}
	s.copied(ctx, a, n, wanted)
	g := a.Grant
	g.FileID = n.ID
	token, _, err := s.issue(ctx, g)
	if err != nil {
		return Reply{}, err
	}
	src := WOPISrc(a.Settings, n.ID)
	return Reply{Status: http.StatusOK, Header: map[string]string{}, JSON: map[string]string{
		"Name":        n.Name,
		"Url":         src + "?access_token=" + token,
		"HostEditUrl": s.origin + "/office/" + itoa(n.ID),
		"HostViewUrl": s.origin + "/office/" + itoa(n.ID) + "?view=1",
	}}, nil
}

// maxCopyName is the longest name a copy is given, in bytes: what validName
// takes, less room for FreeName's number.
const maxCopyName = 250 - len(" (999)")

// copyName makes a file name of what was typed in Save Copy as. The engine
// can only say that saving failed, never why, so a name that cannot be is
// mended rather than refused: slashes become dashes (as in a mount's name),
// one with nothing before the extension takes own, the document's name, and
// one too long is cut before its extension.
func copyName(typed, own string) string {
	name := strings.TrimSpace(strings.NewReplacer("/", "-", `\`, "-", "\x00", "").Replace(typed))
	if strings.HasPrefix(name, ".") {
		name = strings.TrimSuffix(own, path.Ext(own)) + name
	}
	ext := path.Ext(name)
	base := strings.TrimSpace(strings.TrimSuffix(name, ext))
	if room := max(0, maxCopyName-len(ext)); len(base) > room {
		base = strings.TrimSpace(strings.ToValidUTF8(base[:room], ""))
	}
	return base + ext
}

// validName refuses what no file may be called.
func validName(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= 250 && !strings.ContainsAny(name, "/\\\x00") &&
		strings.TrimSpace(name) == name && !strings.HasPrefix(name, ".")
}

// Rename gives the file a new name (the editor sends it without the
// extension, which is kept). The Office lock moves with it.
func (s *Service) Rename(ctx context.Context, a *Access, lock, requested string) (Reply, error) {
	if !canRename(a) {
		return reply(http.StatusNotImplemented), nil
	}
	held, err := s.readLock(ctx, a.Node.ID)
	if err != nil {
		return Reply{}, err
	}
	if held != nil && held.ID != lock {
		return conflict(held.ID, "Locked by another editing session"), nil
	}
	want, err := decodeUTF7(requested)
	if err != nil {
		return reply(http.StatusBadRequest, "X-WOPI-InvalidFileNameError", "Not a valid file name"), nil
	}
	name := want + path.Ext(a.Node.Name)
	if !validName(want) || !validName(name) {
		return reply(http.StatusBadRequest, "X-WOPI-InvalidFileNameError", "Not a valid file name"), nil
	}
	to := path.Join(path.Dir(a.Node.Path), name)
	if to == a.Node.Path {
		return Reply{Status: http.StatusOK, Header: map[string]string{}, JSON: map[string]string{"Name": want}}, nil
	}
	if _, err := s.files.Stat(ctx, a.User, to); err == nil {
		return reply(http.StatusBadRequest, "X-WOPI-InvalidFileNameError", "A file with this name is already there"), nil
	}
	err = s.withLockMutex(ctx, a.Node.ID, func() error {
		cur, err := s.readLock(ctx, a.Node.ID)
		if err != nil {
			return err
		}
		var tokens []string
		if cur != nil {
			tokens = []string{cur.Dav}
		}
		if _, _, err := s.files.Move(ctx, a.User, a.Node.Path, to, false, tokens); err != nil {
			return err
		}
		if cur == nil {
			return nil
		}
		// The file lock stays at the old path; take a new one at the new.
		_ = s.files.Locks().Release(ctx, cur.Dav)
		fl, err := s.files.LockPath(ctx, a.User, to, false, false, lockOwner, lockTTL)
		if err != nil {
			return err
		}
		cur.Dav = fl.Token
		return s.writeLock(ctx, a.Node.ID, *cur)
	})
	switch {
	case errors.Is(err, files.ErrLocked):
		return conflict("", "The file is locked by another program"), nil
	case err != nil:
		return Reply{}, err
	}
	return Reply{Status: http.StatusOK, Header: map[string]string{}, JSON: map[string]string{"Name": want}}, nil
}

// WOPISrc is the address the engine reaches a file at.
func WOPISrc(set OfficeSettings, fileID int64) string {
	return wopiOrigin(set.WOPIURL) + "/api/v1/wopi/files/" + itoa(fileID)
}
