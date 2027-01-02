package httpapi

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hearth/internal/etag"
	"hearth/internal/readaudit"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/htmlpage"
	"hearth/internal/linkupload"
	"hearth/internal/searchpage"
	"hearth/internal/versiondiff"
)

// The Files API: everything the web app does with files, over
// files.Service, which applies permissions, quotas, locks, versions, the
// virus scan and the activity feed itself. Reads and writes are Device:
// an app password may use them as a browser may.

// fuser is the principal as the file system sees them.
func fuser(p *Principal) files.User {
	return files.User{ID: p.User.ID, Username: p.User.Username, Guest: p.User.Kind == "guest"}
}

// FileItem is a file or folder with what hangs on it, as listings show it.
type FileItem struct {
	files.Node
	Favourite bool        `json:"favourite"`
	Tags      []files.Tag `json:"tags"`
	Comments  int64       `json:"comments"`
	Preview   bool        `json:"preview"`
	// Shared is the mark a listing shows: "public" when anyone with a
	// link reaches it, "people" when named people, groups, teams or
	// other servers do (or it is shared with the viewer). Only on the
	// viewer's own items and the top of a share: what an owner did with
	// a shared folder stays the owner's.
	Shared string `json:"shared,omitempty" enum:"people,public"`
	// Approved: the approved version of a file in a library under content
	// approval, as its readers are shown it: read by path, never listed or
	// changed.
	Approved bool `json:"approved,omitempty"`
}

// shareMark is the listing's mark for a node from its live share kinds.
func shareMark(n files.Node, kinds []string) string {
	if n.Foreign {
		if n.Mount == files.MountShare {
			return "people"
		}
		return ""
	}
	mark := ""
	for _, k := range kinds {
		if k == "link" || k == "email" {
			return "public"
		}
		mark = "people"
	}
	return mark
}

// recentInput: how many recent files (Files' Recent view lists 100, the
// launcher five).
type recentInput struct {
	Limit int32 `query:"limit" minimum:"1" maximum:"100" default:"100"`
}

// items adds the extras to nodes in a few queries for the whole list.
func (s *Server) items(ctx context.Context, u files.User, nodes []files.Node) ([]FileItem, error) {
	ids := make([]int64, len(nodes))
	for i, n := range nodes {
		ids[i] = n.ID
	}
	x, err := s.files.ExtrasOf(ctx, u, ids)
	if err != nil {
		return nil, err
	}
	out := make([]FileItem, len(nodes))
	for i, n := range nodes {
		tags := x.Tags[n.ID]
		if tags == nil {
			tags = []files.Tag{}
		}
		out[i] = FileItem{Node: n, Favourite: x.Favourite[n.ID], Tags: tags, Comments: x.Comments[n.ID], Preview: s.files.HasPreview(n),
			Shared: shareMark(n, x.ShareTypes[n.ID])}
	}
	return out, nil
}

func (s *Server) item(ctx context.Context, u files.User, n files.Node) (FileItem, error) {
	list, err := s.items(ctx, u, []files.Node{n})
	if err != nil {
		return FileItem{}, err
	}
	return list[0], nil
}

type pathQuery struct {
	Path string `query:"path" maxLength:"4096" doc:"Path in one's tree, e.g. /Docs/a.pdf"`
}

type itemOutput struct{ Body FileItem }

// deletedOutput is 204, or 200 with a body when there is something to say.
type deletedOutput struct {
	Status int
	Body   *deletedOutputBody
}

type deletedOutputBody struct {
	Unlisted bool `json:"unlisted" doc:"The folder also held something Files does not show, such as a Google document, which went with it"`
}

// listInput is a folder to list, optionally on a condition: an app that
// keeps the folder offline sends the validator it holds and is answered
// 304 with no body when nothing it shows changed.
type listInput struct {
	Path        string `query:"path" maxLength:"4096" doc:"Path in one's tree, e.g. /Docs/a.pdf"`
	IfNoneMatch string `header:"If-None-Match" maxLength:"200" doc:"The ETag of an earlier listing: 304 when it still holds"`
	// Links asks for one's downloads from links still waiting or running
	// beside the listing: the web's Files sends it on its first listing of
	// a page only, so other listings (and other clients) cost nothing more.
	Links bool `header:"X-Hearth-Links" doc:"Also answer one's unfinished downloads from links (links)"`
}

// listOutput is a folder and its children. ETag validates what the apps
// show of the listing (listValidator); Status is 304 when the caller's
// If-None-Match still holds, and the body is then not sent.
type listOutput struct {
	Status int
	ETag   string `header:"ETag" doc:"Validates the folder and its children (not the quota)"`
	Body   *listOutputBody
}

type listOutputBody struct {
	Folder   FileItem    `json:"folder"`
	Children []FileItem  `json:"children"`
	Quota    files.Quota `json:"quota"`
	// Links is one's downloads from links still waiting or running, when
	// asked for (X-Hearth-Links); not part of the ETag.
	Links []linkupload.LinkUpload `json:"links,omitempty"`
}

// listValidator is the strong validator of a listing: SHA-256 over the
// JSON of the folder and its children, exactly as they are sent, so any
// change an app shows (a name, an etag, a favourite, a share, a preview,
// rights, comments, tags, marks) changes it. A folder's own etag is not
// enough: favourites, shares and comments change no etag. The quota is
// left out on purpose: it changes with any write anywhere in the
// account, and would make every revalidation miss.
func listValidator(folder FileItem, children []FileItem) (string, error) {
	h := sha256.New()
	enc := json.NewEncoder(h)
	if err := enc.Encode(folder); err != nil {
		return "", err
	}
	if err := enc.Encode(children); err != nil {
		return "", err
	}
	return `"l` + hex.EncodeToString(h.Sum(nil)[:16]) + `"`, nil
}

type itemsOutput struct {
	Body struct {
		Items []FileItem `json:"items"`
	}
}

type pathBody struct {
	Body struct {
		Path string `json:"path" maxLength:"4096"`
	}
}

// mkdirBody makes a folder; E2EE makes it end to end at birth (its
// first metadata follows from the browser: PUT /crypt/folder).
type mkdirBody struct {
	Body struct {
		Path string `json:"path" maxLength:"4096"`
		E2EE bool   `json:"e2ee,omitempty" doc:"End to end from the start (one's own files only)"`
	}
}

type transferInput struct {
	Body struct {
		From      string `json:"from" maxLength:"4096"`
		To        string `json:"to" maxLength:"4096"`
		Overwrite bool   `json:"overwrite,omitempty"`
	}
}

