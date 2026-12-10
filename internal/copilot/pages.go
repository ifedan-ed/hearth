package copilot

import (
	"context"
	"errors"
	"path"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"hearth/internal/copilot/tool"
	"hearth/internal/copilot/tools/pictures"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// Pages the Copilot makes in a chat (make_page, edit_page: a quiz, a
// calculator, a simulation) are kept with the chat in copilot_pages, as
// pictures are (pictures.go), and each is delivered as a file too
// (tools/pages, files.Deliver). The chat's view shows a page by its key in a sandboxed
// frame (internal/httpapi copilot_pages.go); the bytes are served only
// with the policy that makes the page an origin of its own with no
// network, so its script can never act as the person.

// chatPages is tool.Pages for one chat of one person, as chatPictures is.
type chatPages struct {
	s          *Service
	chat, user int64
}

var errNoPage = fault.New(404, "not_found", "There is no such page in this chat")

// Keep stores a page made in the chat.
func (c chatPages) Keep(ctx context.Context, p tool.Page) (tool.Page, error) {
	arg := store.AddCopilotPageParams{ChatID: c.chat, UserID: c.user, Key: pictureKey(), Title: p.Title, Html: p.HTML}
	if p.From != 0 {
		arg.FromID = &p.From
	}
	r, err := c.s.q.AddCopilotPage(ctx, arg)
	if err != nil {
		return tool.Page{}, err
	}
	return tool.Page{ID: r.ID, Key: r.Key, Title: r.Title, From: p.From}, nil
}

// Get is one of the chat's pages by id; another chat's is "no such page".
func (c chatPages) Get(ctx context.Context, id int64) (tool.Page, error) {
	r, err := c.s.q.GetCopilotPage(ctx, store.GetCopilotPageParams{ID: id, ChatID: c.chat, UserID: c.user})
	if errors.Is(err, pgx.ErrNoRows) {
		return tool.Page{}, fault.New(404, "not_found", "there is no page "+strconv.FormatInt(id, 10)+" in this chat")
	}
	if err != nil {
		return tool.Page{}, err
	}
	p := tool.Page{ID: r.ID, Key: r.Key, Title: r.Title, HTML: r.Html, FileETag: r.FileEtag}
	if r.FileID != nil {
		p.File = *r.FileID
	}
	return p, nil
}

// Delivered records the file a page of this chat was written to.
func (c chatPages) Delivered(ctx context.Context, id, file int64, etag string) error {
	return c.s.q.SetCopilotPageFile(ctx, store.SetCopilotPageFileParams{ID: id, UserID: c.user, FileID: &file, FileEtag: etag})
}

// Page is a page the Copilot made, by its key, for the chat's owner or,
// while the chat is shared by link, for anyone signed in: its HTML and
// the name it is downloaded as.
func (s *Service) Page(ctx context.Context, viewer int64, key string) (html, name string, err error) {
	r, err := s.q.CopilotPageByKey(ctx, store.CopilotPageByKeyParams{Key: key, Viewer: viewer})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", errNoPage
	}
	if err != nil {
		return "", "", err
	}
	return r.Html, pageName(r.Title), nil
}

// pageName is a page's file name: its title as a name, .html.
func pageName(title string) string { return pictures.TitleName(title, "Page") + ".html" }

// SavePage writes a page of the person's own chats in their Copilot
// folder (saveFolder) under a name no file there has (the page's Save to Files; the
// press is the person's yes, as for a picture). A chat shared by link
// shows its pages to others, never saves them into their files.
func (s *Service) SavePage(ctx context.Context, p Person, key string) (files.Node, error) {
	r, err := s.q.CopilotPageByKey(ctx, store.CopilotPageByKeyParams{Key: key, Viewer: p.ID})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !r.Mine) {
		return files.Node{}, errNoPage
	}
	if err != nil {
		return files.Node{}, err
	}
	dir, err := s.saveFolder(ctx, p, "")
	if err != nil {
		return files.Node{}, err
	}
	free, err := s.files.FreeName(ctx, p.Files, dir, pageName(r.Title))
	if err != nil {
		return files.Node{}, err
	}
	n, _, err := s.files.Write(ctx, p.Files, path.Join(dir, free), strings.NewReader(r.Html), int64(len(r.Html)), files.WriteOptions{IfNoneMatch: "*"})
	return n, err
}
