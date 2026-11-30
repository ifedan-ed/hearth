package copilot

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	filestool "hearth/internal/copilot/tools/files"
	"hearth/internal/db/store"
	"hearth/internal/extract"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/index"
	"hearth/internal/index/filesrc"
	"hearth/internal/llm"
)

// Attachments: files a person sends with a question. Every attachment is
// a file in Hearth, so there is one path for both ways in:
//   - picked from Files: the file is read where it is, as the person (no
//     download and upload in between);
//   - uploaded from the device: stored first in their "Copilot uploads"
//     folder (UploadFolder), an ordinary file with their quota, versions
//     and trash, then attached the same way.
//
// A file is read when attached, not when sent, so the person's send is
// not kept waiting by a long PDF: pictures are checked to make a preview
// (internal/files' previews, the largest size it makes, PictureSide),
// documents are read into text (internal/extract) and the text is kept
// with the attachment, so the chat always says what the model read even
// if the file changes later. Until sent, an attachment is a draft;
// unsent drafts go after a day (the files stay).
//
// Every read goes through internal/files as the person (AGENTS.md, "File
// bytes and the virus scan"); the virus scan only warns, so an attached
// file is read at once.
// Folders encrypted end to end are never read.

// UploadFolder is where uploads from the device are kept, in the person's
// own files.
const UploadFolder = "/Copilot uploads"

// Limits of what one question carries (C3, C4 of docs/copilot-v2.md):
const (
	// maxAttached files to one question.
	maxAttached = 10
	// PictureSide: pictures go to the model at most this many pixels on
	// their longest side (Hearth's largest preview, kept by Files; the
	// plan's 2 000 px rounded to the size Files makes and caches).
	PictureSide = 2048
	// maxPicturesSent: pictures of the branch sent again with each
	// question, the newest first; older ones are named in words.
	maxPicturesSent = 8
	// maxDocumentChars: a document read whole, at most about 150 000
	// words (the plan's "read whole" bound), counted in characters.
	maxDocumentChars = 900_000
	// documentShare of a model's context the documents of one question
	// may take (about 4 characters a token), so the question, the
	// history and the answer still fit.
	documentShare = 0.5
	// MaxUpload is the largest file uploaded from the device (the most
	// internal/extract reads).
	MaxUpload = extract.MaxInput
)

// ChatAttachment is a file attached to a question.
type ChatAttachment struct {
	ID int64 `json:"id"`
	// File is the file's id in Hearth.
	File int64  `json:"file"`
	Name string `json:"name"`
	Mime string `json:"mime"`
	Size int64  `json:"size"`
	// Kind: picture (sent as a picture to models that see them),
	// document (sent as its text) or book (too long to read whole: the
	// book tools read it a part at a time; books.go).
	Kind string `json:"kind" enum:"picture,document,book"`
	// Chars is a document's length in characters.
	Chars int `json:"chars,omitempty"`
	// Source is the number the chat cites it by, once sent (0 before).
	Source int `json:"source,omitempty"`
}

func attachmentView(a store.CopilotAttachment) ChatAttachment {
	v := ChatAttachment{ID: a.ID, File: a.FileID, Name: a.Name, Mime: a.Mime, Size: a.Size, Kind: a.Kind}
	if a.Kind == "document" {
		v.Chars = len([]rune(a.Body))
	}
	return v
}

// Refusals, each saying what the person can do.
var (
	errNotAttachable = fault.Invalid("not_attachable", "Only pictures and documents with text can be attached")
	errAttachFolder  = fault.Invalid("is_folder", "A folder cannot be attached")
	errAttachE2EE    = fault.New(403, "encrypted", "Files in folders encrypted end to end are never read by the Copilot")
	errNoAttachment  = fault.New(404, "not_found", "No such attachment waiting to be sent")
	errTooMany       = fault.Invalid("too_many_attachments", fmt.Sprintf("At most %d files go with one question", maxAttached))
)