// streamBody is an input whose request body is read as a stream, never
// buffered (Huma reads a body only for a Body field; this has none).
type streamBody struct {
	body io.Reader
	size int64
	// readBy sets until when the rest of the body may arrive (Resolve's
	// uploadReadTime until then; the zero time: no limit).
	readBy func(time.Time) error
}

// uploadReadTime is how long one upload body may take to arrive: a 10 MB
// chunk from a phone on a poor connection is slow, and the server's own
// read timeout (two minutes, for ordinary requests) must not cut it off.
// Huma's 5-second body deadline does not apply here (these inputs read the
// stream themselves, with no Body field).
const uploadReadTime = 30 * time.Minute

// Resolve takes the body reader and its length (-1 when not sent).
func (b *streamBody) Resolve(ctx huma.Context) []error {
	b.readBy = ctx.SetReadDeadline
	_ = b.readBy(time.Now().Add(uploadReadTime))
	b.body = ctx.BodyReader()
	b.size = -1
	if cl := ctx.Header("Content-Length"); cl != "" {
		if n, err := strconv.ParseInt(cl, 10, 64); err == nil && n >= 0 {
			b.size = n
		}
	}
	return nil
}

type putInput struct {
	Path           string `query:"path" maxLength:"4096"`
	ExpectedFileID int64  `query:"expectedFileId" minimum:"1" doc:"Write only to the selected file at this path"`
	MTime          int64  `query:"mtime" doc:"The file's time, Unix seconds (0: now)"`
	Overwrite      bool   `query:"overwrite" default:"true"`
	// IfMatch makes a save from an editor safe: the file is replaced only
	// if it is still the version the editor loaded (412 "The file changed
	// meanwhile" otherwise), so a change made elsewhere is never lost.
	IfMatch string `header:"If-Match" maxLength:"200" doc:"Replace only if the file's ETag is still this"`
	streamBody
}

type uploadStart struct {
	// InPlace: the sender cuts the file itself and gives every chunk's
	// offset, so the server may put the file together as the chunks
	// arrive instead of joining them at the finish. In the address, not
	// the body: a server from before it then takes the same request (it
	// refuses a body field it does not know) and joins the chunks.
	InPlace bool `query:"inPlace" doc:"Every chunk will be sent with its offset in the file"`
	Body    struct {
		ID   string `json:"id" maxLength:"64" doc:"The client's id for the upload"`
		Path string `json:"path" maxLength:"4096"`
		Size int64  `json:"size" minimum:"-1"`
	}
}

type uploadOutput struct{ Body files.Upload }

type uploadID struct {
	ID string `path:"id" maxLength:"64"`
}

type chunkInput struct {
	ID string `path:"id" maxLength:"64"`
	N  int    `path:"n" minimum:"1" maximum:"10000"`
	// Offset is where the chunk lies in the file, for an upload started
	// with inPlace (-1: not said).
	Offset int64 `query:"offset" default:"-1" minimum:"-1" doc:"Where the chunk lies in the file (uploads started with inPlace)"`
	streamBody
}

type uploadFinish struct {
	ID string `path:"id" maxLength:"64"`
	// IfMatch replaces the file only if its ETag is still this (412
	// otherwise, with the chunks kept for another finish), as files-upload.
	IfMatch string `header:"If-Match" maxLength:"200" doc:"Replace only if the file's ETag is still this"`
	Body    struct {
		Path      string `json:"path,omitempty" maxLength:"4096"`
		Size      int64  `json:"size" minimum:"-1"`
		MTime     int64  `json:"mtime,omitempty"`
		Overwrite bool   `json:"overwrite,omitempty"`
	}
}

type contentInput struct {
	Path           string `query:"path" maxLength:"4096"`
	ExpectedFileID int64  `query:"expectedFileId" minimum:"1" doc:"Read only the selected file at this path"`
	ExpectedETag   string `query:"expectedEtag" maxLength:"512" doc:"Read only the selected version of the file"`
	Download       bool   `query:"download"`
	// Page asks for an HTML file as a page to show: served with
	// htmlpage's policy (an origin of its own, its script allowed, no
	// network) for Files' page frame, instead of the policy that runs
	// nothing.
	Page  bool   `query:"page" doc:"An HTML file as a sandboxed page (Files' page view)"`
	Range string `header:"Range"`
}

type zipInput struct {
	Paths []string `query:"path,explode" maxItems:"1000"`
	// IDs name them by id instead: a long selection's paths make an
	// address that proxies refuse.
	IDs  []int64 `query:"id,explode" maxItems:"1000"`
	Name string  `query:"name" maxLength:"200"`
}

type previewInput struct {
	Path        string `query:"path" maxLength:"4096"`
	W           int    `query:"w" minimum:"16" maximum:"4096" default:"256"`
	H           int    `query:"h" minimum:"16" maximum:"4096" default:"256"`
	IfNoneMatch string `header:"If-None-Match"`
}

type trashOutput struct {
	Body struct {
		Items []files.TrashItem `json:"items"`
	}
}

type versionsOutput struct {
	Body struct {
		Versions []files.Version `json:"versions"`
	}
}

// compareVersion reads a kept version and the current file (each at most
// versiondiff.MaxInput, refused past it before anything is compared) and
// compares them in the terms of the file's kind.
func (s *Server) compareVersion(ctx context.Context, u files.User, p string, vid int64) (versiondiff.Comparison, error) {
	n, _, vr, err := s.files.ReadVersion(ctx, u, p, vid)
	if err != nil {
		return versiondiff.Comparison{}, err
	}
	defer vr.Close()
	if !s.compare.Supported(n.Name, n.Mime) {
		return versiondiff.Comparison{}, versiondiff.ErrUnsupported
	}
	before, err := readCapped(vr, versiondiff.MaxInput)
	if err != nil {
		return versiondiff.Comparison{}, err
	}
	cr, _, err := s.files.Read(ctx, u, p, 0, -1)
	if err != nil {
		return versiondiff.Comparison{}, err
	}
	defer cr.Close()
	after, err := readCapped(cr, versiondiff.MaxInput)
	if err != nil {
		return versiondiff.Comparison{}, err
	}
	return s.compare.Compare(ctx, n.Name, n.Mime, before, after)
}

// readCapped reads r whole, or refuses it as too large past max bytes.
func readCapped(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, versiondiff.ErrTooLarge
	}
	return b, nil
}

