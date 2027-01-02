package httpapi

// Notes (internal/notes): notebooks, sections and pages kept as Markdown
// files in Files, their search, backlinks and placements, live co-editing,
// the web clipper and imports. Every operation acts as the person through
// the files system, so what they may see and change is Files' answer; the
// access rule here only says who may ask at all.

import (
	"context"
	"io"
	"net/http"
	"os"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/fault"
	"hearth/internal/notes"
	"hearth/internal/notes/doc"
	"hearth/internal/notes/paste"
	"hearth/internal/searchpage"
)

// maxImportFile bounds one uploaded export (a large Evernote notebook with
// its pictures runs to hundreds of MB).
const maxImportFile = 1 << 30

type nNotebooksOutput struct {
	Body struct {
		Notebooks []notes.Notebook `json:"notebooks"`
	}
}

type nNameBody struct {
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"120"`
	}
}

// nNotebookBody names a new notebook and says its kind.
type nNotebookBody struct {
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"120"`
		Kind string `json:"kind,omitempty" enum:"notebook,diary" doc:"diary: one page a day, named by its date; notebook (the default): an ordinary notebook"`
	}
}

type nNotebookOutput struct{ Body notes.Notebook }

type nFolderStyleInput struct {
	ID   int64 `path:"id"`
	Body notes.NoteStyle
}

type nSectionCreateInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"120"`
	}
}

type nSectionOutput struct{ Body notes.NoteSection }

type nSectionMoveInput struct {
	ID   int64 `path:"id"`
	Body struct {
		NotebookID int64 `json:"notebookId"`
	}
}

type nSectionMergeInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Into int64 `json:"into" doc:"The section that takes the pages"`
	}
}

type nPagesOutput struct {
	Body struct {
		Pages []notes.NotePageInfo `json:"pages"`
	}
}

type nDaysInput struct {
	ID     int64    `path:"id"`
	Months []string `query:"months" maxItems:"400" doc:"The months whose pages to list, as 2026-12"`
}

type nDaysOutput struct{ Body notes.NoteDays }

type nDayInput struct {
	ID  int64  `path:"id"`
	Day string `path:"day" minLength:"10" maxLength:"10" doc:"The day, as 2026-12-23"`
}

type nDayOutput struct{ Body notes.NoteDay }

type nPageCreateInput struct {
	ID int64 `path:"id"`
	AskedAgain
	Body notes.NewNotePage
}

type nPageOutput struct{ Body notes.NotePage }

type nPagePath struct {
	ID string `path:"id" maxLength:"64"`
}

type nPageSaveInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body notes.NoteSave
}

type nPageSavedOutput struct{ Body notes.NoteSaved }

type nPageChangeInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body notes.NotePageChange
}

// nResolveInput is a link's target to resolve from a page.
type nResolveInput struct {
	ID     string `path:"id"`
	Target string `query:"target" maxLength:"1000" doc:"The link's target as written, without its anchor"`
}

type nResolveOutput struct {
	Body struct {
		ID string `json:"id" doc:"The page's id; empty when no page has that name yet"`
	}
}

type nPlacementInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body struct {
		SectionID int64 `json:"sectionId"`
	}
}

type nPlacementPath struct {
	ID      string `path:"id" maxLength:"64"`
	Section int64  `path:"section"`
}

type nResourceInput struct {
	ID   string `path:"id" maxLength:"64"`
	Name string `query:"name" maxLength:"255" required:"true"`
	streamBody
}

type nResourceOutput struct{ Body notes.NoteResource }

// The request bodies of a page's save and of starting its co-editing
// state: the state's maxLength in base64 (four thirds) with room for the
// rest of the request, and for a save the document of a page file of up
// to 8 MB (its JSON is about two and a half times the Markdown).
const (
	noteStateBody = 44 << 20
	noteSaveBody  = 48 << 20
	// A paste: its HTML and text at their longest, JSON's escapes included.
	notePasteBody = 16 << 20
	// An edit sent to the page's other editors: a large paste is one.
	noteUpdateBody = 6 << 20
)

type nYInitInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body struct {
		State []byte `json:"state" maxLength:"33554432"`
		ETag  string `json:"etag" maxLength:"200"`
	}
}

type nYUpdateInput struct {
	ID   string `path:"id" maxLength:"64"`
	Body struct {
		Data []byte `json:"data" maxLength:"4194304"`
	}
}

type nYUpdateOutput struct {
	Body struct {
		Seq int64 `json:"seq"`
	}
}

type nYUpdatesInput struct {
	ID    string `path:"id" maxLength:"64"`
	After int64  `query:"after"`
}

type nYUpdatesOutput struct {
	Body struct {
		Updates []notes.NoteUpdate `json:"updates"`
		Last    int64              `json:"last"`
	}
}

type nViewersOutput struct {
	Body struct {
		Viewers []notes.NoteViewer `json:"viewers"`
	}
}

type notesSearchInput struct {
	Q      string `query:"q" maxLength:"200"`
	Limit  int    `query:"limit" minimum:"1" maximum:"50" default:"20"`
	Cursor string `query:"cursor" maxLength:"200" doc:"The next page: the answer's next, as it was"`
}

// notesSearchOutput is a page of a search; next asks for the one after.
type notesSearchOutput struct {
	Body struct {
		Pages []notes.NotePageRef `json:"pages"`
		Next  string              `json:"next,omitempty"`
	}
}

type nPageRefsOutput struct {
	Body struct {
		Pages []notes.NotePageRef `json:"pages"`
	}
}

type nTagsOutput struct {
	Body struct {
		Tags []notes.NoteTag `json:"tags"`
	}
}

type nTagRenameInput struct {
	Body struct {
		From string `json:"from" minLength:"1" maxLength:"100"`
		To   string `json:"to" minLength:"1" maxLength:"100"`
	}
}

type nTagRenamedOutput struct{ Body notes.NoteTagRenamed }

type nByFileOutput struct {
	Body struct {
		ID string `json:"id"`
	}
}

type nClipInput struct{ Body notes.NoteClip }

type nWebPageInput struct{ Body notes.NoteWebPage }

// nPasteInput is a clipboard: its HTML (when it has any) and its plain
// text, as the browser or the app read them.
type nPasteInput struct {
	Body struct {
		HTML string `json:"html,omitempty" maxLength:"4000000" doc:"The clipboard's text/html, when it has one"`
		Text string `json:"text,omitempty" maxLength:"2000000" doc:"The clipboard's plain text"`
	}
}

// nPasteOutput is the paste as blocks of a page.
type nPasteOutput struct {
	Body struct {
		Kind   string      `json:"kind" doc:"What was found: empty when there is nothing to convert (paste the clipboard as it is), html (a table in the HTML), markdown, table (tab-separated rows in the text)"`
		Blocks []*doc.Node `json:"blocks" doc:"The blocks to insert (ProseMirror JSON, as a page's doc holds them); none when kind is empty"`
	}
}

type nImportInput struct {
	Kind string `query:"kind" enum:"joplin,evernote,onenote,markdown" required:"true" doc:"onenote takes a .one section, a .onepkg package, OneDrive's .zip of a notebook or a .mht page"`
	Name string `query:"name" maxLength:"120" doc:"The new notebook's name (Joplin's notebooks keep their own)"`
	streamBody
}

type nImportFolderInput struct {
	Body struct {
		Path string `json:"path" maxLength:"4096" doc:"A folder in your Files holding Markdown notes"`
		Name string `json:"name,omitempty" maxLength:"120"`
	}
}

type nImportOutput struct{ Body notes.NotesImported }

// nDefaultOutput names the default folder.
type nDefaultOutput struct{ Body notes.NoteDefault }

// registerNotes registers Notes' operations.
func (s *Server) registerNotes() {
	tags := []string{"Notes"}
	reg := func(op huma.Operation) huma.Operation { op.Tags = tags; return op }

	register(s, reg(huma.Operation{OperationID: "notes-notebooks", Method: http.MethodGet, Path: "/notes/notebooks",
		Summary: "Your notebooks and those shared with you, with their sections"}), Device,
		func(ctx context.Context, _ *struct{}) (*nNotebooksOutput, error) {
			list, err := s.notebook.Notebooks(ctx, fuser(principal(ctx)))
			out := &nNotebooksOutput{}
			out.Body.Notebooks = list
			return out, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-default", Method: http.MethodPost, Path: "/notes/default",
		Summary: "Your default folder (Notes in your notebook Notes), made when missing: where a new note made outside a folder goes"}), Device,
		func(ctx context.Context, _ *struct{}) (*nDefaultOutput, error) {
			d, err := s.notebook.DefaultFolder(ctx, fuser(principal(ctx)))
			return &nDefaultOutput{Body: d}, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-notebook-create", Method: http.MethodPost, Path: "/notes/notebooks",
		Summary: "Make a notebook (with a first section)", DefaultStatus: 201}), Device,
		func(ctx context.Context, in *nNotebookBody) (*nNotebookOutput, error) {
			kind := in.Body.Kind
			if kind == "notebook" {
				kind = ""
			}
			nb, err := s.notebook.CreateNotebookOf(ctx, fuser(principal(ctx)), in.Body.Name, kind)
			return &nNotebookOutput{Body: nb}, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-notebook-update", Method: http.MethodPatch, Path: "/notes/notebooks/{id}",
		Summary: "Rename a notebook, or set its colour or place"}), Device,
		func(ctx context.Context, in *nFolderStyleInput) (*empty, error) {
			_, err := s.notebook.UpdateFolder(ctx, fuser(principal(ctx)), in.ID, "notebook", in.Body)
			return &empty{}, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-notebook-delete", Method: http.MethodDelete, Path: "/notes/notebooks/{id}",
		Summary: "Delete a notebook (to the trash), or leave one shared with you"}), Device,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.notebook.DeleteFolder(ctx, fuser(principal(ctx)), in.ID, "notebook")
		})
	register(s, reg(huma.Operation{OperationID: "notes-section-create", Method: http.MethodPost, Path: "/notes/notebooks/{id}/sections",
		Summary: "Make a section in a notebook", DefaultStatus: 201}), Device,
		func(ctx context.Context, in *nSectionCreateInput) (*nSectionOutput, error) {
			sec, err := s.notebook.CreateSection(ctx, fuser(principal(ctx)), in.ID, in.Body.Name)
			return &nSectionOutput{Body: sec}, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-section-update", Method: http.MethodPatch, Path: "/notes/sections/{id}",
		Summary: "Rename a section, or set its colour or place"}), Device,
		func(ctx context.Context, in *nFolderStyleInput) (*empty, error) {
			_, err := s.notebook.UpdateFolder(ctx, fuser(principal(ctx)), in.ID, "section", in.Body)
			return &empty{}, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-section-move", Method: http.MethodPost, Path: "/notes/sections/{id}/move",
		Summary: "Move a section to another notebook of the same owner; links to its pages keep working"}), Device,
		func(ctx context.Context, in *nSectionMoveInput) (*nSectionOutput, error) {
			sec, err := s.notebook.MoveSection(ctx, fuser(principal(ctx)), in.ID, in.Body.NotebookID)
			return &nSectionOutput{Body: sec}, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-section-merge", Method: http.MethodPost, Path: "/notes/sections/{id}/merge",
		Summary: "Put a section's pages after another's and take the section away; links to its pages keep working"}), Device,
		func(ctx context.Context, in *nSectionMergeInput) (*nSectionOutput, error) {
			sec, err := s.notebook.MergeSection(ctx, fuser(principal(ctx)), in.ID, in.Body.Into)
			return &nSectionOutput{Body: sec}, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-section-delete", Method: http.MethodDelete, Path: "/notes/sections/{id}",
		Summary: "Delete a section and its pages (to the trash)"}), Device,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.notebook.DeleteFolder(ctx, fuser(principal(ctx)), in.ID, "section")
		})
	register(s, reg(huma.Operation{OperationID: "notes-pages", Method: http.MethodGet, Path: "/notes/sections/{id}/pages",
		Summary: "A section's pages, with those filed here from elsewhere"}), Device,
		func(ctx context.Context, in *idPath) (*nPagesOutput, error) {
			list, err := s.notebook.Pages(ctx, fuser(principal(ctx)), in.ID)
			out := &nPagesOutput{}
			out.Body.Pages = list
			return out, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-days", Method: http.MethodGet, Path: "/notes/sections/{id}/days",
		Summary: "A diary's days: every month with the days that have a page, and the pages of the months asked for"}), Device,
		func(ctx context.Context, in *nDaysInput) (*nDaysOutput, error) {
			d, err := s.notebook.Days(ctx, fuser(principal(ctx)), in.ID, in.Months)
			return &nDaysOutput{Body: d}, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-day", Method: http.MethodPut, Path: "/notes/sections/{id}/days/{day}",
		Summary: "The page of a day in a diary, made when there is none"}), Device,
		func(ctx context.Context, in *nDayInput) (*nDayOutput, error) {
			d, err := s.notebook.OpenDay(ctx, fuser(principal(ctx)), in.ID, in.Day)
			return &nDayOutput{Body: d}, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-page-create", Method: http.MethodPost, Path: "/notes/sections/{id}/pages",
		Summary: "Make a page in a section", DefaultStatus: 201, MaxBodyBytes: noteSaveBody}), Device,
		func(ctx context.Context, in *nPageCreateInput) (*nPageOutput, error) {
			in.Body.Key = in.Key
			p, err := s.notebook.CreatePage(ctx, fuser(principal(ctx)), in.ID, in.Body)
			return &nPageOutput{Body: p}, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-page", Method: http.MethodGet, Path: "/notes/pages/{id}",
		Summary: "Open a page: its document, backlinks, placements and co-editing state"}), Device,
		func(ctx context.Context, in *nPagePath) (*nPageOutput, error) {
			p, err := s.notebook.Page(ctx, fuser(principal(ctx)), in.ID)
			s.opened(ctx, principal(ctx), p.FileID, err)
			return &nPageOutput{Body: p}, err
		})
	// A long page's document and co-editing state are larger than Huma's
	// default 1 MB body: a page of 5,000 blocks (an 891 KB file) sends a
	// 2.3 MB document, and without these limits it could be neither
	// started nor saved (413). The limits follow the fields' own
	// maxLength (base64 adds a third) and the 8 MB page file.
	register(s, reg(huma.Operation{OperationID: "notes-page-save", Method: http.MethodPut, Path: "/notes/pages/{id}",
		Summary: "Save a page's document (its Markdown file is written)", MaxBodyBytes: noteSaveBody}), Device,
		func(ctx context.Context, in *nPageSaveInput) (*nPageSavedOutput, error) {
			r, err := s.notebook.SavePage(ctx, fuser(principal(ctx)), in.ID, in.Body)
			return &nPageSavedOutput{Body: r}, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-page-change", Method: http.MethodPatch, Path: "/notes/pages/{id}",
		Summary: "Rename a page, move it to another section, set its place or its tags"}), Device,
		func(ctx context.Context, in *nPageChangeInput) (*nPageOutput, error) {
			p, err := s.notebook.ChangePage(ctx, fuser(principal(ctx)), in.ID, in.Body)
			return &nPageOutput{Body: p}, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-page-resolve", Method: http.MethodGet, Path: "/notes/pages/{id}/resolve",
		Summary: "The page a [[link]] in this page names (empty when none does yet)"}), Device,
		func(ctx context.Context, in *nResolveInput) (*nResolveOutput, error) {
			id, err := s.notebook.ResolveFrom(ctx, fuser(principal(ctx)), in.ID, in.Target)
			out := &nResolveOutput{}
			out.Body.ID = id
			return out, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-page-delete", Method: http.MethodDelete, Path: "/notes/pages/{id}",
		Summary: "Delete a page (to the trash)"}), Device,
		func(ctx context.Context, in *nPagePath) (*empty, error) {
			return &empty{}, s.notebook.DeletePage(ctx, fuser(principal(ctx)), in.ID)
		})
	register(s, reg(huma.Operation{OperationID: "notes-page-place", Method: http.MethodPost, Path: "/notes/pages/{id}/placements",
		Summary: "File a page in another section too"}), Device,
		func(ctx context.Context, in *nPlacementInput) (*empty, error) {
			return &empty{}, s.notebook.Place(ctx, fuser(principal(ctx)), in.ID, in.Body.SectionID)
		})
	register(s, reg(huma.Operation{OperationID: "notes-page-unplace", Method: http.MethodDelete, Path: "/notes/pages/{id}/placements/{section}",
		Summary: "Take a page out of a section it was filed in"}), Device,
		func(ctx context.Context, in *nPlacementPath) (*empty, error) {
			return &empty{}, s.notebook.Unplace(ctx, fuser(principal(ctx)), in.ID, in.Section)
		})
	register(s, reg(huma.Operation{OperationID: "notes-page-file", Method: http.MethodPost, Path: "/notes/pages/{id}/files",
		Summary: "Store a picture, ink, sketch or file for a page (in its notebook's _resources)", DefaultStatus: 201}), Device,
		func(ctx context.Context, in *nResourceInput) (*nResourceOutput, error) {
			r, err := s.notebook.AddResource(ctx, fuser(principal(ctx)), in.ID, in.Name, in.body, in.size)
			return &nResourceOutput{Body: r}, err
		})

	// Co-editing.
	register(s, reg(huma.Operation{OperationID: "notes-page-ystate", Method: http.MethodPost, Path: "/notes/pages/{id}/ystate",
		Summary: "Start a page's co-editing state (the first editor to open it)", MaxBodyBytes: noteStateBody}), Device,
		func(ctx context.Context, in *nYInitInput) (*empty, error) {
			return &empty{}, s.notebook.InitY(ctx, fuser(principal(ctx)), in.ID, in.Body.State, in.Body.ETag)
		})
	register(s, reg(huma.Operation{OperationID: "notes-page-update", Method: http.MethodPost, Path: "/notes/pages/{id}/updates",
		Summary: "Send an edit to the page's other editors", MaxBodyBytes: noteUpdateBody}), Device,
		func(ctx context.Context, in *nYUpdateInput) (*nYUpdateOutput, error) {
			p := principal(ctx)
			seq, err := s.notebook.PushUpdate(ctx, fuser(p), sessionOf(p), in.ID, in.Body.Data)
			out := &nYUpdateOutput{}
			out.Body.Seq = seq
			return out, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-page-updates", Method: http.MethodGet, Path: "/notes/pages/{id}/updates",
		Summary: "The edits after a number, for a tab that missed some"}), Device,
		func(ctx context.Context, in *nYUpdatesInput) (*nYUpdatesOutput, error) {
			list, last, err := s.notebook.UpdatesAfter(ctx, fuser(principal(ctx)), in.ID, in.After)
			out := &nYUpdatesOutput{}
			out.Body.Updates, out.Body.Last = list, last
			return out, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-page-join", Method: http.MethodPost, Path: "/notes/pages/{id}/presence",
		Summary: "Say this tab has the page open (repeated while it is); who else has"}), Device,
		func(ctx context.Context, in *nPagePath) (*nViewersOutput, error) {
			p := principal(ctx)
			name := p.User.DisplayName
			if name == "" {
				name = p.User.Username
			}
			vs, err := s.notebook.Join(ctx, fuser(p), name, sessionOf(p), in.ID)
			out := &nViewersOutput{}
			out.Body.Viewers = vs
			return out, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-page-leave", Method: http.MethodDelete, Path: "/notes/pages/{id}/presence",
		Summary: "Say this tab closed the page"}), Device,
		func(ctx context.Context, in *nPagePath) (*empty, error) {
			p := principal(ctx)
			return &empty{}, s.notebook.Leave(ctx, fuser(p), sessionOf(p), in.ID)
		})

	// Finding pages.
	register(s, reg(huma.Operation{OperationID: "notes-search", Method: http.MethodGet, Path: "/notes/search",
		Summary: "Pages whose words or title match; tag:name keeps those with a tag"}), Device,
		func(ctx context.Context, in *notesSearchInput) (*notesSearchOutput, error) {
			at, err := searchpage.At(in.Cursor)
			if err != nil {
				return nil, err
			}
			list, next, more, err := s.notebook.SearchPage(ctx, fuser(principal(ctx)), in.Q, in.Limit, at)
			out := &notesSearchOutput{}
			out.Body.Pages, out.Body.Next = list, searchpage.Next(next, more)
			return out, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-tags", Method: http.MethodGet, Path: "/notes/tags",
		Summary: "The tags of the pages you can see, with how many have each"}), Device,
		func(ctx context.Context, _ *struct{}) (*nTagsOutput, error) {
			list, err := s.notebook.TagList(ctx, fuser(principal(ctx)))
			out := &nTagsOutput{}
			out.Body.Tags = list
			return out, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-tag-rename", Method: http.MethodPost, Path: "/notes/tags/rename",
		Summary: "Rename a tag, and those under it, on every page you may edit"}), Device,
		func(ctx context.Context, in *nTagRenameInput) (*nTagRenamedOutput, error) {
			r, err := s.notebook.RenameTag(ctx, fuser(principal(ctx)), in.Body.From, in.Body.To)
			return &nTagRenamedOutput{Body: r}, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-recent", Method: http.MethodGet, Path: "/notes/recent",
		Summary: "The pages changed last"}), Device,
		func(ctx context.Context, _ *struct{}) (*nPageRefsOutput, error) {
			list, err := s.notebook.Recent(ctx, fuser(principal(ctx)), 20)
			out := &nPageRefsOutput{}
			out.Body.Pages = list
			return out, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-by-file", Method: http.MethodGet, Path: "/notes/by-file/{id}",
		Summary: "The page of a file (Files opens pages in Notes)"}), Device,
		func(ctx context.Context, in *idPath) (*nByFileOutput, error) {
			id, err := s.notebook.PageByFile(ctx, fuser(principal(ctx)), in.ID)
			out := &nByFileOutput{}
			out.Body.ID = id
			return out, err
		})

	// Bringing notes in. The clipper makes the server fetch the clip's
	// pictures from the web: a member's, like uploads from a link (Member,
	// never Browser, which lets a guest's browser in).
	register(s, reg(huma.Operation{OperationID: "notes-clip", Method: http.MethodPost, Path: "/notes/clip",
		Summary: "Make a page from the web clipper's selection or page", DefaultStatus: 201, MaxBodyBytes: notePasteBody}), Member,
		func(ctx context.Context, in *nClipInput) (*nByFileOutput, error) {
			id, err := s.notebook.ClipPage(ctx, fuser(principal(ctx)), in.Body)
			out := &nByFileOutput{}
			out.Body.ID = id
			return out, err
		})
	// A paste that is more than words (a table, Markdown, tab-separated
	// rows) is read here, by the page file's own reader, for every editor
	// alike (internal/notes/paste). It reads nothing of the person's and
	// stores nothing.
	register(s, reg(huma.Operation{OperationID: "notes-web-page", Method: http.MethodPost, Path: "/notes/web-page",
		Summary: "Fetch a web page and save its main text and pictures as a page", DefaultStatus: 201}), Member,
		func(ctx context.Context, in *nWebPageInput) (*nByFileOutput, error) {
			id, err := s.notebook.SaveWebPage(ctx, fuser(principal(ctx)), in.Body)
			out := &nByFileOutput{}
			out.Body.ID = id
			return out, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-paste", Method: http.MethodPost, Path: "/notes/paste",
		Summary: "Turn a clipboard (HTML with a table, Markdown, tab-separated rows) into a page's blocks", MaxBodyBytes: notePasteBody}), Device,
		func(_ context.Context, in *nPasteInput) (*nPasteOutput, error) {
			r := paste.Convert(in.Body.HTML, in.Body.Text)
			out := &nPasteOutput{}
			out.Body.Kind = r.Kind
			out.Body.Blocks = r.Blocks
			if out.Body.Blocks == nil {
				out.Body.Blocks = []*doc.Node{}
			}
			return out, nil
		})
	register(s, reg(huma.Operation{OperationID: "notes-import", Method: http.MethodPost, Path: "/notes/import",
		Summary: "Import a Joplin (.jex), Evernote (.enex), OneNote (.one, .onepkg, .zip, .mht) or Markdown (.zip) export into new notebooks"}), Browser,
		func(ctx context.Context, in *nImportInput) (*nImportOutput, error) {
			tmp, size, err := spool(in.body, maxImportFile, fault.New(413, "too_large", "The export is larger than 1 GB"))
			if err != nil {
				return nil, err
			}
			defer func() { tmp.Close(); os.Remove(tmp.Name()) }()
			r, err := s.notebook.Import(ctx, fuser(principal(ctx)), in.Kind, in.Name, tmp, size)
			return &nImportOutput{Body: r}, err
		})
	register(s, reg(huma.Operation{OperationID: "notes-import-folder", Method: http.MethodPost, Path: "/notes/import-folder",
		Summary: "Import a folder of Markdown notes from your Files into a new notebook"}), Browser,
		func(ctx context.Context, in *nImportFolderInput) (*nImportOutput, error) {
			r, err := s.notebook.ImportFolder(ctx, fuser(principal(ctx)), in.Body.Path, in.Body.Name)
			return &nImportOutput{Body: r}, err
		})
}

// sessionOf names the request's tab session for co-editing.
func sessionOf(p *Principal) string {
	id := ""
	if p.Session != nil {
		id = p.Session.ID
	}
	return notes.SessionOf(id, p.User.ID)
}

// spool copies an upload (an export, a workbook) of at most limit bytes
// to a temporary file, which its reader reads with random access (zip)
// and the caller removes after; tooLarge is the refusal past the limit.
func spool(r io.Reader, limit int64, tooLarge error) (*os.File, int64, error) {
	tmp, err := os.CreateTemp("", "hearth-upload-*")
	if err != nil {
		return nil, 0, err
	}
	n, err := io.Copy(tmp, io.LimitReader(r, limit+1))
	if err == nil && n > limit {
		err = tooLarge
	}
	if err == nil {
		_, err = tmp.Seek(0, io.SeekStart)
	}
	if err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil, 0, err
	}
	return tmp, n, nil
}
