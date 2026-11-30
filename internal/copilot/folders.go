package copilot

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"hearth/internal/copilot/tool"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Folders for chats: a person's own, nested, in an order they choose.
// Deleting a folder deletes the folders inside it; the chats in them are
// kept, out of any folder (a chat is never deleted by tidying folders).

// ChatFolder is a folder of chats.
type ChatFolder struct {
	ID int64 `json:"id"`
	// Parent is the folder it sits in (0: the top).
	Parent   int64     `json:"parent,omitempty"`
	Name     string    `json:"name"`
	Position int       `json:"position"`
	Updated  time.Time `json:"updatedAt"`
}

// FolderChange is a folder's new name, place and position; nil keeps it.
type FolderChange struct {
	Name     *string
	Parent   *int64
	Position *int
}

var (
	errNoFolder   = fault.New(404, "not_found", "No such folder")
	errFolderName = fault.Invalid("bad_name", "A folder needs a name")
	errFolderLoop = fault.Invalid("folder_loop", "A folder cannot go inside itself")
	errFolderDup  = fault.Conflict("folder_exists", "A folder of that name is already there")
)

func folderOf(r store.CopilotFolder) ChatFolder {
	f := ChatFolder{ID: r.ID, Name: r.Name, Position: int(r.Position), Updated: r.UpdatedAt}
	if r.ParentID != nil {
		f.Parent = *r.ParentID
	}
	return f
}

// Folders are a person's chat folders, the top ones first, each level in
// the person's order.
func (s *Service) Folders(ctx context.Context, userID int64) ([]ChatFolder, error) {
	rows, err := s.q.ListCopilotFolders(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]ChatFolder, len(rows))
	for i, r := range rows {
		out[i] = folderOf(r)
	}
	return out, nil
}

// folderOf is a person's own folder.
func (s *Service) folderOf(ctx context.Context, userID, id int64) (store.CopilotFolder, error) {
	r, err := s.q.GetCopilotFolder(ctx, store.GetCopilotFolderParams{ID: id, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return r, errNoFolder
	}
	return r, err
}

// parentOf checks a folder named as a parent is the person's (0: the
// top).
func (s *Service) parentOf(ctx context.Context, userID, parent int64) (*int64, error) {
	if parent == 0 {
		return nil, nil
	}
	if _, err := s.folderOf(ctx, userID, parent); err != nil {
		return nil, err
	}
	return &parent, nil
}

// CreateFolder makes a folder, last among its siblings.
func (s *Service) CreateFolder(ctx context.Context, userID int64, name string, parent int64) (ChatFolder, error) {
	name = tool.OneLine(name, 100)
	if name == "" {
		return ChatFolder{}, errFolderName
	}
	p, err := s.parentOf(ctx, userID, parent)
	if err != nil {
		return ChatFolder{}, err
	}
	r, err := s.q.CreateCopilotFolder(ctx, store.CreateCopilotFolderParams{UserID: userID, ParentID: p, Name: name})
	if err != nil {
		return ChatFolder{}, folderErr(err)
	}
	return folderOf(r), nil
}

// ChangeFolder renames, moves or reorders a folder.
func (s *Service) ChangeFolder(ctx context.Context, userID, id int64, c FolderChange) (ChatFolder, error) {
	r, err := s.folderOf(ctx, userID, id)
	if err != nil {
		return ChatFolder{}, err
	}
	arg := store.UpdateCopilotFolderParams{ID: id, UserID: userID, Name: r.Name, ParentID: r.ParentID, Position: r.Position}
	if c.Name != nil {
		if arg.Name = tool.OneLine(*c.Name, 100); arg.Name == "" {
			return ChatFolder{}, errFolderName
		}
	}
	if c.Parent != nil {
		if arg.ParentID, err = s.parentOf(ctx, userID, *c.Parent); err != nil {
			return ChatFolder{}, err
		}
		if arg.ParentID != nil {
			// The new parent may not be the folder or lie inside it.
			inside, err := s.q.CopilotFolderWithin(ctx, store.CopilotFolderWithinParams{Folder: *arg.ParentID, Within: id})
			if err != nil {
				return ChatFolder{}, err
			}
			if inside {
				return ChatFolder{}, errFolderLoop
			}
		}
	}
	if c.Position != nil {
		arg.Position = int32(*c.Position)
	}
	r, err = s.q.UpdateCopilotFolder(ctx, arg)
	if err != nil {
		return ChatFolder{}, folderErr(err)
	}
	return folderOf(r), nil
}

// DeleteFolder deletes a folder and the folders inside it; their chats
// stay, in no folder.
func (s *Service) DeleteFolder(ctx context.Context, userID, id int64) error {
	n, err := s.q.DeleteCopilotFolder(ctx, store.DeleteCopilotFolderParams{ID: id, UserID: userID})
	if err == nil && n == 0 {
		return errNoFolder
	}
	return err
}

// folderErr turns a second folder of the same name in one place into
// the person's refusal.
func folderErr(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return errFolderDup
	}
	return err
}