// Attach reads a file of the person's (by its id in Hearth) for a
// question and keeps it as a draft attachment.
func (s *Service) Attach(ctx context.Context, p Person, fileID int64) (ChatAttachment, error) {
	r, err := s.readAttachment(ctx, p, fileID)
	if err != nil {
		return ChatAttachment{}, err
	}
	row, err := s.q.AddCopilotAttachment(ctx, store.AddCopilotAttachmentParams{UserID: p.ID, FileID: fileID, Name: r.Name, Mime: r.Mime,
		Size: r.Size, Etag: r.Etag, Kind: r.Kind, Body: r.Body})
	if err != nil {
		return ChatAttachment{}, err
	}
	return attachmentView(row), nil
}

// Upload stores a file from the person's device in their Copilot uploads
// folder (a free name there) and attaches it.
func (s *Service) Upload(ctx context.Context, p Person, name string, body io.Reader, size int64) (ChatAttachment, error) {
	if s.files == nil {
		return ChatAttachment{}, errNotAttachable
	}
	name = path.Base(strings.TrimSpace(name))
	if name == "" || name == "." || name == "/" {
		return ChatAttachment{}, fault.Invalid("bad_name", "The file needs a name")
	}
	if _, err := s.files.Mkdir(ctx, p.Files, UploadFolder); err != nil && !errors.Is(err, files.ErrExists) {
		return ChatAttachment{}, err
	}
	free, err := s.files.FreeName(ctx, p.Files, UploadFolder, name)
	if err != nil {
		return ChatAttachment{}, err
	}
	n, _, err := s.files.Write(ctx, p.Files, path.Join(UploadFolder, free), body, size, files.WriteOptions{IfNoneMatch: "*"})
	if err != nil {
		return ChatAttachment{}, err
	}
	return s.Attach(ctx, p, n.ID)
}

