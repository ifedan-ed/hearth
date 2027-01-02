package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/auth/session"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/notes"
	"hearth/internal/shares"
)

// Public links: what a visitor with a link may do, under
// /api/v1/public/{token}. Every operation is Public in the access check
// (anyone may knock); the link itself is the key, checked here on every
// request by shares.OpenLink: token, expiry, download limit, and the
// password cookie. A visitor sees the shared item alone, at "/".

// PublicItem is a file or folder as a link's visitor sees it: never the
// owner's favourites, tags or comments.
type PublicItem struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	IsDir   bool      `json:"isDir"`
	Size    int64     `json:"size"`
	MTime   time.Time `json:"mtime"`
	Mime    string    `json:"mime"`
	ETag    string    `json:"etag"`
	Preview bool      `json:"preview"`
}

// PublicShare is a link's first screen.
type PublicShare struct {
	Token        string       `json:"token"`
	Name         string       `json:"name"`
	IsDir        bool         `json:"isDir"`
	Size         int64        `json:"size"`
	Mime         string       `json:"mime"`
	MTime        time.Time    `json:"mtime"`
	Owner        string       `json:"owner"`
	Note         string       `json:"note,omitempty"`
	Label        string       `json:"label,omitempty"`
	ExpiresAt    *time.Time   `json:"expiresAt,omitempty"`
	HideDownload bool         `json:"hideDownload"`
	CanUpload    bool         `json:"canUpload"`
	DropOnly     bool         `json:"dropOnly"`
	Preview      bool         `json:"preview"`
	Items        []PublicItem `json:"items"`
	// Office lists the extensions that open in Office through this link
	// (empty: none); Edit those the link may change there.
	Office     []string `json:"office"`
	OfficeEdit bool     `json:"officeEdit"`
	// Notebook: the shared folder is a notebook or a section of one; the
	// page shows its notes read-only (public-notebook) instead of files.
	Notebook string `json:"notebook,omitempty" enum:"notebook,section" doc:"A notebook or a section: shown as notes, view only"`
}

// PublicBoot is a link page's first-screen data (in Boot.Public).
type PublicBoot struct {
	Token string `json:"token"`
	// NeedsPassword: show the password prompt first.
	NeedsPassword bool `json:"needsPassword,omitempty"`
	// Error: why the link does not open (link_not_found, link_used_up).
	Error string       `json:"error,omitempty"`
	Share *PublicShare `json:"share,omitempty"`
	// Meeting: the page is a Talk meeting's (/meet/<token>), Token its
	// token; the page asks for the rest (talk-meeting).
	Meeting bool `json:"meeting,omitempty"`
	// Meetings: the visitor is signed in and has the Meetings app, where
	// the page sends them when they leave the meeting.
	Meetings bool `json:"meetings,omitempty"`
	// Interview: the page is somebody's own on an interview day
	// (/interview/<token>), Token theirs; the page asks for the rest.
	Interview bool `json:"interview,omitempty"`
	// Recorder: the page LiveKit's recorder records a call from
	// (talk.RecorderPage).
	Recorder bool `json:"recorder,omitempty"`
	// Notes: for a signed-in visitor of a notebook's link who has the
	// notebook shared with them directly, where it opens in their Notes
	// (with that share's rights); the page goes there at once.
	Notes string `json:"notes,omitempty"`
}

func (s *Server) publicItem(n files.Node) PublicItem {
	return PublicItem{Name: n.Name, Path: n.Path, IsDir: n.IsDir, Size: n.Size, MTime: n.MTime, Mime: n.Mime, ETag: n.ETag,
		Preview: s.files.HasPreview(n)}
}