type versionPath struct {
	VID  int64  `path:"vid"`
	Path string `query:"path" maxLength:"4096"`
}

type versionLabel struct {
	VID  int64 `path:"vid"`
	Body struct {
		Path  string `json:"path" maxLength:"4096"`
		Label string `json:"label" maxLength:"100"`
	}
}

type versionRestore struct {
	VID  int64 `path:"vid"`
	Body struct {
		Path string `json:"path" maxLength:"4096"`
	}
}

type favouriteInput struct {
	Body struct {
		Path string `json:"path" maxLength:"4096"`
		On   bool   `json:"on"`
	}
}

type tagsOutput struct {
	Body struct {
		Tags []files.Tag `json:"tags"`
	}
}

type tagOutput struct{ Body files.Tag }

type tagCreate struct {
	Body struct {
		Name string `json:"name" maxLength:"64"`
	}
}

type tagSet struct {
	Body struct {
		Path string `json:"path" maxLength:"4096"`
		Tag  string `json:"tag" maxLength:"64"`
		On   bool   `json:"on"`
	}
}

type commentsOutput struct {
	Body struct {
		Comments []files.Comment `json:"comments"`
	}
}

type commentOutput struct{ Body files.Comment }

type commentAdd struct {
	Body struct {
		Path string `json:"path" maxLength:"4096"`
		Body string `json:"body" maxLength:"10000"`
	}
}

type commentEdit struct {
	ID   int64 `path:"id"`
	Body struct {
		Path string `json:"path" maxLength:"4096"`
		Body string `json:"body" maxLength:"10000"`
	}
}

type commentDelete struct {
	ID   int64  `path:"id"`
	Path string `query:"path" maxLength:"4096"`
}

type searchFilesInput struct {
	Q      string `query:"q" maxLength:"200"`
	Limit  int32  `query:"limit" minimum:"1" maximum:"200" default:"50"`
	Cursor string `query:"cursor" maxLength:"200" doc:"The next page: the answer's next, as it was"`
}

// searchFilesOutput is a page of a search by name; next (absent on the
// last page) asks for the page after it.
type searchFilesOutput struct {
	Body struct {
		Items []FileItem `json:"items"`
		Next  string     `json:"next,omitempty"`
	}
}

type activityInput struct {
	Before int64  `query:"before" minimum:"0"`
	Path   string `query:"path" maxLength:"4096" doc:"Only this file's activity"`
	Limit  int32  `query:"limit" minimum:"1" maximum:"200" default:"50"`
}

type activityOutput struct {
	Body struct {
		Items []files.Activity `json:"items"`
	}
}

// unixTime is t seconds since 1970, or zero for 0.
func unixTime(t int64) time.Time {
	if t <= 0 {
		return time.Time{}
	}
	return time.Unix(t, 0)
}

// writeOpts are the options of a web upload.
func writeOpts(mtime int64, overwrite bool) files.WriteOptions {
	o := files.WriteOptions{MTime: unixTime(mtime)}
	if !overwrite {
		o.IfNoneMatch = "*"
	}
	return o
}

// existsOnRefusal turns "write only if nothing is there" failing into the
// refusal the web app asks about (keep both, replace, skip).
func existsOnRefusal(err error) error {
	if errors.Is(err, files.ErrPrecondition) {
		return files.ErrExists
	}
	return err
}

// dispositionOf is a content route's disposition: saved or shown.
func dispositionOf(download bool) string {
	if download {
		return "attachment"
	}
	return "inline"
}

// previewResponse answers a thumbnail: 304 when the browser holds this
// one (the URL holds no version, so it re-checks; a match costs no
// bytes). A marked thumbnail has no tag (""): it is never kept.
func previewResponse(data []byte, ctype, tag, ifNoneMatch, cacheControl string) *huma.StreamResponse {
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		if tag == "" {
			hctx.SetHeader("Cache-Control", "private, no-store")
		} else {
			hctx.SetHeader("ETag", tag)
			hctx.SetHeader("Cache-Control", cacheControl)
			if ifNoneMatch == tag {
				hctx.SetStatus(http.StatusNotModified)
				return
			}
		}
		hctx.SetHeader("Content-Type", ctype)
		hctx.SetHeader("Content-Length", strconv.Itoa(len(data)))
		hctx.SetStatus(http.StatusOK)
		_, _ = hctx.BodyWriter().Write(data)
	}}
}

// contentDisposition is ContentDisposition, by its name inside this package.
func contentDisposition(kind, name string) string { return ContentDisposition(kind, name) }

// ContentDisposition names a download for every browser: an ASCII
// fallback and the real name encoded (RFC 6266, RFC 5987). Exported for
// the other door that hands out file bytes (internal/webdav).
func ContentDisposition(kind, name string) string {
	ascii := strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			return '_'
		}
		return r
	}, name)
	return fmt.Sprintf(`%s; filename="%s"; filename*=UTF-8''%s`, kind, ascii, url.PathEscape(name))
}

// parseRange reads one "bytes=a-b" range of a file of size; ok false means
// serve the whole file (no range, or several), err means unsatisfiable.
func parseRange(h string, size int64) (start, length int64, ok bool, err error) {
	if h == "" || !strings.HasPrefix(h, "bytes=") || strings.Contains(h, ",") {
		return 0, size, false, nil
	}
	a, b, found := strings.Cut(strings.TrimPrefix(h, "bytes="), "-")
	if !found {
		return 0, size, false, nil
	}
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	switch {
	case a == "" && b != "":
		// The last b bytes.
		n, perr := strconv.ParseInt(b, 10, 64)
		if perr != nil || n <= 0 || size == 0 {
			return 0, 0, false, errRange
		}
		if n > size {
			n = size
		}
		return size - n, n, true, nil
	case a != "":
		s0, perr := strconv.ParseInt(a, 10, 64)
		if perr != nil || s0 < 0 || s0 >= size {
			return 0, 0, false, errRange
		}
		end := size - 1
		if b != "" {
			e, perr := strconv.ParseInt(b, 10, 64)
			if perr != nil || e < s0 {
				return 0, 0, false, errRange
			}
			if e < end {
				end = e
			}
		}
		return s0, end - s0 + 1, true, nil
	}
	return 0, size, false, nil
}

