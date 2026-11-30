package deck

import (
	"context"
	"errors"
	"io"
	"path"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// Attachments are files from Hearth Files on a card. Attaching keeps the
// file where it is (no copy, no download and upload): the card holds its
// id and who attached it, and a board member opens it as that person
// could, for as long as that person still can. Uploading from the device
// puts the file in the uploader's Files (/Deck/<board>/) and attaches it,
// as Nextcloud's Deck does.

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
	// Path is where it is in your own Files, when you can open it there.
	Path string `json:"path,omitempty"`
}

var errFolder = fault.Invalid("folder", "Attach files, not folders")

// Attachments lists a card's files, each marked gone when it can no
// longer be read.
func (s *Service) Attachments(ctx context.Context, a Actor, g Grant, cardID int64) ([]Attachment, error) {
	rows, err := s.q.DeckAttachments(ctx, cardID)
	if err != nil {
		return nil, err
	}
	out := make([]Attachment, 0, len(rows))
	for _, r := range rows {
		at := Attachment{ID: r.ID, CardID: r.CardID, Name: r.Name, Size: r.Size, Mime: r.Mime, AddedBy: Person{ID: r.AddedBy, Name: r.AddedByName}, CreatedAt: r.CreatedAt}
		if _, err := s.fileAs(ctx, r.AddedBy, r.FileID); err != nil {
			at.Gone = true
		}
		if mine, err := s.files.ByIDs(ctx, a.files(), []int64{r.FileID}); err == nil && len(mine) == 1 {
			at.Path = mine[0].Path
		}
		out = append(out, at)
	}
	return out, nil
}

// fileAs finds a file by id as a person sees it (its path in their tree).
func (s *Service) fileAs(ctx context.Context, userID, fileID int64) (files.Node, error) {
	u, err := s.userFiles(ctx, userID)
	if err != nil {
		return files.Node{}, err
	}
	nodes, err := s.files.ByIDs(ctx, u, []int64{fileID})
	if err != nil {
		return files.Node{}, err
	}
	if len(nodes) != 1 || nodes[0].IsDir {
		return files.Node{}, ErrGone
	}
	return nodes[0], nil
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
func (s *Service) Attach(ctx context.Context, a Actor, g Grant, cardID int64, filePath string) (Attachment, error) {
	n, err := s.files.Stat(ctx, a.files(), filePath)
	if err != nil {
		return Attachment{}, err
	}
	if n.IsDir {
		return Attachment{}, errFolder
	}
	return s.attachNode(ctx, a, g, cardID, n)
}

func (s *Service) attachNode(ctx context.Context, a Actor, g Grant, cardID int64, n files.Node) (Attachment, error) {
	var id int64
	err := s.tx(ctx, func(q *store.Queries) error {
		var err error
		if id, err = q.CreateDeckAttachment(ctx, store.CreateDeckAttachmentParams{CardID: cardID, FileID: n.ID, AddedBy: a.ID, Name: n.Name, Size: n.Size, Mime: n.Mime}); err != nil {
			return err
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
	return Attachment{ID: id, CardID: cardID, Name: n.Name, Size: n.Size, Mime: n.Mime, AddedBy: Person{ID: a.ID, Name: a.Name}, CreatedAt: s.now(), Path: n.Path}, nil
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
	dir := path.Join(uploadsRoot, strings.ReplaceAll(b.Title, "/", "-"))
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

// Open reads an attachment's file as the person who attached it.
func (s *Service) Open(ctx context.Context, g Grant, id int64) (io.ReadCloser, Attachment, error) {
	r, err := s.q.DeckAttachment(ctx, id)
	if err != nil {
		return nil, Attachment{}, err
	}
	n, err := s.fileAs(ctx, r.AddedBy, r.FileID)
	if err != nil {
		return nil, Attachment{}, ErrGone
	}
	u, err := s.userFiles(ctx, r.AddedBy)
	if err != nil {
		return nil, Attachment{}, err
	}
	rc, node, err := s.files.Read(ctx, u, n.Path, 0, -1)
	if err != nil {
		return nil, Attachment{}, err
	}
	return rc, Attachment{ID: r.ID, CardID: r.CardID, Name: node.Name, Size: node.Size, Mime: node.Mime}, nil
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