// publicShare builds a link's first screen.
func (s *Server) publicShare(ctx context.Context, l *shares.Link) (PublicShare, error) {
	sh := l.Share
	out := PublicShare{Token: *sh.Token, Name: l.Root.Name, IsDir: l.Root.IsDir, Size: l.Root.Size, Mime: l.Root.Mime, MTime: l.Root.MTime,
		Owner: l.Owner, Note: sh.Note, Label: sh.Label, ExpiresAt: sh.ExpiresAt, HideDownload: sh.HideDownload,
		CanUpload: l.Root.IsDir && l.Perm().Has(files.PermCreate), DropOnly: l.DropOnly(), Preview: s.files.HasPreview(l.Root),
		Items: []PublicItem{}, Office: []string{}, Notebook: l.Notes}
	if s.office != nil && !l.DropOnly() {
		c := s.office.Capabilities(ctx, sh.OwnerID)
		out.Office, out.OfficeEdit = c.Extensions, l.Perm().Has(files.PermUpdate)
	}
	if l.Root.IsDir && !l.DropOnly() {
		_, list, err := s.files.List(ctx, l.User, "/")
		if err != nil {
			return out, err
		}
		for _, n := range list {
			out.Items = append(out.Items, s.publicItem(n))
		}
	}
	return out, nil
}

// publicBoot is the first-screen data of /s/<token>.
func (s *Server) publicBoot(r *http.Request, token string) *PublicBoot {
	pb := &PublicBoot{Token: token}
	cookie := ""
	if c, err := r.Cookie(shares.LinkCookie(token)); err == nil {
		cookie = c.Value
	}
	l, err := s.shares.OpenLink(r.Context(), token, cookie)
	if err != nil {
		var f *fault.Error
		if errors.As(err, &f) && f.Code == "password_required" {
			pb.NeedsPassword = true
		} else if errors.As(err, &f) {
			pb.Error = f.Code
		} else {
			pb.Error = "error"
		}
		return pb
	}
	share, err := s.publicShare(r.Context(), l)
	if err != nil {
		pb.Error = "error"
		return pb
	}
	pb.Share = &share
	return pb
}

// notesReach is where a signed-in visitor finds a notebook's link in
// their own Notes: the notebook is shared with them directly (or with a
// group or team of theirs), so the link opens it there, with that
// share's rights, rather than on the read-only page (/notes/shared/<id>,
// ?section=<id> for a section's link). "" for everyone else, the owner
// included (who may want to see what visitors see).
func (s *Server) notesReach(ctx context.Context, sess *session.Session, token string) string {
	if sess.State != session.Full || s.notebook == nil {
		return ""
	}
	reach, ok, err := s.shares.ReachInNotes(ctx, sess.UserID, token)
	if err != nil {
		s.log.WarnContext(ctx, "link: notes reach not read", "err", err)
		return ""
	}
	if !ok {
		return ""
	}
	to := fmt.Sprintf("/notes/shared/%d", reach.ShareID)
	if reach.Section != 0 {
		to += fmt.Sprintf("?section=%d", reach.Section)
	}
	return to
}

// linkAuth is the token in the path and the password cookie that goes with
// it. Embedded in every public input, it reads both itself (Huma fills
// path parameters only of the input's own fields, which each input
// declares as TokenParam for the document).
type linkAuth struct {
	Token  string `json:"-"`
	cookie string
	// head: only the headers are asked for, which is no download.
	head bool
}

func (l *linkAuth) Resolve(ctx huma.Context) []error {
	l.Token, l.head = ctx.Param("token"), ctx.Method() == http.MethodHead
	if c, err := huma.ReadCookie(ctx, shares.LinkCookie(l.Token)); err == nil {
		l.cookie = c.Value
	}
	return nil
}

// tokenParam declares the {token} path parameter.
type tokenParam struct {
	TokenParam string `path:"token" maxLength:"64"`
}

func (s *Server) link(ctx context.Context, a linkAuth) (*shares.Link, error) {
	return s.shares.OpenLink(ctx, a.Token, a.cookie)
}

type publicShareOutput struct{ Body PublicShare }

type publicNotebookOutput struct{ Body notes.LinkOutline }

type publicInfoInput struct {
	tokenParam
	linkAuth
}

type unlockInput struct {
	Token string `path:"token" maxLength:"64"`
	Body  struct {
		Password string `json:"password" maxLength:"200"`
	}
}

type unlockOutput struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
	Body      PublicShare
}