// fileCache is the Cache-Control of a file's bytes: someone's, so never
// in a shared cache. A file being saved, or fetched in ranges (a resumed
// download, a player seeking), is also not to be compressed on the way:
// compressed by the proxy, a text file loses its Content-Length (no size
// or time left in the browser) and its ranges. Caddy's encode leaves a
// no-transform answer alone (docs/performance.md, "Transfer speed").
func fileCache(saved, ranged bool) string {
	if saved || ranged {
		return "private, no-cache, no-transform"
	}
	return "private, no-cache"
}

// bytesAsked is how a file's bytes were asked for.
type bytesAsked struct {
	expectedFileID int64
	expectedETag   string
	// rng is the request's Range header.
	rng string
	// download: to be saved, not shown.
	download bool
	// page: an HTML file as a sandboxed page (Files' page view).
	page bool
	// mime, when set, is the type to answer with instead of the file's
	// own (an audiobook's .m4b is audio/mp4 whatever the storage says).
	mime string
}

// Check both the initial lookup and the node returned with the opened
// bytes. A file can move or change while its content is being requested.
func (in bytesAsked) checkSelection(n files.Node) error {
	if in.expectedFileID != 0 && n.ID != in.expectedFileID {
		return files.ErrNotFound
	}
	if in.expectedETag != "" && n.ETag != in.expectedETag {
		return files.ErrPrecondition
	}
	return nil
}

type fileRange struct {
	start, length int64
	partial       bool
}

// A PDF can be edited and undone again between two opens. Choose even
// suffix ranges from the version being opened. A second lookup could
// describe an entirely different file length by the time it returned.
func (s *Server) openFileBytes(ctx context.Context, u files.User, p string, in bytesAsked) (io.ReadCloser, files.Node, fileRange, error) {
	var part fileRange
	r, n, err := s.files.ReadHeld(ctx, u, p, func(n files.Node) (int64, int64, error) {
		if err := in.checkSelection(n); err != nil {
			return 0, 0, err
		}
		var err error
		part.start, part.length, part.partial, err = parseRange(in.rng, n.Size)
		return part.start, part.length, err
	})
	return r, n, part, err
}

// fileBytes answers with a file's bytes: the whole file, or the one
// range asked for (a resumed download, a player seeking). Files'
// content route and the reader's audiobook stream both end here, so
// both read through internal/files as the person, record the read, and
// answer ranges alike.
func (s *Server) fileBytes(ctx context.Context, u files.User, p string, in bytesAsked) (*huma.StreamResponse, error) {
	r, n, part, err := s.openFileBytes(ctx, u, p, in)
	if err != nil {
		return nil, err
	}
	return s.sendBytes(ctx, u, r, n, part, in), nil
}

// sendBytes answers with r, the part of n that was asked for, and records
// the read.
func (s *Server) sendBytes(ctx context.Context, u files.User, r io.ReadCloser, n files.Node, part fileRange, in bytesAsked) *huma.StreamResponse {
	start, length, partial := part.start, part.length, part.partial
	action := readaudit.Opened
	if in.download {
		action = readaudit.Downloaded
	}
	s.reads.File(ctx, u.ID, n.ID, n.Name, action)
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		defer r.Close()
		kind := "inline"
		if in.download {
			kind = "attachment"
		}
		hctx.SetHeader("Content-Type", cmp.Or(in.mime, n.Mime))
		hctx.SetHeader("Content-Disposition", contentDisposition(kind, n.Name))
		hctx.SetHeader("Content-Length", strconv.FormatInt(length, 10))
		hctx.SetHeader("Accept-Ranges", "bytes")
		hctx.SetHeader("ETag", `"`+n.ETag+`"`)
		hctx.SetHeader("Last-Modified", n.MTime.UTC().Format(http.TimeFormat))
		// The file is someone's: never in a shared cache; and never
		// run as a page of this site.
		hctx.SetHeader("Cache-Control", fileCache(in.download, in.rng != ""))
		hctx.SetHeader("Content-Security-Policy", "default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'; sandbox")
		if in.page && !in.download && htmlpage.Is(n.Name) {
			for k, v := range htmlpage.Headers {
				hctx.SetHeader(k, v)
			}
		}
		if partial {
			hctx.SetHeader("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, start+length-1, n.Size))
			hctx.SetStatus(http.StatusPartialContent)
		} else {
			hctx.SetStatus(http.StatusOK)
		}
		// Never more or fewer bytes than said: a file changed under the
		// read anyway ends the connection, which the client sees as an
		// error, rather than leaving it waiting.
		if k, _ := io.CopyN(hctx.BodyWriter(), r, length); k < length {
			panic(http.ErrAbortHandler)
		}
	}}
}

var errRange = fault.New(http.StatusRequestedRangeNotSatisfiable, "range", "Range not satisfiable")

