package copilot

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"hearth/internal/copilot/tool"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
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
	// Instructions and Files make it a project: every chat in it (or in a
	// folder inside it) is told them (context.go).
	Instructions string        `json:"instructions,omitempty"`
	Files        []ProjectFile `json:"files,omitempty"`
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
	errProjectBig = fault.Invalid("project_large", "A project's instructions hold at most 4,000 characters")
	errProjectMax = fault.Invalid("project_files", "A project holds at most 50 files")
	errProjectE2E = fault.New(403, "encrypted", "A file in a folder encrypted end to end cannot be part of a project: the Copilot cannot read it")
)

// maxProjectFiles bounds a project's files: their names ride on every
// turn of its chats.
const maxProjectFiles = 50

// SetProject makes a folder a project, or changes one: its instructions
// and its files, by id, each one the person can open (looked up as them;
// one in an encrypted folder refused, as the Copilot cannot read it), kept
// with its name and path as they are now. Empty instructions and no files
// make it an ordinary folder again.
func (s *Service) SetProject(ctx context.Context, p Person, id int64, instructions string, ids []int64) (ChatFolder, error) {
	if _, err := s.folderOf(ctx, p.ID, id); err != nil {
		return ChatFolder{}, err
	}
	instructions = strings.TrimSpace(instructions)
	if utf8.RuneCountInString(instructions) > MaxContextText {
		return ChatFolder{}, errProjectBig
	}
	if len(ids) > maxProjectFiles {
		return ChatFolder{}, errProjectMax
	}
	list := []ProjectFile{}
	seen := map[int64]bool{}
	for _, fid := range ids {
		if seen[fid] {
			continue
		}
		seen[fid] = true
		path, e, err := s.files.PathOfID(ctx, p.Files, fid)
		if err != nil {
			return ChatFolder{}, err
		}
		if c, err := s.files.CryptOf(ctx, p.Files, path); err != nil {
			return ChatFolder{}, err
		} else if c != nil && c.Mode == files.CryptE2EE {
			return ChatFolder{}, errProjectE2E
		}
		list = append(list, ProjectFile{ID: fid, Name: e.Name, Path: path})
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return ChatFolder{}, err
	}
	r, err := s.q.SetCopilotFolderProject(ctx, store.SetCopilotFolderProjectParams{ID: id, UserID: p.ID, Instructions: instructions, Files: raw})
	if errors.Is(err, pgx.ErrNoRows) {
		return ChatFolder{}, errNoFolder
	}
	if err != nil {
		return ChatFolder{}, err
	}
	return folderOf(r), nil
}

func folderOf(r store.CopilotFolder) ChatFolder {
	f := ChatFolder{ID: r.ID, Name: r.Name, Position: int(r.Position), Updated: r.UpdatedAt, Instructions: r.Instructions}
	_ = json.Unmarshal(r.Files, &f.Files)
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
	var out store.CopilotFolder
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		// Read, checked and written with the person's folders held.
		if err := q.LockCopilotFolders(ctx, userID); err != nil {
			return err
		}
		own := func(id int64) (store.CopilotFolder, error) {
			r, err := q.GetCopilotFolder(ctx, store.GetCopilotFolderParams{ID: id, UserID: userID})
			if errors.Is(err, pgx.ErrNoRows) {
				return r, errNoFolder
			}
			return r, err
		}
		r, err := own(id)
		if err != nil {
			return err
		}
		arg := store.UpdateCopilotFolderParams{ID: id, UserID: userID, Name: r.Name, ParentID: r.ParentID, Position: r.Position}
		if c.Name != nil {
			if arg.Name = tool.OneLine(*c.Name, 100); arg.Name == "" {
				return errFolderName
			}
		}
		if c.Parent != nil {
			arg.ParentID = nil
			if *c.Parent != 0 {
				if _, err := own(*c.Parent); err != nil {
					return err
				}
				// The new parent may not be the folder or lie inside it.
				inside, err := q.CopilotFolderWithin(ctx, store.CopilotFolderWithinParams{Folder: *c.Parent, Within: id})
				if err != nil {
					return err
				}
				if inside {
					return errFolderLoop
				}
				arg.ParentID = c.Parent
			}
		}
		if c.Position != nil {
			arg.Position = int32(*c.Position)
		}
		out, err = q.UpdateCopilotFolder(ctx, arg)
		return err
	})
	if err != nil {
		return ChatFolder{}, folderErr(err)
	}
	return folderOf(out), nil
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