// Attachment is one of the person's attachments.
func (s *Service) Attachment(ctx context.Context, p Person, id int64) (ChatAttachment, error) {
	a, err := s.q.GetCopilotAttachment(ctx, store.GetCopilotAttachmentParams{ID: id, UserID: p.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ChatAttachment{}, errNoAttachment
	}
	if err != nil {
		return ChatAttachment{}, err
	}
	return attachmentView(a), nil
}

// AttachmentPreview is a small preview of an attached picture, for the
// chat to show beside the question (the composer's chips and the sent
// question's thumbnails). It is read as the person through Files, so a
// file since moved still shows and one since deleted is "not found".
// The screen knows an attachment by its id, not its file's path, which is
// why this is a route of its own rather than Files' preview by path.
func (s *Service) AttachmentPreview(ctx context.Context, p Person, id int64, side int) (data []byte, ctype, etag string, err error) {
	a, err := s.q.GetCopilotAttachment(ctx, store.GetCopilotAttachmentParams{ID: id, UserID: p.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", "", errNoAttachment
	}
	if err != nil {
		return nil, "", "", err
	}
	if a.Kind != "picture" {
		return nil, "", "", files.ErrNoPreview
	}
	nodes, err := s.files.ByIDs(ctx, p.Files, []int64{a.FileID})
	if err != nil {
		return nil, "", "", err
	}
	if len(nodes) == 0 {
		return nil, "", "", errNoAttachment
	}
	return s.files.Preview(ctx, p.Files, nodes[0].Path, side, side)
}

// ExpireDrafts removes the drafts attached more than a day ago and never
// sent (a timed job, internal/app); their files stay.
func (s *Service) ExpireDrafts(ctx context.Context) error { return s.q.ExpireCopilotDrafts(ctx) }

// Unattach drops a draft attachment (its file stays where it is).
func (s *Service) Unattach(ctx context.Context, p Person, id int64) error {
	n, err := s.q.DeleteCopilotDraft(ctx, store.DeleteCopilotDraftParams{ID: id, UserID: p.ID})
	if err == nil && n == 0 {
		return errNoAttachment
	}
	return err
}

// read is an attachment as read from its file.
type read struct {
	Name, Mime, Etag, Kind, Body string
	Size                         int64
}

// readAttachment reads a file for a question: a picture's preview is
// made (proving it can be sent), a document's text is read.
func (s *Service) readAttachment(ctx context.Context, p Person, fileID int64) (read, error) {
	if s.files == nil {
		return read{}, errNotAttachable
	}
	nodes, err := s.files.ByIDs(ctx, p.Files, []int64{fileID})
	if err != nil {
		return read{}, err
	}
	if len(nodes) == 0 {
		return read{}, files.ErrNotFound
	}
	n := nodes[0]
	if n.IsDir {
		return read{}, errAttachFolder
	}
	if c, err := s.files.CryptOf(ctx, p.Files, n.Path); err != nil {
		return read{}, err
	} else if c != nil && c.Mode == files.CryptE2EE {
		return read{}, errAttachE2EE
	}
	r := read{Name: n.Name, Mime: n.Mime, Etag: n.ETag, Size: n.Size}
	switch {
	case strings.HasPrefix(n.Mime, "image/") && s.files.HasPreview(n):
		r.Kind = "picture"
		_, _, _, err = s.files.Preview(ctx, p.Files, n.Path, PictureSide, PictureSide)
		if errors.Is(err, files.ErrNoPreview) {
			return read{}, fault.Invalid("unreadable", n.Name+" could not be read as a picture")
		}
	default:
		r.Kind, r.Body, err = s.readDocument(ctx, p, n)
	}
	return r, err
}

// documentText is a document's whole text, or the reason it has none.
func (s *Service) documentText(ctx context.Context, p Person, n files.Node) (string, error) {
	if n.Size > extract.MaxInput {
		return "", fault.Invalid("too_large", fmt.Sprintf("%s is too large to read (%s; up to %s)", n.Name, sizeText(n.Size), sizeText(extract.MaxInput)))
	}
	rc, n, err := s.files.Read(ctx, p.Files, n.Path, 0, -1)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, extract.MaxInput))
	if err != nil {
		return "", err
	}
	text, err := s.extract.Text(ctx, n.Name, n.Mime, data)
	if errors.Is(err, extract.ErrUnsupported) {
		return "", errNotAttachable
	}
	if err != nil {
		s.log.DebugContext(ctx, "copilot: attachment unreadable", "mime", n.Mime, "err", err)
		return "", fault.Invalid("unreadable", n.Name+" could not be read")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		if n.Mime == "application/pdf" {
			// A scan: its text is what the index's recognition read in
			// the background (step S2b), checked as the person.
			if text := s.recognised(ctx, p, n); text != "" {
				return text, nil
			}
			// Its recognition goes ahead of the backlog now: the person is
			// waiting for it.
			if s.index == nil {
				return "", fault.Invalid("no_text", n.Name+" is a scan whose text is not recognised yet")
			}
			if hurried, err := s.index.HurryOCR(ctx, filesrc.KindFile, strconv.FormatInt(n.ID, 10)); err == nil && hurried {
				return "", fault.Invalid("no_text", n.Name+" is a scan whose text is being recognised now; attach it again in a minute")
			}
			return "", fault.Invalid("no_text", n.Name+" is a scan whose text is not recognised yet")
		}
		return "", fault.Invalid("no_text", n.Name+" has no text")
	}
	if l := len([]rune(text)); l > maxDocumentChars {
		return "", fault.Invalid("too_long", fmt.Sprintf("%s is too long to read whole (%s characters; up to %s)", n.Name, thousands(l), thousands(maxDocumentChars)))
	}
	return text, nil
}

