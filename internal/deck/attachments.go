package deck

import (
	"context"
	"errors"
	"io"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// Attachments are files from Hearth Files on a card. Attaching keeps the
// file where it is (no copy, no download and upload): the card holds its
// id and who attached it, and a board member opens it as that person
// could, for as long as that person still can. Uploading from the device
// puts the file in the uploader's Files (/Deck/<board>/) and attaches it.

// uploadsRoot is the folder in each person's Files that holds what they
// upload to cards.
const uploadsRoot = "/Deck"

// Attachment is one file on a card.
type Attachment struct {
	ID        int64     `json:"id"`
	CardID    int64     `json:"cardId"`
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	Mime      string    `json:"mime"`
	AddedBy   Person    `json:"addedBy"`
	CreatedAt time.Time `json:"createdAt"`
	// Gone: the person who attached it can no longer read the file
	// (deleted, moved out of reach, unshared).
	Gone bool `json:"gone"`
	// Only when you can open the same file in your own Files. The id
	// follows moves. A replacement at Path is not this attachment.
	FileID int64  `json:"fileId,omitempty"`
	Path   string `json:"path,omitempty"`
}

var errFolder = fault.Invalid("folder", "Attach files, not folders")

// Attachments lists a card's files, each marked gone when it can no
// longer be read.
func (s *Service) Attachments(ctx context.Context, a Actor, g Grant, cardID int64) ([]Attachment, error) {
	rows, err := s.q.DeckAttachments(ctx, cardID)
	if err != nil {
		return nil, err
	}
	// Look up a batch per person, including the viewer only once. A
	// board grant alone gives no path or id in anyone else's Files.
	ids := make(map[int64][]int64)
	for _, r := range rows {
		ids[a.ID] = append(ids[a.ID], r.FileID)
		if r.AddedBy != a.ID {
			ids[r.AddedBy] = append(ids[r.AddedBy], r.FileID)
		}
	}
	visible := make(map[int64]map[int64]files.Node, len(ids))
	for userID, group := range ids {
		u := a.files()
		if userID != a.ID {
			u, err = s.userFiles(ctx, userID)
			if err != nil {
				return nil, err
			}
		}
		nodes, err := s.files.ByIDs(ctx, u, group)
		if err != nil {
			return nil, err
		}
		visible[userID] = make(map[int64]files.Node, len(nodes))
		for _, n := range nodes {
			if !n.IsDir && n.Perm.Has(files.PermRead) {
				visible[userID][n.ID] = n
			}
		}
	}
	out := make([]Attachment, 0, len(rows))
	for _, r := range rows {
		at := Attachment{ID: r.ID, CardID: r.CardID, Name: r.Name, Size: r.Size, Mime: r.Mime, AddedBy: Person{ID: r.AddedBy, Name: r.AddedByName}, CreatedAt: r.CreatedAt}
		if n, ok := visible[r.AddedBy][r.FileID]; ok {
			at.Name, at.Size, at.Mime = n.Name, n.Size, n.Mime
			if mine, ok := visible[a.ID][r.FileID]; ok {
				at.FileID, at.Path = mine.ID, mine.Path
			}
		} else {
			at.Gone = true
		}
		out = append(out, at)
	}
	return out, nil
}

// userFiles is a person as the files system knows them.
func (s *Service) userFiles(ctx context.Context, id int64) (files.User, error) {
	r, err := s.q.GetUser(ctx, id)
	if err != nil {
		return files.User{}, err
	}
	return files.User{ID: r.ID, Username: r.Username, Guest: r.Kind == "guest"}, nil
}

// Attach puts a file of the person's Files on a card.
func (s *Service) Attach(ctx context.Context, a Actor, g Grant, cardID int64, filePath string, expectedFileID int64) (Attachment, error) {
	n, err := s.files.Stat(ctx, a.files(), filePath)
	if err != nil {
		return Attachment{}, err
	}
	if expectedFileID != 0 && n.ID != expectedFileID {
		return Attachment{}, fault.Conflict("deck_file_changed", "The selected file changed. Choose it again.")
	}
	if !n.Perm.Has(files.PermRead) {
		return Attachment{}, files.ErrForbidden
	}
	if n.IsDir {
		return Attachment{}, errFolder
	}
	return s.attachNode(ctx, a, g, cardID, n)
}

// attachNode puts a file on a card. A picture on a card with no cover
// becomes its cover, as on Trello's boards: the first picture is
// usually what the card is about, and the cover can be changed or taken
// off in the card's attachments.
func (s *Service) attachNode(ctx context.Context, a Actor, g Grant, cardID int64, n files.Node) (Attachment, error) {
	var id int64
	err := s.tx(ctx, func(q *store.Queries) error {
		var err error
		if id, err = q.CreateDeckAttachment(ctx, store.CreateDeckAttachmentParams{CardID: cardID, FileID: n.ID, AddedBy: a.ID, Name: n.Name, Size: n.Size, Mime: n.Mime}); err != nil {
			return err
		}
		if isPicture(n.Mime) {
			if _, err := q.SetDeckCardCoverIfNone(ctx, store.SetDeckCardCoverIfNoneParams{ID: cardID, CoverID: id}); err != nil {
				return err
			}
		}
		if err := q.BumpDeckCard(ctx, cardID); err != nil {
			return err
		}
		return s.record(ctx, q, g.Board, cardID, a, "attachment_added", map[string]any{"name": n.Name})
	})
	if err != nil {
		return Attachment{}, err
	}
	s.cardChanged(ctx, a, g, cardID)
	return Attachment{ID: id, CardID: cardID, Name: n.Name, Size: n.Size, Mime: n.Mime, AddedBy: Person{ID: a.ID, Name: a.Name}, CreatedAt: s.now(), FileID: n.ID, Path: n.Path}, nil
}

// cardChanged tells the board a card's counts or details changed.
func (s *Service) cardChanged(ctx context.Context, a Actor, g Grant, cardID int64) {
	if c, err := s.cardByID(ctx, s.q, cardID); err == nil {
		s.publish(ctx, Change{Board: g.Board, By: a.ID, Cards: []Card{c}, Detail: cardID})
	}
}

// Upload stores a file from the device in the person's Files, under
// /Deck/<board title>/, and attaches it.
func (s *Service) Upload(ctx context.Context, a Actor, g Grant, cardID int64, name string, r io.Reader, size int64) (Attachment, error) {
	name = path.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	if name == "" || name == "." || name == "/" {
		return Attachment{}, fault.Invalid("bad_name", "The file needs a name")
	}
	b, err := s.q.DeckBoard(ctx, g.Board)
	if err != nil {
		return Attachment{}, err
	}
	dir := path.Join(uploadsRoot, folderName(b.Title))
	u := a.files()
	if err := s.mkdirAll(ctx, u, dir); err != nil {
		return Attachment{}, err
	}
	free, err := s.files.FreeName(ctx, u, dir, name)
	if err != nil {
		return Attachment{}, err
	}
	n, _, err := s.files.Write(ctx, u, path.Join(dir, free), r, size, files.WriteOptions{IfNoneMatch: "*"})
	if err != nil {
		return Attachment{}, err
	}
	return s.attachNode(ctx, a, g, cardID, n)
}

// folderName is a board's title as a folder's name: without slashes, as
// long as Files takes, and another where Files has no such name ("..").
func folderName(title string) string {
	name := strings.NewReplacer("/", "-", "\\", "-").Replace(title)
	if len(name) > 250 {
		name = strings.TrimSpace(strings.ToValidUTF8(name[:250], ""))
	}
	if !files.ValidName(name) {
		return "Board"
	}
	return name
}

// mkdirAll makes a folder and its parents in a person's Files.
func (s *Service) mkdirAll(ctx context.Context, u files.User, dir string) error {
	cur := "/"
	for _, part := range strings.Split(strings.Trim(dir, "/"), "/") {
		cur = path.Join(cur, part)
		if _, err := s.files.Stat(ctx, u, cur); err == nil {
			continue
		} else if !errors.Is(err, files.ErrNotFound) {
			return err
		}
		if _, err := s.files.Mkdir(ctx, u, cur); err != nil && !errors.Is(err, files.ErrExists) {
			return err
		}
	}
	return nil
}

// Attached is the file behind an attachment, as the person who attached it
// has it: its rights are theirs, never the reader's. Sealed says whether it
// is in an end-to-end folder, asked only when it matters.
type Attached struct {
	files.Node
	Sealed func() bool
}

func (s *Service) attached(ctx context.Context, u files.User, n files.Node) Attached {
	return Attached{Node: n, Sealed: func() bool { return s.files.EndToEnd(ctx, u, n.Path) }}
}

// Open reads an attachment's file as the person who attached it.
func (s *Service) Open(ctx context.Context, g Grant, id int64) (io.ReadCloser, Attached, error) {
	r, err := s.q.DeckAttachment(ctx, id)
	if err != nil {
		return nil, Attached{}, err
	}
	u, err := s.userFiles(ctx, r.AddedBy)
	if err != nil {
		return nil, Attached{}, ErrGone
	}
	// Resolve and open by id under the Files read hold. A rename between
	// listing and opening cannot substitute another file at the old path.
	rc, opened, err := s.files.ReadEntry(ctx, u, r.FileID, "", 0, -1)
	if errors.Is(err, files.ErrNotFound) || errors.Is(err, files.ErrForbidden) || errors.Is(err, files.ErrIsDir) {
		return nil, Attached{}, ErrGone
	}
	if err != nil {
		return nil, Attached{}, err
	}
	return rc, s.attached(ctx, u, opened.Node), nil
}

// SaveToFiles copies an attachment into a folder of the person's own
// Files, on the server.
func (s *Service) SaveToFiles(ctx context.Context, a Actor, g Grant, id int64, folder string) (files.Node, error) {
	rc, at, err := s.Open(ctx, g, id)
	if err != nil {
		return files.Node{}, err
	}
	defer rc.Close()
	u := a.files()
	free, err := s.files.FreeName(ctx, u, folder, at.Name)
	if err != nil {
		return files.Node{}, err
	}
	n, _, err := s.files.Write(ctx, u, path.Join(folder, free), rc, at.Size, files.WriteOptions{IfNoneMatch: "*"})
	return n, err
}

// Detach takes a file off a card (the file itself stays in Files).
func (s *Service) Detach(ctx context.Context, a Actor, g Grant, id int64) error {
	r, err := s.q.DeckAttachment(ctx, id)
	if err != nil {
		return err
	}
	err = s.tx(ctx, func(q *store.Queries) error {
		if err := q.DeleteDeckAttachment(ctx, id); err != nil {
			return err
		}
		if err := q.BumpDeckCard(ctx, r.CardID); err != nil {
			return err
		}
		return s.record(ctx, q, g.Board, r.CardID, a, "attachment_removed", map[string]any{"name": r.Name})
	})
	if err == nil {
		s.cardChanged(ctx, a, g, r.CardID)
	}
	return err
}

// isPicture says whether a file can be a card's cover: a picture Files
// makes thumbnails of.
func isPicture(mime string) bool { return strings.HasPrefix(mime, "image/") }

// SetCover makes one of a card's pictures its cover, or takes the cover
// away (attachment 0).
func (s *Service) SetCover(ctx context.Context, a Actor, g Grant, cardID, attachment int64) (Card, error) {
	var cover *int64
	if attachment != 0 {
		r, err := s.q.DeckAttachment(ctx, attachment)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (r.CardID != cardID || !isPicture(r.Mime))) {
			return Card{}, ErrNotPicture
		}
		if err != nil {
			return Card{}, err
		}
		cover = &attachment
	}
	n, err := s.q.SetDeckCardCover(ctx, store.SetDeckCardCoverParams{ID: cardID, CoverID: cover})
	if err != nil {
		return Card{}, err
	}
	if n == 0 {
		return Card{}, ErrNotPicture
	}
	c, err := s.cardByID(ctx, s.q, cardID)
	if err != nil {
		return Card{}, err
	}
	s.publish(ctx, Change{Board: g.Board, By: a.ID, Cards: []Card{c}, Detail: cardID})
	return c, nil
}

// Thumbnail is an attachment's picture at a size (a card's cover, the
// attachments' list), made by Files from the file as the person who
// attached it reads it, and kept in Files' preview cache. etag changes
// with the file.
func (s *Service) Thumbnail(ctx context.Context, g Grant, id int64, side int) (data []byte, ctype, etag string, of Attached, err error) {
	r, err := s.q.DeckAttachment(ctx, id)
	if err != nil {
		return nil, "", "", of, err
	}
	if !isPicture(r.Mime) {
		return nil, "", "", of, files.ErrNoPreview
	}
	u, err := s.userFiles(ctx, r.AddedBy)
	if err != nil {
		return nil, "", "", of, ErrGone
	}
	nodes, err := s.files.ByIDs(ctx, u, []int64{r.FileID})
	if err != nil {
		return nil, "", "", of, err
	}
	if len(nodes) == 0 || nodes[0].IsDir || !nodes[0].Perm.Has(files.PermRead) {
		return nil, "", "", of, ErrGone
	}
	data, ctype, etag, err = s.files.PreviewSelected(ctx, u, nodes[0], side, side)
	return data, ctype, etag, s.attached(ctx, u, nodes[0]), err
}