type publicPathInput struct {
	tokenParam
	linkAuth
	Path string `query:"path" maxLength:"4096" default:"/"`
}

type publicListOutput struct {
	Body struct {
		Folder PublicItem   `json:"folder"`
		Items  []PublicItem `json:"items"`
	}
}

type publicContentInput struct {
	tokenParam
	linkAuth
	Path     string `query:"path" maxLength:"4096" default:"/"`
	Download bool   `query:"download"`
	Range    string `header:"Range"`
}

type publicPreviewInput struct {
	tokenParam
	linkAuth
	Path        string `query:"path" maxLength:"4096" default:"/"`
	W           int    `query:"w" minimum:"16" maximum:"4096" default:"256"`
	H           int    `query:"h" minimum:"16" maximum:"4096" default:"256"`
	IfNoneMatch string `header:"If-None-Match"`
}

type publicUploadStart struct {
	tokenParam
	linkAuth
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"250"`
		Dir  string `json:"dir,omitempty" maxLength:"4096"`
		// Size is the whole file's length, which a visitor must say: the
		// chunks are held to it (files.PutChunk), so an upload never
		// finished cannot fill the disk.
		Size int64 `json:"size" minimum:"0"`
	}
	// InPlace: every chunk will come with its offset (uploads-start's
	// inPlace), so the file is put together as the chunks arrive.
	InPlace bool `query:"inPlace" doc:"Every chunk will be sent with its offset in the file"`
}

type publicUploadOutput struct {
	Body struct {
		ID   string `json:"id"`
		Path string `json:"path"`
	}
}

type publicChunkInput struct {
	tokenParam
	linkAuth
	ID string `path:"id" maxLength:"64"`
	N  int    `path:"n" minimum:"1" maximum:"10000"`
	// Offset is where the chunk lies in the file, for an upload started
	// with inPlace (-1: not said).
	Offset int64 `query:"offset" default:"-1" minimum:"-1" doc:"Where the chunk lies in the file (uploads started with inPlace)"`
	streamBody
}

type publicFinishInput struct {
	tokenParam
	linkAuth
	ID   string `path:"id" maxLength:"64"`
	Body struct {
		Size int64 `json:"size" minimum:"-1"`
	}
}

// maxPublicChunk bounds one chunk a visitor sends.
const maxPublicChunk = 64 << 20

func (s *Server) registerPublic() {
	tags := []string{"Public links"}
	register(s, huma.Operation{OperationID: "public-share", Method: http.MethodGet, Path: "/public/{token}", Tags: tags,
		Summary: "A link's first screen (401 password_required until unlocked)"}, Public,
		func(ctx context.Context, in *publicInfoInput) (*publicShareOutput, error) {
			l, err := s.link(ctx, in.linkAuth)
			if err != nil {
				return nil, err
			}
			ps, err := s.publicShare(ctx, l)
			return &publicShareOutput{Body: ps}, err
		})

	register(s, huma.Operation{OperationID: "public-unlock", Method: http.MethodPost, Path: "/public/{token}/unlock", Tags: tags,
		Summary: "Give a link's password"}, Public,
		func(ctx context.Context, in *unlockInput) (*unlockOutput, error) {
			value, err := s.shares.Unlock(ctx, clientOf(ctx).IP, in.Token, in.Body.Password)
			if err != nil {
				return nil, err
			}
			l, err := s.shares.OpenLink(ctx, in.Token, value)
			if err != nil {
				return nil, err
			}
			ps, err := s.publicShare(ctx, l)
			if err != nil {
				return nil, err
			}
			c := http.Cookie{Name: shares.LinkCookie(in.Token), Value: value, Path: "/", HttpOnly: true, Secure: s.cfg.Secure(),
				SameSite: http.SameSiteLaxMode, MaxAge: int((24 * time.Hour).Seconds())}
			return &unlockOutput{SetCookie: c, Body: ps}, nil
		})

	register(s, huma.Operation{OperationID: "public-list", Method: http.MethodGet, Path: "/public/{token}/list", Tags: tags,
		Summary: "A folder of a shared folder"}, Public,
		func(ctx context.Context, in *publicPathInput) (*publicListOutput, error) {
			l, err := s.link(ctx, in.linkAuth)
			if err != nil {
				return nil, err
			}
			dir, list, err := s.files.List(ctx, l.User, in.Path)
			if err != nil {
				return nil, err
			}
			out := &publicListOutput{}
			out.Body.Folder = s.publicItem(dir)
			out.Body.Items = make([]PublicItem, 0, len(list))
			for _, n := range list {
				out.Body.Items = append(out.Body.Items, s.publicItem(n))
			}
			return out, nil
		})

	register(s, huma.Operation{OperationID: "public-notebook", Method: http.MethodGet, Path: "/public/{token}/notebook", Tags: tags,
		Summary: "A shared notebook's or section's sections and pages, in Notes' order"}, Public,
		func(ctx context.Context, in *publicInfoInput) (*publicNotebookOutput, error) {
			l, err := s.link(ctx, in.linkAuth)
			if err != nil {
				return nil, err
			}
			if l.Notes == "" || s.notebook == nil {
				return nil, fault.New(404, "not_a_notebook", "This link is not to a notebook")
			}
			o, err := s.notebook.LinkOutline(ctx, l.User, l.Share.FileID, l.Notes, l.Root.Name)
			return &publicNotebookOutput{Body: o}, err
		})

	register(s, huma.Operation{OperationID: "public-content", Method: http.MethodGet, Path: "/public/{token}/content", Tags: tags,
		Summary:   "A shared file's content (Range supported); download=true counts against the download limit, and under one is always the whole file",
		Responses: map[string]*huma.Response{"200": {Description: "The file", Content: map[string]*huma.MediaType{"application/octet-stream": {}}}}}, Public,
		func(ctx context.Context, in *publicContentInput) (*huma.StreamResponse, error) {
			l, err := s.link(ctx, in.linkAuth)
			if err != nil {
				return nil, err
			}
			if in.Download && l.Share.HideDownload {
				return nil, shares.ErrNoDownload
			}
			n, err := s.files.Stat(ctx, l.User, in.Path)
			if err != nil {
				return nil, err
			}
			if n.IsDir {
				return nil, files.ErrIsDir
			}
			name := n.Name
			if n.Path == "/" {
				name = l.Root.Name
			}
			// A download counts before its first byte, unless it is a
			// further part of one through a link without a limit.
			rng := in.Range
			if in.Download && l.Limited() {
				rng = ""
			}
			count := func() error {
				if !in.Download || in.head {
					return nil
				}
				return s.shares.CountDownload(ctx, l)
			}
			// The maker's policy marks what links show: the copy is made
			// whole and counted as one download (watermark.go).
			if m := markOfLink(l, time.Now()); m != nil {
				c, ok, err := s.marked(ctx, n, m, "file", n.Mime, s.sealedIn(ctx, l.User, in.Path), func() (io.ReadCloser, error) {
					return s.files.ReadSelected(ctx, l.User, n)
				})
				if err != nil {
					return nil, err
				}
				if ok {
					if err := count(); err != nil {
						return nil, err
					}
					return serveMarked(c, dispositionOf(in.Download), markedName(name, n.Mime, c.Type)), nil
				}
			}
			r, n, part, err := s.openFileBytes(ctx, l.User, in.Path, bytesAsked{rng: rng, expectedFileID: n.ID})
			if err != nil {
				return nil, err
			}
			start, length, partial := part.start, part.length, part.partial
			if !partial {
				if err := count(); err != nil {
					r.Close()
					return nil, err
				}
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				defer r.Close()
				kind := "inline"
				if in.Download {
					kind = "attachment"
				}
				hctx.SetHeader("Content-Type", n.Mime)
				hctx.SetHeader("Content-Disposition", contentDisposition(kind, name))
				hctx.SetHeader("Content-Length", strconv.FormatInt(length, 10))
				hctx.SetHeader("Accept-Ranges", "bytes")
				hctx.SetHeader("ETag", `"`+n.ETag+`"`)
				hctx.SetHeader("Cache-Control", fileCache(in.Download, partial))
				hctx.SetHeader("Content-Security-Policy", "default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'; sandbox")
				if partial {
					hctx.SetHeader("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, start+length-1, n.Size))
					hctx.SetStatus(http.StatusPartialContent)
				} else {
					hctx.SetStatus(http.StatusOK)
				}
				if k, _ := io.CopyN(hctx.BodyWriter(), r, length); k < length {
					panic(http.ErrAbortHandler)
				}
			}}, nil
		})

	register(s, withBytes("The thumbnail", []string{"image/*"}, huma.Operation{OperationID: "public-preview", Method: http.MethodGet, Path: "/public/{token}/preview", Tags: tags,
		Summary: "A thumbnail of a shared file"}), Public,
		func(ctx context.Context, in *publicPreviewInput) (*huma.StreamResponse, error) {
			l, err := s.link(ctx, in.linkAuth)
			if err != nil {
				return nil, err
			}
			data, ctype, etag, err := s.files.Preview(ctx, l.User, in.Path, in.W, in.H)
			if errors.Is(err, files.ErrNoPreview) {
				return nil, fault.New(404, "no_preview", "No preview")
			}
			if err != nil {
				return nil, err
			}
			tag := `"` + etag + "-" + strconv.Itoa(files.PreviewSize(in.W)) + `"`
			if m := markOfLink(l, time.Now()); m != nil {
				n, err := s.files.Stat(ctx, l.User, in.Path)
				if err != nil {
					return nil, err
				}
				if data, err = s.markedPreview(ctx, n, m, data, ctype, etag, in.W, s.sealedIn(ctx, l.User, in.Path)); err != nil {
					return nil, err
				}
				tag = ""
			}
			return previewResponse(data, ctype, tag, in.IfNoneMatch, "private, max-age=3600"), nil
		})

	register(s, huma.Operation{OperationID: "public-zip", Method: http.MethodGet, Path: "/public/{token}/zip", Tags: tags,
		Summary:   "A shared folder (or a folder in it) as one zip; counts as a download",
		Responses: map[string]*huma.Response{"200": {Description: "A zip archive", Content: map[string]*huma.MediaType{"application/zip": {}}}}}, Public,
		func(ctx context.Context, in *publicPathInput) (*huma.StreamResponse, error) {
			l, err := s.link(ctx, in.linkAuth)
			if err != nil {
				return nil, err
			}
			if l.Share.HideDownload {
				return nil, shares.ErrNoDownload
			}
			if !l.Perm().Has(files.PermRead) {
				return nil, files.ErrForbidden
			}
			// A folder gone meanwhile is not found, and counts nothing.
			if _, err := s.files.Stat(ctx, l.User, in.Path); err != nil {
				return nil, err
			}
			if !in.head {
				if err := s.shares.CountDownload(ctx, l); err != nil {
					return nil, err
				}
			}
			name := l.Root.Name
			if p := strings.Trim(in.Path, "/"); p != "" {
				name = p[strings.LastIndexByte(p, '/')+1:]
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", "application/zip")
				hctx.SetHeader("Content-Disposition", contentDisposition("attachment", name+".zip"))
				hctx.SetHeader("Cache-Control", "private, no-store")
				hctx.SetStatus(http.StatusOK)
				if in.head {
					return
				}
				if err := s.files.ZipAs(hctx.Context(), l.User, in.Path, name, hctx.BodyWriter(), s.zipMarker(markOfLink(l, time.Now()), false)); err != nil {
					s.log.WarnContext(hctx.Context(), "public zip stopped", "err", err)
					// The archive has no end, so the download must not look done.
					panic(http.ErrAbortHandler)
				}
			}}, nil
		})

	register(s, huma.Operation{OperationID: "public-upload-start", Method: http.MethodPost, Path: "/public/{token}/uploads", Tags: tags,
		Summary: "Start an upload to a shared folder (never replaces: a taken name gets \" (2)\")", DefaultStatus: 201}, Public,
		func(ctx context.Context, in *publicUploadStart) (*publicUploadOutput, error) {
			l, err := s.link(ctx, in.linkAuth)
			if err != nil {
				return nil, err
			}
			if !l.Root.IsDir || !l.Perm().Has(files.PermCreate) {
				return nil, files.ErrForbidden
			}
			// Into the folder the visitor is in; a drop's visitor sees
			// no folders, so theirs go to the top.
			dir := "/"
			if !l.DropOnly() && in.Body.Dir != "" {
				dir = in.Body.Dir
			}
			dest, err := s.shares.DropName(ctx, l, dir, in.Body.Name)
			if err != nil {
				return nil, err
			}
			b := make([]byte, 12)
			_, _ = rand.Read(b)
			id := "link-" + hex.EncodeToString(b)
			start := s.files.StartUpload
			if in.InPlace {
				start = s.files.StartUploadInPlace
			}
			if _, err := start(ctx, l.User, id, dest, in.Body.Size); err != nil {
				return nil, err
			}
			out := &publicUploadOutput{}
			out.Body.ID, out.Body.Path = id, dest
			if l.DropOnly() {
				// A drop's visitor learns nothing of what is there.
				out.Body.Path = "/" + in.Body.Name
			}
			return out, nil
		})

	register(s, huma.Operation{OperationID: "public-upload-chunk", Method: http.MethodPut, Path: "/public/{token}/uploads/{id}/{n}", Tags: tags,
		Summary: "One chunk of an upload (at most 64 MB)"}, Public,
		func(ctx context.Context, in *publicChunkInput) (*empty, error) {
			l, err := s.link(ctx, in.linkAuth)
			if err != nil {
				return nil, err
			}
			if !l.Root.IsDir || !l.Perm().Has(files.PermCreate) {
				return nil, files.ErrForbidden
			}
			if !strings.HasPrefix(in.ID, "link-") || in.size > maxPublicChunk {
				return nil, fault.Invalid("chunk", "Not a valid chunk")
			}
			// Held to the length the upload announced and to the room
			// its folder has left (files.PutChunk).
			body := io.LimitReader(in.body, maxPublicChunk)
			if in.Offset >= 0 {
				return &empty{}, s.files.PutPart(ctx, l.User, in.ID, in.N, in.Offset, body, in.size)
			}
			return &empty{}, s.files.PutChunk(ctx, l.User, in.ID, in.N, body, in.size)
		})

	register(s, huma.Operation{OperationID: "public-upload-finish", Method: http.MethodPost, Path: "/public/{token}/uploads/{id}/finish", Tags: tags,
		Summary: "Join an upload's chunks into the file"}, Public,
		func(ctx context.Context, in *publicFinishInput) (*empty, error) {
			l, err := s.link(ctx, in.linkAuth)
			if err != nil {
				return nil, err
			}
			if !strings.HasPrefix(in.ID, "link-") {
				return nil, files.ErrNotFound
			}
			// The name was free at the start. Where another file took it
			// meanwhile, the upload goes to the next free one; where
			// nothing did, the refusal stands.
			dest := ""
			for try := 0; ; try++ {
				_, _, err = s.files.FinishUpload(ctx, l.User, in.ID, dest, in.Body.Size, files.WriteOptions{IfNoneMatch: "*"})
				taken := errors.Is(err, files.ErrForbidden) || errors.Is(err, files.ErrPrecondition)
				if !taken || try == 5 {
					return &empty{}, err
				}
				up, lost := s.files.UploadStatus(ctx, l.User, in.ID)
				if lost != nil {
					return &empty{}, err
				}
				free, lost := s.shares.DropName(ctx, l, path.Dir(up.Path), path.Base(up.Path))
				if lost != nil || free == up.Path {
					return &empty{}, err
				}
				dest = free
			}
		})
}

// Resolve runs both embedded resolvers (two embedded Resolve methods would
// otherwise cancel each other out).
func (in *publicChunkInput) Resolve(ctx huma.Context) []error {
	return append(in.linkAuth.Resolve(ctx), in.streamBody.Resolve(ctx)...)
}