// recognised is a scan's text as the content index's text recognition
// read it ("" when it has not, or the index is off): the index's Read
// checks through Files that the person may read it now.
func (s *Service) recognised(ctx context.Context, p Person, n files.Node) string {
	if s.index == nil {
		return ""
	}
	_, parts, err := s.index.Read(ctx, index.Viewer{ID: p.ID, Files: p.Files}, filesrc.KindFile, strconv.FormatInt(n.ID, 10))
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, part := range parts {
		b.WriteString(part.Body)
		b.WriteString("\n\n")
	}
	return strings.TrimSpace(b.String())
}

// drafts are the attachments a send names, checked against the model: pictures only to a model that
// sees them, documents only as much as its context takes.
func (s *Service) drafts(ctx context.Context, p Person, ids []int64, model llm.ModelInfo) ([]store.CopilotAttachment, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > maxAttached {
		return nil, errTooMany
	}
	rows, err := s.q.ListCopilotDrafts(ctx, store.ListCopilotDraftsParams{UserID: p.ID, Ids: ids})
	if err != nil {
		return nil, err
	}
	if len(rows) != len(uniq(ids)) {
		return nil, errNoAttachment
	}
	chars := 0
	for _, a := range rows {
		if a.Kind == "picture" && !model.Vision {
			return nil, fault.Invalid("no_vision", model.Name+" does not see pictures: choose a model that does, or send without "+a.Name)
		}
		chars += len([]rune(a.Body))
	}
	if limit := documentLimit(model); chars > limit {
		return nil, fault.Invalid("too_long", fmt.Sprintf("The attached documents are too long for %s (%s characters; it reads up to about %s)", model.Name, thousands(chars), thousands(limit)))
	}
	return rows, nil
}

// documentLimit is how many characters of documents one question may
// carry to a model: the plan's bound, and a share of the model's context
// when the proxy names it.
func documentLimit(m llm.ModelInfo) int {
	limit := maxDocumentChars
	if m.Context > 0 {
		limit = min(limit, int(float64(m.Context)*4*documentShare))
	}
	return limit
}

// pictureURL is a file's picture as the model gets it: its preview, at
// most PictureSide pixels a side (Files makes and keeps it; the server
// never decodes the picture itself), as a data: address, never a Hearth
// address. Read as the person, so a file they can no longer open is not
// sent.
func (s *Service) pictureURL(ctx context.Context, p Person, fileID int64) (string, error) {
	nodes, err := s.files.ByIDs(ctx, p.Files, []int64{fileID})
	if err != nil {
		return "", err
	}
	if len(nodes) == 0 {
		return "", files.ErrNotFound
	}
	data, ctype, _, err := s.files.Preview(ctx, p.Files, nodes[0].Path, PictureSide, PictureSide)
	if err != nil {
		return "", err
	}
	return "data:" + ctype + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

// citeAttached numbers the files sent with a question as the chat's
// sources (the same numbers the file tools give them), so the model cites
// them and the person can open them.
func (s *Service) citeAttached(ctx context.Context, p Person, cites *citations, atts []store.CopilotAttachment) error {
	if len(atts) == 0 {
		return nil
	}
	ids := make([]int64, len(atts))
	for i, a := range atts {
		ids[i] = a.FileID
	}
	nodes, err := s.files.ByIDs(ctx, p.Files, ids)
	if err != nil {
		return err
	}
	where := map[int64]string{}
	for _, n := range nodes {
		where[n.ID] = n.Path
	}
	for _, a := range atts {
		if _, err := cites.Number(ctx, "file", idStr(a.FileID), a.Name, filestool.Link(where[a.FileID]), "attached"); err != nil {
			return err
		}
	}
	return nil
}

func uniq(ids []int64) map[int64]bool {
	m := make(map[int64]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

func sizeText(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.0f MB", float64(n)/(1<<20))
	default:
		return fmt.Sprintf("%d KB", max(1, n>>10))
	}
}

// thousands writes 152340 as "152 340", as the rest of Hearth's text does.
func thousands(n int) string {
	s := strconv.Itoa(n)
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	return b.String()
}