func (s *Server) registerFiles() {
	tags := []string{"Files"}
	reg := func(op huma.Operation) huma.Operation { op.Tags = tags; return op }

	register(s, reg(huma.Operation{OperationID: "files-list", Method: http.MethodGet, Path: "/files/list", Summary: "A folder and what is in it",
		Description: "The answer's ETag validates the folder and its children (not the quota, which changes with any write); " +
			"send it back as If-None-Match to be answered 304 with no body while it holds.",
		Responses: map[string]*huma.Response{
			"304": {Description: "Not modified: the If-None-Match still holds"},
			// Huma adds the error answer itself only to operations with one
			// declared answer; this one has two, so it is named here.
			"default": {Description: "Error", Content: map[string]*huma.MediaType{
				"application/problem+json": {Schema: &huma.Schema{Ref: "#/components/schemas/ApiError"}}}},
		}}), Device,
		func(ctx context.Context, in *listInput) (*listOutput, error) {
			u := fuser(principal(ctx))
			dir, children, err := s.files.List(ctx, u, in.Path)
			if err != nil {
				return nil, err
			}
			all, err := s.items(ctx, u, append([]files.Node{dir}, children...))
			if err != nil {
				return nil, err
			}
			q, err := s.files.QuotaOf(ctx, u)
			if err != nil {
				return nil, err
			}
			if dir.Crypt != nil && dir.Crypt.Mode == files.CryptE2EE {
				// Sealed bytes to the server: no previews in here.
				for i := range all {
					all[i].Preview = false
				}
			}
			tag, err := listValidator(all[0], all[1:])
			if err != nil {
				return nil, err
			}
			body := &listOutputBody{Folder: all[0], Children: all[1:], Quota: q}
			if in.Links && s.links != nil && !u.Guest {
				// Never a 304 then: the downloads are not in the ETag.
				if body.Links, err = s.links.Unfinished(ctx, u); err != nil {
					return nil, err
				}
				return &listOutput{Status: http.StatusOK, ETag: tag, Body: body}, nil
			}
			if in.IfNoneMatch == tag {
				return &listOutput{Status: http.StatusNotModified, ETag: tag}, nil
			}
			return &listOutput{Status: http.StatusOK, ETag: tag, Body: body}, nil
		})

	register(s, reg(huma.Operation{OperationID: "files-stat", Method: http.MethodGet, Path: "/files/stat", Summary: "One file or folder"}), Device,
		func(ctx context.Context, in *pathQuery) (*itemOutput, error) {
			u := fuser(principal(ctx))
			n, err := s.files.Stat(ctx, u, in.Path)
			if err != nil {
				return nil, err
			}
			it, err := s.item(ctx, u, n)
			return &itemOutput{Body: it}, err
		})

	// An entry by its id, at the place it has in this person's tree (a
	// share sits at the recipient's own path). The internal link of a
	// file's details (/files/id/<id>) resolves through it, so one link
	// works for everyone who can reach the file, and anyone else gets the
	// same not-found as for an id that never existed (files.PathOfID).
	register(s, reg(huma.Operation{OperationID: "files-by-id", Method: http.MethodGet, Path: "/files/by-id/{id}", Summary: "One file or folder by its id"}), Device,
		func(ctx context.Context, in *idPath) (*itemOutput, error) {
			u := fuser(principal(ctx))
			p, _, err := s.files.PathOfID(ctx, u, in.ID)
			if errors.Is(err, files.ErrNotFound) {
				// A reader of a library under content approval is shown the
				// approved version, and nothing else of the file.
				f, err := s.spaces.Approved(ctx, spaceActor(principal(ctx)), in.ID)
				return &itemOutput{Body: FileItem{Node: f.Node, Tags: []files.Tag{}, Preview: s.files.HasPreview(f.Node), Approved: true}}, err
			}
			if err != nil {
				return nil, err
			}
			n, err := s.files.Stat(ctx, u, p)
			if err != nil {
				return nil, err
			}
			// A move may have put another file at p since PathOfID.
			if n.ID != in.ID {
				return nil, files.ErrNotFound
			}
			it, err := s.item(ctx, u, n)
			if n.Perm.Has(files.PermUpdate) && s.files.Changeable(ctx, u, n) != nil {
				// Checked out by someone else, or to be checked out first:
				// the editors open it to read.
				it.Perm &^= files.PermUpdate
			}
			return &itemOutput{Body: it}, err
		})

	register(s, reg(huma.Operation{OperationID: "files-mkdir", Method: http.MethodPost, Path: "/files/folder", Summary: "Make a folder", DefaultStatus: 201}), Device,
		func(ctx context.Context, in *mkdirBody) (*itemOutput, error) {
			u := fuser(principal(ctx))
			d, err := s.files.MkdirPerson(ctx, u, in.Body.Path, in.Body.E2EE)
			if err != nil {
				return nil, err
			}
			it, err := s.item(ctx, u, d.Node)
			return &itemOutput{Body: it}, err
		})

	for _, kind := range []string{"move", "copy"} {
		copying := kind == "copy"
		register(s, reg(huma.Operation{OperationID: "files-" + kind, Method: http.MethodPost, Path: "/files/" + kind,
			Summary: map[bool]string{false: "Move or rename", true: "Copy"}[copying]}), Device,
			func(ctx context.Context, in *transferInput) (*itemOutput, error) {
				u := fuser(principal(ctx))
				var n files.Node
				var err error
				if copying {
					n, _, err = s.files.Copy(ctx, u, in.Body.From, in.Body.To, in.Body.Overwrite, nil)
				} else {
					n, _, err = s.files.Move(ctx, u, in.Body.From, in.Body.To, in.Body.Overwrite, nil)
				}
				if err != nil {
					return nil, err
				}
				it, err := s.item(ctx, u, n)
				return &itemOutput{Body: it}, err
			})
	}

	register(s, reg(huma.Operation{OperationID: "files-delete", Method: http.MethodDelete, Path: "/files", Summary: "Delete (to the trash)"}), Device,
		func(ctx context.Context, in *pathQuery) (*deletedOutput, error) {
			gone, err := s.files.DeleteEntry(ctx, fuser(principal(ctx)), in.Path, files.DeleteOptions{})
			if err != nil {
				return nil, err
			}
			if gone.Unlisted {
				return &deletedOutput{Status: http.StatusOK, Body: &deletedOutputBody{Unlisted: true}}, nil
			}
			return &deletedOutput{Status: http.StatusNoContent}, nil
		})

	register(s, reg(huma.Operation{OperationID: "files-download", Method: http.MethodGet, Path: "/files/content",
		Summary:   "A file's content (Range supported)",
		Responses: map[string]*huma.Response{"200": {Description: "The file", Content: map[string]*huma.MediaType{"application/octet-stream": {}}}}}), Device,
		func(ctx context.Context, in *contentInput) (*huma.StreamResponse, error) {
			u := fuser(principal(ctx))
			if key, inner, ok := files.SpacePlace(in.Path); ok {
				f, err := s.spaces.ApprovedAt(ctx, spaceActor(principal(ctx)), key, inner)
				if err == nil {
					return s.approvedBytes(ctx, u, f, in)
				}
				if !errors.Is(err, files.ErrNotFound) {
					return nil, err
				}
			}
			n, err := s.files.Stat(ctx, u, in.Path)
			if err != nil {
				return nil, err
			}
			asked := bytesAsked{rng: in.Range, download: in.Download, page: in.Page,
				expectedFileID: in.ExpectedFileID, expectedETag: etag.Bare(in.ExpectedETag)}
			if err := asked.checkSelection(n); err != nil {
				return nil, err
			}
			if n.IsDir {
				return nil, files.ErrIsDir
			}
			// The organisation's audit of reads (O6): shown in the browser
			// is opened, saved is downloaded.
			action := readaudit.Opened
			if in.Download {
				action = readaudit.Downloaded
			}
			// Under a policy that marks views, a file the person may not
			// change is handed out marked, whole (watermark.go).
			if m := markOfViewer(principal(ctx), n, time.Now()); m != nil {
				c, ok, err := s.marked(ctx, n, m, "file", n.Mime, s.sealedIn(ctx, u, in.Path), func() (io.ReadCloser, error) {
					return s.files.ReadSelected(ctx, u, n)
				})
				if err != nil {
					return nil, err
				}
				if ok {
					s.reads.File(ctx, u.ID, n.ID, n.Name, action)
					return serveMarked(c, dispositionOf(in.Download), markedName(n.Name, n.Mime, c.Type)), nil
				}
			}
			return s.fileBytes(ctx, u, in.Path, asked)
		})

	register(s, reg(huma.Operation{OperationID: "files-upload", Method: http.MethodPut, Path: "/files/content",
		Summary: "Upload a whole file in one request (small files; large ones go in chunks)"}), Device,
		func(ctx context.Context, in *putInput) (*itemOutput, error) {
			u := fuser(principal(ctx))
			opts := writeOpts(in.MTime, in.Overwrite)
			opts.IfMatch = in.IfMatch
			opts.EntryID = in.ExpectedFileID
			n, _, err := s.files.Write(ctx, u, in.Path, in.body, in.size, opts)
			if err != nil {
				// A failed If-Match is the editor's conflict, not "a file
				// of that name exists": it stays 412.
				if in.IfMatch != "" {
					return nil, err
				}
				return nil, existsOnRefusal(err)
			}
			it, err := s.item(ctx, u, n)
			return &itemOutput{Body: it}, err
		})

	register(s, reg(huma.Operation{OperationID: "uploads-start", Method: http.MethodPost, Path: "/files/uploads", Summary: "Start a chunked upload", DefaultStatus: 201}), Device,
		func(ctx context.Context, in *uploadStart) (*uploadOutput, error) {
			start := s.files.StartUpload
			if in.InPlace {
				start = s.files.StartUploadInPlace
			}
			up, err := start(ctx, fuser(principal(ctx)), in.Body.ID, in.Body.Path, in.Body.Size)
			return &uploadOutput{Body: up}, err
		})

	register(s, reg(huma.Operation{OperationID: "uploads-status", Method: http.MethodGet, Path: "/files/uploads/{id}", Summary: "Which chunks of an upload arrived"}), Device,
		func(ctx context.Context, in *uploadID) (*uploadOutput, error) {
			up, err := s.files.UploadStatus(ctx, fuser(principal(ctx)), in.ID)
			return &uploadOutput{Body: up}, err
		})

	register(s, reg(huma.Operation{OperationID: "uploads-chunk", Method: http.MethodPut, Path: "/files/uploads/{id}/{n}", Summary: "Send chunk n"}), Device,
		func(ctx context.Context, in *chunkInput) (*empty, error) {
			if in.Offset >= 0 {
				return &empty{}, s.files.PutPart(ctx, fuser(principal(ctx)), in.ID, in.N, in.Offset, in.body, in.size)
			}
			return &empty{}, s.files.PutChunk(ctx, fuser(principal(ctx)), in.ID, in.N, in.body, in.size)
		})

	register(s, reg(huma.Operation{OperationID: "uploads-finish", Method: http.MethodPost, Path: "/files/uploads/{id}/finish", Summary: "Join the chunks into the file"}), Device,
		func(ctx context.Context, in *uploadFinish) (*itemOutput, error) {
			u := fuser(principal(ctx))
			opts := writeOpts(in.Body.MTime, in.Body.Overwrite)
			opts.IfMatch = in.IfMatch
			n, _, err := s.files.FinishUpload(ctx, u, in.ID, in.Body.Path, in.Body.Size, opts)
			if err != nil {
				// A failed If-Match is a conflict with a change made
				// elsewhere, not "a file of that name exists": it stays 412.
				if in.IfMatch != "" {
					return nil, err
				}
				return nil, existsOnRefusal(err)
			}
			it, err := s.item(ctx, u, n)
			return &itemOutput{Body: it}, err
		})

	register(s, reg(huma.Operation{OperationID: "uploads-abort", Method: http.MethodDelete, Path: "/files/uploads/{id}", Summary: "Drop an upload"}), Device,
		func(ctx context.Context, in *uploadID) (*empty, error) {
			return &empty{}, s.files.AbortUpload(ctx, fuser(principal(ctx)), in.ID)
		})

	register(s, reg(huma.Operation{OperationID: "files-zip", Method: http.MethodGet, Path: "/files/zip", Summary: "Files and folders as one zip, streamed",
		Responses: map[string]*huma.Response{"200": {Description: "A zip archive", Content: map[string]*huma.MediaType{"application/zip": {}}}}}), Device,
		func(ctx context.Context, in *zipInput) (*huma.StreamResponse, error) {
			u := fuser(principal(ctx))
			paths := in.Paths
			for _, id := range in.IDs {
				p, _, err := s.files.PathOfID(ctx, u, id)
				if err != nil {
					return nil, err
				}
				paths = append(paths, p)
			}
			if len(paths) == 0 {
				return nil, fault.Invalid("no_paths", "Nothing to download")
			}
			// Check every path before the first byte, so a bad one is an
			// error and not a broken archive.
			for _, p := range paths {
				n, err := s.files.Stat(ctx, u, p)
				if err != nil {
					return nil, err
				}
				// A folder in a zip is read whole: the audit names it.
				s.reads.File(ctx, u.ID, n.ID, n.Name, readaudit.Downloaded)
			}
			name := strings.TrimSpace(in.Name)
			if name == "" {
				name = "download"
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", "application/zip")
				hctx.SetHeader("Content-Disposition", contentDisposition("attachment", name+".zip"))
				hctx.SetStatus(http.StatusOK)
				// Under a policy that marks views, the entries the person
				// may not change are marked (watermark.go).
				mark := s.zipMarker(viewerMark(principal(ctx), time.Now()), true)
				if err := s.files.Zip(hctx.Context(), u, paths, hctx.BodyWriter(), mark); err != nil {
					s.log.WarnContext(hctx.Context(), "zip stopped", "err", err)
					// The archive has no end, so the download must not look done.
					panic(http.ErrAbortHandler)
				}
			}}, nil
		})

	register(s, reg(huma.Operation{OperationID: "files-preview", Method: http.MethodGet, Path: "/files/preview", Summary: "A thumbnail (JPEG or PNG)",
		Responses: map[string]*huma.Response{"200": {Description: "The thumbnail", Content: map[string]*huma.MediaType{"image/jpeg": {}, "image/png": {}}}}}), Device,
		func(ctx context.Context, in *previewInput) (*huma.StreamResponse, error) {
			u := fuser(principal(ctx))
			if key, inner, ok := files.SpacePlace(in.Path); ok {
				f, err := s.spaces.ApprovedAt(ctx, spaceActor(principal(ctx)), key, inner)
				if err == nil {
					return s.approvedPreview(ctx, f, in)
				}
				if !errors.Is(err, files.ErrNotFound) {
					return nil, err
				}
			}
			data, ctype, etag, err := s.files.Preview(ctx, u, in.Path, in.W, in.H)
			if errors.Is(err, files.ErrNoPreview) {
				return nil, fault.New(404, "no_preview", "No preview")
			}
			if err != nil {
				return nil, err
			}
			tag := `"` + etag + "-" + strconv.Itoa(files.PreviewSize(in.W)) + `"`
			if viewsMarked(principal(ctx)) {
				n, err := s.files.Stat(ctx, u, in.Path)
				if err != nil {
					return nil, err
				}
				if m := markOfViewer(principal(ctx), n, time.Now()); m != nil {
					if data, err = s.markedPreview(ctx, n, m, data, ctype, etag, in.W, s.sealedIn(ctx, u, in.Path)); err != nil {
						return nil, err
					}
					// The mark carries the minute: never answered by an
					// earlier one.
					tag = ""
				}
			}
			return previewResponse(data, ctype, tag, in.IfNoneMatch, "private, no-cache"), nil
		})

	// ------------------------------------------------------------ trash --
	register(s, reg(huma.Operation{OperationID: "trash", Method: http.MethodGet, Path: "/trash", Summary: "Deleted items"}), Device,
		func(ctx context.Context, _ *empty) (*trashOutput, error) {
			list, err := s.files.Trash(ctx, fuser(principal(ctx)))
			out := &trashOutput{}
			out.Body.Items = list
			return out, err
		})
	register(s, reg(huma.Operation{OperationID: "trash-restore", Method: http.MethodPost, Path: "/trash/{id}/restore", Summary: "Put a deleted item back"}), Device,
		func(ctx context.Context, in *idPath) (*itemOutput, error) {
			u := fuser(principal(ctx))
			n, err := s.files.RestoreTrash(ctx, u, in.ID)
			if err != nil {
				return nil, s.webRefusal(ctx, u, err)
			}
			it, err := s.item(ctx, u, n)
			return &itemOutput{Body: it}, err
		})
	register(s, reg(huma.Operation{OperationID: "trash-delete", Method: http.MethodDelete, Path: "/trash/{id}", Summary: "Delete an item for good"}), Device,
		func(ctx context.Context, in *idPath) (*empty, error) {
			if in.ID <= 0 {
				return nil, files.ErrNotFound
			}
			return &empty{}, s.files.DeleteTrash(ctx, fuser(principal(ctx)), in.ID)
		})
	register(s, reg(huma.Operation{OperationID: "trash-empty", Method: http.MethodDelete, Path: "/trash", Summary: "Empty the trash"}), Device,
		func(ctx context.Context, _ *empty) (*empty, error) {
			return &empty{}, s.files.DeleteTrash(ctx, fuser(principal(ctx)), 0)
		})

	// --------------------------------------------------------- versions --
	register(s, reg(huma.Operation{OperationID: "versions", Method: http.MethodGet, Path: "/files/versions", Summary: "A file's kept versions"}), Device,
		func(ctx context.Context, in *pathQuery) (*versionsOutput, error) {
			list, err := s.files.Versions(ctx, fuser(principal(ctx)), in.Path)
			out := &versionsOutput{}
			out.Body.Versions = list
			return out, err
		})
	register(s, reg(huma.Operation{OperationID: "version-content", Method: http.MethodGet, Path: "/files/versions/{vid}/content", Summary: "Download a version",
		Responses: map[string]*huma.Response{"200": {Description: "The version", Content: map[string]*huma.MediaType{"application/octet-stream": {}}}}}), Device,
		func(ctx context.Context, in *versionPath) (*huma.StreamResponse, error) {
			u := fuser(principal(ctx))
			n, v, r, err := s.files.ReadVersion(ctx, u, in.Path, in.VID)
			if err != nil {
				return nil, err
			}
			// Marked and audited as the file itself is; the copy is kept
			// under the version, never under the file as it is now.
			old := n
			old.ETag = "version-" + strconv.FormatInt(v.ID, 10)
			c, ok, err := s.marked(ctx, old, markOfViewer(principal(ctx), n, time.Now()), "file", n.Mime, s.sealedIn(ctx, u, in.Path),
				func() (io.ReadCloser, error) { return r, nil })
			if err != nil || ok {
				r.Close()
			}
			if err != nil {
				return nil, err
			}
			s.reads.File(ctx, u.ID, n.ID, n.Name, readaudit.Downloaded)
			if ok {
				return serveMarked(c, "attachment", markedName(n.Name, n.Mime, c.Type)), nil
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				defer r.Close()
				hctx.SetHeader("Content-Type", n.Mime)
				hctx.SetHeader("Content-Disposition", contentDisposition("attachment", n.Name))
				hctx.SetHeader("Content-Length", strconv.FormatInt(v.Size, 10))
				hctx.SetHeader("Content-Security-Policy", "default-src 'none'; sandbox")
				hctx.SetStatus(http.StatusOK)
				_, _ = io.Copy(hctx.BodyWriter(), r)
			}}, nil
		})
	register(s, reg(huma.Operation{OperationID: "version-compare", Method: http.MethodGet, Path: "/files/versions/{vid}/compare", Summary: "What changed from a version to the current file"}), Device,
		func(ctx context.Context, in *versionPath) (*body[versiondiff.Comparison], error) {
			r, err := s.compareVersion(ctx, fuser(principal(ctx)), in.Path, in.VID)
			return &body[versiondiff.Comparison]{Body: r}, err
		})
	register(s, reg(huma.Operation{OperationID: "version-restore", Method: http.MethodPost, Path: "/files/versions/{vid}/restore", Summary: "Make a version current"}), Device,
		func(ctx context.Context, in *versionRestore) (*itemOutput, error) {
			u := fuser(principal(ctx))
			n, err := s.files.RestoreVersion(ctx, u, in.Body.Path, in.VID)
			if err != nil {
				return nil, err
			}
			it, err := s.item(ctx, u, n)
			return &itemOutput{Body: it}, err
		})
	register(s, reg(huma.Operation{OperationID: "version-label", Method: http.MethodPatch, Path: "/files/versions/{vid}", Summary: "Name a version (named ones are kept)"}), Device,
		func(ctx context.Context, in *versionLabel) (*empty, error) {
			return &empty{}, s.files.LabelVersion(ctx, fuser(principal(ctx)), in.Body.Path, in.VID, in.Body.Label)
		})

	// ------------------------------------------- favourites, tags, notes --
	register(s, reg(huma.Operation{OperationID: "favourite", Method: http.MethodPut, Path: "/files/favourite", Summary: "Mark or unmark a favourite"}), Device,
		func(ctx context.Context, in *favouriteInput) (*empty, error) {
			_, err := s.files.SetFavourite(ctx, fuser(principal(ctx)), in.Body.Path, in.Body.On)
			return &empty{}, err
		})
	register(s, reg(huma.Operation{OperationID: "favourites", Method: http.MethodGet, Path: "/files/favourites", Summary: "One's favourites"}), Device,
		func(ctx context.Context, _ *empty) (*itemsOutput, error) {
			u := fuser(principal(ctx))
			return s.itemsOut(ctx, u)(s.files.Favourites(ctx, u))
		})
	register(s, reg(huma.Operation{OperationID: "tags", Method: http.MethodGet, Path: "/tags", Summary: "The tags you made and those on files you can open"}), Device,
		func(ctx context.Context, _ *empty) (*tagsOutput, error) {
			list, err := s.files.Tags(ctx, fuser(principal(ctx)))
			out := &tagsOutput{}
			out.Body.Tags = list
			return out, err
		})
	register(s, reg(huma.Operation{OperationID: "tag-create", Method: http.MethodPost, Path: "/tags", Summary: "Make a tag", DefaultStatus: 201}), Member,
		func(ctx context.Context, in *tagCreate) (*tagOutput, error) {
			t, err := s.files.MakeTag(ctx, fuser(principal(ctx)), in.Body.Name)
			return &tagOutput{Body: t}, err
		})
	register(s, reg(huma.Operation{OperationID: "file-tag", Method: http.MethodPut, Path: "/files/tags", Summary: "Put a tag on a file or take it off"}), Device,
		func(ctx context.Context, in *tagSet) (*tagOutput, error) {
			t, err := s.files.SetTag(ctx, fuser(principal(ctx)), in.Body.Path, in.Body.Tag, in.Body.On)
			return &tagOutput{Body: t}, err
		})
	register(s, reg(huma.Operation{OperationID: "tag-files", Method: http.MethodGet, Path: "/tags/{id}/files", Summary: "Files with a tag"}), Device,
		func(ctx context.Context, in *idPath) (*itemsOutput, error) {
			u := fuser(principal(ctx))
			return s.itemsOut(ctx, u)(s.files.Tagged(ctx, u, in.ID))
		})
	register(s, reg(huma.Operation{OperationID: "comments", Method: http.MethodGet, Path: "/files/comments", Summary: "A file's comments"}), Device,
		func(ctx context.Context, in *pathQuery) (*commentsOutput, error) {
			list, err := s.files.Comments(ctx, fuser(principal(ctx)), in.Path)
			out := &commentsOutput{}
			out.Body.Comments = list
			return out, err
		})
	register(s, reg(huma.Operation{OperationID: "comment-add", Method: http.MethodPost, Path: "/files/comments", Summary: "Comment on a file", DefaultStatus: 201}), Device,
		func(ctx context.Context, in *commentAdd) (*commentOutput, error) {
			c, err := s.files.AddComment(ctx, fuser(principal(ctx)), in.Body.Path, in.Body.Body)
			return &commentOutput{Body: c}, err
		})
	register(s, reg(huma.Operation{OperationID: "comment-edit", Method: http.MethodPatch, Path: "/files/comments/{id}", Summary: "Change one's comment"}), Device,
		func(ctx context.Context, in *commentEdit) (*empty, error) {
			return &empty{}, s.files.EditComment(ctx, fuser(principal(ctx)), in.Body.Path, in.ID, in.Body.Body)
		})
	register(s, reg(huma.Operation{OperationID: "comment-delete", Method: http.MethodDelete, Path: "/files/comments/{id}", Summary: "Remove one's comment"}), Device,
		func(ctx context.Context, in *commentDelete) (*empty, error) {
			return &empty{}, s.files.DeleteComment(ctx, fuser(principal(ctx)), in.Path, in.ID)
		})

	// ----------------------------------------- recent, search, activity --
	register(s, reg(huma.Operation{OperationID: "files-recent", Method: http.MethodGet, Path: "/files/recent", Summary: "Recently changed files"}), Device,
		func(ctx context.Context, in *recentInput) (*itemsOutput, error) {
			u := fuser(principal(ctx))
			return s.itemsOut(ctx, u)(s.files.Recent(ctx, u, in.Limit))
		})
	register(s, reg(huma.Operation{OperationID: "files-search", Method: http.MethodGet, Path: "/files/search", Summary: "Find files and folders by name"}), Device,
		func(ctx context.Context, in *searchFilesInput) (*searchFilesOutput, error) {
			u := fuser(principal(ctx))
			var after *files.NameCursor
			if ok, err := searchpage.Decode(in.Cursor, &after); err != nil {
				return nil, err
			} else if ok && after == nil {
				return nil, searchpage.ErrCursor
			}
			nodes, next, err := s.files.SearchPage(ctx, u, in.Q, in.Limit, after)
			if err != nil {
				return nil, err
			}
			out := &searchFilesOutput{}
			if out.Body.Items, err = s.items(ctx, u, nodes); err != nil {
				return nil, err
			}
			if next != nil {
				out.Body.Next = searchpage.Encode(next)
			}
			return out, nil
		})
	register(s, reg(huma.Operation{OperationID: "activity", Method: http.MethodGet, Path: "/activity", Summary: "The activity feed, newest first"}), Device,
		func(ctx context.Context, in *activityInput) (*activityOutput, error) {
			u := fuser(principal(ctx))
			var fileID int64
			if in.Path != "" {
				n, err := s.files.Stat(ctx, u, in.Path)
				if err != nil {
					return nil, err
				}
				fileID = n.ID
			}
			list, err := s.files.Activities(ctx, u, in.Before, fileID, in.Limit)
			out := &activityOutput{}
			out.Body.Items = list
			return out, err
		})
}

// itemsOut turns a node list (and its error) into a list answer.
func (s *Server) itemsOut(ctx context.Context, u files.User) func([]files.Node, error) (*itemsOutput, error) {
	return func(nodes []files.Node, err error) (*itemsOutput, error) {
		if err != nil {
			return nil, err
		}
		list, err := s.items(ctx, u, nodes)
		out := &itemsOutput{}
		out.Body.Items = list
		return out, err
	}
}
