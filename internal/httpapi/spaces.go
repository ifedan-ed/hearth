package httpapi

// Spaces (phase 4) as the web app uses them; internal/spaces holds every
// rule. Operations are for browsers (Browser): spaces are a web feature,
// and app passwords (devices) reach libraries through WebDAV and Files.
// Making a communication space takes a member (not a guest).

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/acl"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/office"
	"hearth/internal/pdfops"
	"hearth/internal/readaudit"
	"hearth/internal/spaces"
	"hearth/internal/tables/cols"
	"hearth/internal/users"
)

func spaceActor(p *Principal) spaces.Actor {
	name := p.User.DisplayName
	if name == "" {
		name = p.User.Username
	}
	return spaces.Actor{ID: p.User.ID, Name: name, Guest: p.User.Kind == users.KindGuest}
}

// body wraps an answer as Huma's output.
type body[T any] struct{ Body T }

func out[T any](v T, err error) (*body[T], error) {
	if err != nil {
		return nil, err
	}
	return &body[T]{Body: v}, nil
}

type spacesQuery struct {
	Q string `query:"q" maxLength:"100" doc:"Only spaces whose title holds this"`
}

type spacesList struct {
	Spaces []spaces.Space `json:"spaces"`
	// Approvals: how many approvals wait for one's answer, with the held
	// comments one may review.
	Approvals int64 `json:"approvals"`
}

type slugPath struct {
	Slug string `path:"slug" maxLength:"63"`
}

type spaceEditInput struct {
	ID   int64 `path:"id"`
	Body spaces.SpaceEdit
}

type joinRequestList struct {
	Requests []spaces.JoinRequest `json:"requests"`
}

type joinDecideInput struct {
	ID   int64 `path:"id"`
	User int64 `path:"user"`
	Body struct {
		Approve bool   `json:"approve,omitempty"`
		Level   string `json:"level,omitempty" enum:"read,edit" doc:"Approved: what they may do"`
	}
}

type teamSpacePath struct {
	Team int64 `path:"team"`
}

type permsQuery struct {
	ID     int64  `path:"id"`
	Kind   string `query:"kind" enum:"space,library,list,page,item" required:"true"`
	Object int64  `query:"object" required:"true"`
	ListID int64  `query:"list" doc:"An item's list"`
}

type permsInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Object   spaces.Object `json:"object"`
		Inherits bool          `json:"inherits,omitempty"`
		Grants   []acl.Grant   `json:"grants,omitempty" maxItems:"200"`
		Before   []acl.Grant   `json:"before,omitempty" maxItems:"200" doc:"The grants shown before the change: what others changed since is then kept. Without them, grants replaces the whole list"`
	}
}

type newsQuery struct {
	Scope string `query:"scope" enum:"all,space,hub" default:"all"`
	Space int64  `query:"space"`
	Limit int    `query:"limit" minimum:"0" maximum:"50"`
}

type searchQuery struct {
	ID int64  `path:"id"`
	Q  string `query:"q" maxLength:"200"`
}

type pagesQuery struct {
	ID   int64  `path:"id"`
	Kind string `query:"kind" enum:"page,news,wiki,"`
}

type pagePath struct {
	ID   int64 `path:"id"`
	Page int64 `path:"page"`
}

type pageSlugPath struct {
	ID   int64  `path:"id"`
	Slug string `path:"slug" maxLength:"90"`
}

type pageCreateInput struct {
	ID   int64 `path:"id"`
	Body spaces.NewPage
}

type pageSaveInput struct {
	ID   int64 `path:"id"`
	Page int64 `path:"page"`
	Body spaces.PageEdit
}

type pagePublishInput struct {
	ID   int64 `path:"id"`
	Page int64 `path:"page"`
	Body struct {
		Comment string `json:"comment,omitempty" maxLength:"500"`
	}
}

type pageLookInput struct {
	ID   int64 `path:"id"`
	Page int64 `path:"page"`
	Body spaces.PageLook
}

type pageMoveInput struct {
	ID   int64 `path:"id"`
	Page int64 `path:"page"`
	Body spaces.PageMove
}

type pageExportInput struct {
	ID       int64  `path:"id"`
	Page     int64  `path:"page"`
	Format   string `query:"format" enum:"md,pdf" default:"md"`
	Subpages bool   `query:"subpages" doc:"A wiki page's pages under it too"`
}

type publicLinksQuery struct {
	ID   int64 `path:"id"`
	Page int64 `query:"page" doc:"One page's links (0: every link of the space)"`
}

type publicLinkInput struct {
	ID   int64 `path:"id"`
	Body spaces.NewPublicLink
}

type publicLinkPath struct {
	ID   int64 `path:"id"`
	Link int64 `path:"link"`
}

type publicLinkIncludeInput struct {
	ID   int64 `path:"id"`
	Link int64 `path:"link"`
	Body spaces.LinkInclude
}

type publicLinkList struct {
	Links []spaces.PublicLink `json:"links"`
}

type setUpInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Use string `json:"use" enum:"family,club,project,class"`
		// ReplaceHome: also publish the use's home page. The one before
		// stays in the page's history.
		ReplaceHome bool `json:"replaceHome,omitempty"`
	}
}

type trashList struct {
	Pages []spaces.TrashedPage `json:"pages"`
}

type pageList struct {
	Pages []spaces.PageInfo `json:"pages"`
}

type pageVersionPath struct {
	ID      int64  `path:"id"`
	Page    int64  `path:"page"`
	Version string `path:"version" maxLength:"20"`
}

type libraryInput struct {
	ID   int64 `path:"id"`
	Body spaces.LibraryEdit
}

type libraryEditInput struct {
	ID   int64 `path:"id"`
	Lib  int64 `path:"lib"`
	Body spaces.LibraryEdit
}

type libPath struct {
	ID  int64 `path:"id"`
	Lib int64 `path:"lib"`
}

type folderQuery struct {
	ID    int64  `path:"id"`
	Lib   int64  `path:"lib"`
	Path  string `query:"path" maxLength:"4096" default:"/"`
	View  int64  `query:"view"`
	Limit int    `query:"limit" minimum:"0" maximum:"5000"`
}

type docQuery struct {
	ID   int64  `path:"id"`
	Lib  int64  `path:"lib"`
	Path string `query:"path" maxLength:"4096" required:"true"`
}

type docSelectionQuery struct {
	ID             int64  `path:"id"`
	Lib            int64  `path:"lib"`
	Path           string `query:"path" maxLength:"4096" required:"true"`
	ExpectedFileID int64  `query:"expectedFileId" minimum:"1" doc:"The selected document, when opened from a listing"`
	ExpectedETag   string `query:"expectedEtag" maxLength:"512" doc:"The document revision selected for review"`
}

type docUploadInput struct {
	ID   int64  `path:"id"`
	Lib  int64  `path:"lib"`
	Path string `query:"path" maxLength:"4096" required:"true"`
	streamBody
}

type docContentInput struct {
	ExpectedFileID int64  `query:"expectedFileId" minimum:"1" doc:"The selected document, when opened from a listing"`
	ExpectedETag   string `query:"expectedEtag" maxLength:"512" doc:"The document revision selected for review"`
	ID             int64  `path:"id"`
	Lib            int64  `path:"lib"`
	Path           string `query:"path" maxLength:"4096" required:"true"`
	Download       bool   `query:"download"`
	AsPDF          bool   `query:"asPdf"`
}

// The engine's request runs without the browser session. Reopen through
// Spaces with the original reader's rights, including approval selection.
func (s *Server) librarySource(ctx context.Context, u files.User, src office.LibrarySource) (io.ReadCloser, files.Node, error) {
	a := spaces.Actor{ID: u.ID, Guest: u.Guest}
	if _, sealed, err := s.spaces.Seen(ctx, a, src.Space, src.Library, src.Path); err != nil || sealed {
		return nil, files.Node{}, fault.NotFound
	}
	return s.spaces.Download(ctx, a, src.Space, src.Library, src.Path, src.File, src.ETag)
}

type docPreviewInput struct {
	ExpectedFileID int64  `query:"expectedFileId" minimum:"1" doc:"The selected document, when opened from a listing"`
	ExpectedETag   string `query:"expectedEtag" maxLength:"512" doc:"The document revision selected for review"`
	ID             int64  `path:"id"`
	Lib            int64  `path:"lib"`
	Path           string `query:"path" maxLength:"4096" required:"true"`
	W              int    `query:"w" minimum:"16" maximum:"4096" default:"256"`
	H              int    `query:"h" minimum:"16" maximum:"4096" default:"256"`
	IfNoneMatch    string `header:"If-None-Match" maxLength:"200"`
}

type docMoveInput struct {
	ID   int64 `path:"id"`
	Lib  int64 `path:"lib"`
	Body struct {
		From           string `json:"from" maxLength:"4096"`
		To             string `json:"to" maxLength:"4096"`
		ExpectedFileID int64  `json:"expectedFileId,omitempty" minimum:"1"`
		ExpectedETag   string `json:"expectedEtag,omitempty" maxLength:"512"`
	}
}

type docApprovalInput struct {
	ID   int64 `path:"id"`
	Lib  int64 `path:"lib"`
	Body struct {
		Path           string `json:"path" maxLength:"4096"`
		Comment        string `json:"comment,omitempty" maxLength:"2000"`
		On             bool   `json:"on,omitempty"`
		ExpectedFileID int64  `json:"expectedFileId,omitempty" minimum:"1"`
		ExpectedETag   string `json:"expectedEtag,omitempty" maxLength:"512"`
	}
}

type docActionInput struct {
	ID   int64 `path:"id"`
	Lib  int64 `path:"lib"`
	Body struct {
		Path    string `json:"path" maxLength:"4096"`
		Comment string `json:"comment,omitempty" maxLength:"2000"`
		// Hold on or off.
		On bool `json:"on,omitempty"`
	}
}

type docValuesInput struct {
	ID   int64 `path:"id"`
	Lib  int64 `path:"lib"`
	Body struct {
		Path string         `json:"path" maxLength:"4096"`
		Data map[string]any `json:"data"`
	}
}

type docVersionInput struct {
	ID   int64 `path:"id"`
	Lib  int64 `path:"lib"`
	Body struct {
		Path    string `json:"path" maxLength:"4096"`
		Version int64  `json:"version"`
	}
}

type columnCreateInput struct {
	ID   int64 `path:"id"`
	Body spaces.NewColumn
}

type columnEditInput struct {
	ID   int64 `path:"id"`
	Col  int64 `path:"col"`
	Body spaces.ColumnEdit
}

type colPath struct {
	ID  int64 `path:"id"`
	Col int64 `path:"col"`
}

type viewCreateInput struct {
	ID   int64 `path:"id"`
	Body spaces.ViewEdit
}

type viewEditInput struct {
	ID   int64 `path:"id"`
	View int64 `path:"view"`
	Body spaces.ViewEdit
}

type viewPath struct {
	ID   int64 `path:"id"`
	View int64 `path:"view"`
}

type listCreateInput struct {
	ID   int64 `path:"id"`
	Body spaces.ListEdit
}

type listEditInput struct {
	ID   int64 `path:"id"`
	List int64 `path:"list"`
	Body spaces.ListEdit
}

type listPath struct {
	ID   int64 `path:"id"`
	List int64 `path:"list"`
}

type itemsQuery struct {
	ID     int64  `path:"id"`
	List   int64  `path:"list"`
	View   int64  `query:"view"`
	Q      string `query:"q" maxLength:"200"`
	Offset int    `query:"offset" minimum:"0" doc:"A jump: the window at this position"`
	After  string `query:"after" maxLength:"4000" doc:"The next window: a window's next"`
	Limit  int    `query:"limit" minimum:"0" maximum:"500"`
}

type itemPath struct {
	ID   int64 `path:"id"`
	List int64 `path:"list"`
	Item int64 `path:"item"`
}

type itemCreateInput struct {
	ID   int64 `path:"id"`
	List int64 `path:"list"`
	Body struct {
		Data map[string]any `json:"data"`
	}
}

type itemEditInput struct {
	ID   int64 `path:"id"`
	List int64 `path:"list"`
	Item int64 `path:"item"`
	Body struct {
		Version int32          `json:"version,omitempty" doc:"The version you edited; 0 to overwrite"`
		Data    map[string]any `json:"data"`
	}
}

type decideInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Approve bool   `json:"approve,omitempty"`
		Comment string `json:"comment,omitempty" maxLength:"2000"`
	}
}

type signOffInput struct {
	ID   int64 `path:"id"`
	Body spaces.SignOff
}

type approvalsOfQuery struct {
	ID     int64  `path:"id"`
	Target string `query:"target" enum:"page,file,item" required:"true"`
	Object int64  `query:"object" required:"true"`
}

type alertInput struct {
	ID   int64 `path:"id"`
	Body spaces.Alert
}

type versionList struct {
	Versions []spaces.PageVersion `json:"versions"`
}

type fileVersions struct {
	Versions []files.Version `json:"versions"`
}

type idOut struct {
	ID int64 `json:"id"`
}

func (s *Server) registerSpaces() {
	tags := []string{"Spaces"}
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Tags: tags, Summary: summary}
	}
	created := func(o huma.Operation) huma.Operation { o.DefaultStatus = 201; return o }
	who := func(ctx context.Context) spaces.Actor { return spaceActor(principal(ctx)) }

	// ---------------------------------------------------------- spaces --
	register(s, op("spaces", http.MethodGet, "/spaces", "The spaces one can read"), Browser,
		func(ctx context.Context, in *spacesQuery) (*body[spacesList], error) {
			list, count, err := s.spaces.MineWithReviewCount(ctx, who(ctx))
			if err != nil {
				return nil, err
			}
			res := spacesList{Spaces: []spaces.Space{}}
			for _, x := range list {
				if in.Q == "" || strings.Contains(strings.ToLower(x.Title), strings.ToLower(in.Q)) {
					res.Spaces = append(res.Spaces, x)
				}
			}
			res.Approvals = count
			return out(res, nil)
		})
	register(s, created(op("space-create", http.MethodPost, "/spaces", "Make a communication space")), Member,
		func(ctx context.Context, in *body[spaces.NewSpace]) (*body[spaces.Space], error) {
			return out(s.spaces.Create(ctx, who(ctx), in.Body))
		})
	register(s, op("space-at", http.MethodGet, "/space-at/{slug}", "A space by its address, with its hub and home page"), Browser,
		func(ctx context.Context, in *slugPath) (*body[spaces.Home], error) {
			return out(s.spaces.At(ctx, who(ctx), in.Slug))
		})
	register(s, op("space-join", http.MethodPost, "/space-at/{slug}/join", "Ask a space's managers to be let in; the answer is the same whether or not the space exists"), Member,
		func(ctx context.Context, in *slugPath) (*struct{}, error) {
			return nil, s.spaces.AskToJoin(ctx, who(ctx), in.Slug)
		})
	register(s, op("space-of-team", http.MethodGet, "/space-of-team/{team}", "A team's space"), Browser,
		func(ctx context.Context, in *teamSpacePath) (*body[spaces.Space], error) {
			return out(s.spaces.SpaceOfTeam(ctx, who(ctx), in.Team))
		})
	register(s, op("space", http.MethodGet, "/spaces/{id}", "One space"), Browser,
		func(ctx context.Context, in *idPath) (*body[spaces.Space], error) {
			return out(s.spaces.Get(ctx, who(ctx), in.ID))
		})
	register(s, op("space-update", http.MethodPut, "/spaces/{id}", "Change a space's settings (full control)"), Browser,
		func(ctx context.Context, in *spaceEditInput) (*body[spaces.Space], error) {
			return out(s.spaces.Update(ctx, who(ctx), in.ID, in.Body))
		})
	register(s, op("space-delete", http.MethodDelete, "/spaces/{id}", "Delete a communication space (full control)"), Browser,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.spaces.Delete(ctx, who(ctx), in.ID)
		})
	register(s, op("space-hubs", http.MethodGet, "/spaces/hubs", "Hubs one can join"), Browser,
		func(ctx context.Context, _ *empty) (*body[spacesList], error) {
			list, err := s.spaces.Hubs(ctx, who(ctx))
			return out(spacesList{Spaces: list}, err)
		})
	register(s, op("spaces-in-files", http.MethodGet, "/spaces/in-files", "One's spaces with their libraries' folders in Files"), Browser,
		func(ctx context.Context, _ *empty) (*body[struct {
			Spaces []spaces.InFiles `json:"spaces"`
		}], error) {
			list, err := s.spaces.SpacesInFiles(ctx, who(ctx))
			return out(struct {
				Spaces []spaces.InFiles `json:"spaces"`
			}{list}, err)
		})
	register(s, op("space-contents", http.MethodGet, "/spaces/{id}/contents", "A space's libraries, lists and pages"), Browser,
		func(ctx context.Context, in *idPath) (*body[spaces.Contents], error) {
			return out(s.spaces.Contents(ctx, who(ctx), in.ID))
		})
	register(s, op("space-search", http.MethodGet, "/spaces/{id}/search", "Search a space"), Browser,
		func(ctx context.Context, in *searchQuery) (*body[struct {
			Hits []spaces.SpaceHit `json:"hits"`
		}], error) {
			hits, err := s.spaces.Search(ctx, who(ctx), in.ID, in.Q)
			return out(struct {
				Hits []spaces.SpaceHit `json:"hits"`
			}{hits}, err)
		})
	register(s, op("space-members", http.MethodGet, "/spaces/{id}/members", "Who is in a space: its people with their roles, and the grants that put them there"), Browser,
		func(ctx context.Context, in *idPath) (*body[spaces.MemberList], error) {
			return out(s.spaces.Members(ctx, who(ctx), in.ID))
		})
	register(s, op("space-join-requests", http.MethodGet, "/spaces/{id}/join-requests", "Who asks to join a space (full control)"), Browser,
		func(ctx context.Context, in *idPath) (*body[joinRequestList], error) {
			l, err := s.spaces.JoinRequests(ctx, who(ctx), in.ID)
			return out(joinRequestList{l}, err)
		})
	register(s, op("space-join-decide", http.MethodPost, "/spaces/{id}/join-requests/{user}", "Let someone who asked into a space, or decline (full control)"), Browser,
		func(ctx context.Context, in *joinDecideInput) (*struct{}, error) {
			return nil, s.spaces.DecideJoin(ctx, who(ctx), in.ID, in.User, in.Body.Approve, in.Body.Level)
		})
	register(s, op("space-permissions", http.MethodGet, "/spaces/{id}/permissions", "Who may do what with a space or part of it (full control)"), Browser,
		func(ctx context.Context, in *permsQuery) (*body[spaces.Permissions], error) {
			return out(s.spaces.Permissions(ctx, who(ctx), in.ID, spaces.Object{Kind: in.Kind, ID: in.Object, ListID: in.ListID}))
		})
	register(s, op("space-permissions-set", http.MethodPut, "/spaces/{id}/permissions", "Inherit permissions again, or set them (full control)"), Browser,
		func(ctx context.Context, in *permsInput) (*body[spaces.Permissions], error) {
			return out(s.spaces.SetPermissions(ctx, who(ctx), in.ID, in.Body.Object, in.Body.Inherits, in.Body.Before, in.Body.Grants))
		})
	register(s, op("spaces-news", http.MethodGet, "/spaces/news", "Published news: every space's, one space's or a hub's"), Browser,
		func(ctx context.Context, in *newsQuery) (*body[struct {
			News []spaces.NewsItem `json:"news"`
		}], error) {
			n, err := s.spaces.News(ctx, who(ctx), in.Scope, in.Space, in.Limit)
			return out(struct {
				News []spaces.NewsItem `json:"news"`
			}{n}, err)
		})

	// ---------------------------------------------------------- pages --
	register(s, op("space-pages", http.MethodGet, "/spaces/{id}/pages", "A space's pages"), Browser,
		func(ctx context.Context, in *pagesQuery) (*body[struct {
			Pages []spaces.PageInfo `json:"pages"`
		}], error) {
			p, err := s.spaces.Pages(ctx, who(ctx), in.ID, in.Kind)
			return out(struct {
				Pages []spaces.PageInfo `json:"pages"`
			}{p}, err)
		})
	register(s, created(op("space-page-create", http.MethodPost, "/spaces/{id}/pages", "Make a page, news post or wiki page (editors)")), Browser,
		func(ctx context.Context, in *pageCreateInput) (*body[spaces.Page], error) {
			return out(s.spaces.CreatePage(ctx, who(ctx), in.ID, in.Body))
		})
	register(s, op("space-page", http.MethodGet, "/spaces/{id}/pages/{page}", "A page as one may see it"), Browser,
		func(ctx context.Context, in *pagePath) (*body[spaces.Page], error) {
			return out(s.spaces.Page(ctx, who(ctx), in.ID, in.Page))
		})
	register(s, op("space-page-at", http.MethodGet, "/spaces/{id}/page-at/{slug}", "A page by its address"), Browser,
		func(ctx context.Context, in *pageSlugPath) (*body[spaces.Page], error) {
			return out(s.spaces.PageAt(ctx, who(ctx), in.ID, in.Slug))
		})
	register(s, op("space-page-save", http.MethodPut, "/spaces/{id}/pages/{page}", "Save a page as a new draft version (editors)"), Browser,
		func(ctx context.Context, in *pageSaveInput) (*body[spaces.Page], error) {
			return out(s.spaces.SavePage(ctx, who(ctx), in.ID, in.Page, in.Body))
		})
	register(s, op("space-page-publish", http.MethodPost, "/spaces/{id}/pages/{page}/publish", "Publish a page, or submit it for approval"), Browser,
		func(ctx context.Context, in *pagePublishInput) (*body[spaces.Page], error) {
			return out(s.spaces.PublishPage(ctx, who(ctx), in.ID, in.Page, in.Body.Comment))
		})
	register(s, op("space-page-home", http.MethodPost, "/spaces/{id}/pages/{page}/home", "Make a page the space's home (full control)"), Browser,
		func(ctx context.Context, in *pagePath) (*empty, error) {
			return &empty{}, s.spaces.SetHome(ctx, who(ctx), in.ID, in.Page)
		})
	register(s, op("space-page-delete", http.MethodDelete, "/spaces/{id}/pages/{page}", "Delete a page (editors)"), Browser,
		func(ctx context.Context, in *pagePath) (*empty, error) {
			return &empty{}, s.spaces.DeletePage(ctx, who(ctx), in.ID, in.Page)
		})
	register(s, op("space-page-versions", http.MethodGet, "/spaces/{id}/pages/{page}/versions", "A page's versions (editors)"), Browser,
		func(ctx context.Context, in *pagePath) (*body[versionList], error) {
			v, err := s.spaces.PageVersions(ctx, who(ctx), in.ID, in.Page)
			return out(versionList{v}, err)
		})
	register(s, op("space-page-version", http.MethodGet, "/spaces/{id}/pages/{page}/versions/{version}", "One version of a page (editors)"), Browser,
		func(ctx context.Context, in *pageVersionPath) (*body[spaces.PageVersion], error) {
			return out(s.spaces.PageVersion(ctx, who(ctx), in.ID, in.Page, in.Version))
		})
	register(s, op("space-page-restore", http.MethodPost, "/spaces/{id}/pages/{page}/versions/{version}/restore", "Restore a version as the newest draft (editors)"), Browser,
		func(ctx context.Context, in *pageVersionPath) (*body[spaces.Page], error) {
			return out(s.spaces.RestorePageVersion(ctx, who(ctx), in.ID, in.Page, in.Version))
		})

	register(s, op("space-page-look", http.MethodPut, "/spaces/{id}/pages/{page}/look", "Set a page's emoji, and whether a wiki page is a template (editors)"), Browser,
		func(ctx context.Context, in *pageLookInput) (*body[spaces.Page], error) {
			return out(s.spaces.SetPageLook(ctx, who(ctx), in.ID, in.Page, in.Body))
		})
	register(s, op("space-page-move", http.MethodPost, "/spaces/{id}/pages/{page}/move", "Move a wiki page in the tree: its parent and place (editors)"), Browser,
		func(ctx context.Context, in *pageMoveInput) (*body[pageList], error) {
			p, err := s.spaces.MovePage(ctx, who(ctx), in.ID, in.Page, in.Body)
			return out(pageList{p}, err)
		})
	register(s, withBytes("The page", []string{"text/markdown", "application/pdf"}, op("space-page-export", http.MethodGet, "/spaces/{id}/pages/{page}/export", "A page as Markdown or PDF, with a wiki page's subpages if asked")), Browser,
		func(ctx context.Context, in *pageExportInput) (*huma.StreamResponse, error) {
			title, md, err := s.spaces.ExportPage(ctx, who(ctx), in.ID, in.Page, in.Subpages)
			if err != nil {
				return nil, err
			}
			data, ctype, name := []byte(md), "text/markdown; charset=utf-8", title+".md"
			if in.Format == "pdf" {
				if s.documents == nil || !s.documents.Enabled() {
					return nil, fault.New(503, "pdf_off", "PDF export is not available")
				}
				p, err := s.documents.FromMarkdown(ctx, files.User{ID: who(ctx).ID, Guest: who(ctx).Guest}, "/", data)
				if err != nil {
					return nil, err
				}
				data, ctype, name = p.Data, "application/pdf", title+".pdf"
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", ctype)
				hctx.SetHeader("Content-Disposition", contentDisposition("attachment", name))
				hctx.SetHeader("Content-Length", strconv.Itoa(len(data)))
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(data)
			}}, nil
		})
	register(s, op("space-trash", http.MethodGet, "/spaces/{id}/trash", "Deleted pages, kept for 30 days (editors)"), Browser,
		func(ctx context.Context, in *idPath) (*body[trashList], error) {
			t, err := s.spaces.Trash(ctx, who(ctx), in.ID)
			return out(trashList{t}, err)
		})
	register(s, op("space-trash-restore", http.MethodPost, "/spaces/{id}/trash/{page}/restore", "Bring a deleted page back, with the pages deleted with it (editors)"), Browser,
		func(ctx context.Context, in *pagePath) (*empty, error) {
			return &empty{}, s.spaces.RestorePage(ctx, who(ctx), in.ID, in.Page)
		})
	register(s, op("space-trash-purge", http.MethodDelete, "/spaces/{id}/trash/{page}", "Delete a page in the trash for good (full control)"), Browser,
		func(ctx context.Context, in *pagePath) (*empty, error) {
			return &empty{}, s.spaces.PurgePage(ctx, who(ctx), in.ID, in.Page)
		})

	register(s, op("space-set-up-plan", http.MethodGet, "/spaces/{id}/set-up", "What each use would add to a space, and what of it is there (full control)"), Browser,
		func(ctx context.Context, in *idPath) (*body[spaces.SetUpPlan], error) {
			return out(s.spaces.SetUpPlan(ctx, who(ctx), in.ID))
		})
	register(s, op("space-set-up", http.MethodPost, "/spaces/{id}/set-up", "Make a space ready for a use, adding what is missing: a family, club, project or class (full control)"), Browser,
		func(ctx context.Context, in *setUpInput) (*body[spaces.Space], error) {
			return out(s.spaces.SetUp(ctx, who(ctx), in.ID, in.Body.Use, in.Body.ReplaceHome))
		})

	// ------------------------------------------ published to the web --
	register(s, op("space-public-links", http.MethodGet, "/spaces/{id}/public-links", "Public links of a space, or of one page (those who may publish it)"), Browser,
		func(ctx context.Context, in *publicLinksQuery) (*body[publicLinkList], error) {
			l, err := s.spaces.PublicLinks(ctx, who(ctx), in.ID, in.Page)
			return out(publicLinkList{l}, err)
		})
	register(s, created(op("space-public-link-create", http.MethodPost, "/spaces/{id}/public-links", "Publish a space, its wiki or a page to the web: a read-only link")), Browser,
		func(ctx context.Context, in *publicLinkInput) (*body[spaces.PublicLink], error) {
			return out(s.spaces.Publish(ctx, who(ctx), in.ID, in.Body))
		})
	register(s, op("space-public-link-include", http.MethodPut, "/spaces/{id}/public-links/{link}", "Choose what a whole space's public link includes: news, a folder, the home's tables"), Browser,
		func(ctx context.Context, in *publicLinkIncludeInput) (*body[spaces.PublicLink], error) {
			return out(s.spaces.SetLinkInclude(ctx, who(ctx), in.ID, in.Link, in.Body))
		})
	register(s, op("space-public-link-parts", http.MethodGet, "/spaces/{id}/public-link-parts", "What a whole space's public link may include: its libraries and the home's tables"), Browser,
		func(ctx context.Context, in *idPath) (*body[spaces.LinkParts], error) {
			return out(s.spaces.PublicLinkParts(ctx, who(ctx), in.ID))
		})
	register(s, op("space-public-link-delete", http.MethodDelete, "/spaces/{id}/public-links/{link}", "Take a public link down"), Browser,
		func(ctx context.Context, in *publicLinkPath) (*empty, error) {
			return &empty{}, s.spaces.Unpublish(ctx, who(ctx), in.ID, in.Link)
		})

	// ------------------------------------------------------ libraries --
	register(s, created(op("space-library-create", http.MethodPost, "/spaces/{id}/libraries", "Make a document library (full control)")), Browser,
		func(ctx context.Context, in *libraryInput) (*body[spaces.Library], error) {
			return out(s.spaces.CreateLibrary(ctx, who(ctx), in.ID, in.Body))
		})
	register(s, op("space-library-update", http.MethodPut, "/spaces/{id}/libraries/{lib}", "Change a library's settings (full control)"), Browser,
		func(ctx context.Context, in *libraryEditInput) (*body[spaces.Library], error) {
			return out(s.spaces.UpdateLibrary(ctx, who(ctx), in.ID, in.Lib, in.Body))
		})
	register(s, op("space-library-delete", http.MethodDelete, "/spaces/{id}/libraries/{lib}", "Delete a library and its files (full control)"), Browser,
		func(ctx context.Context, in *libPath) (*empty, error) {
			return &empty{}, s.spaces.DeleteLibrary(ctx, who(ctx), in.ID, in.Lib)
		})
	register(s, op("space-library", http.MethodGet, "/spaces/{id}/libraries/{lib}", "A folder of a library through a view"), Browser,
		func(ctx context.Context, in *folderQuery) (*body[spaces.Folder], error) {
			return out(s.spaces.Folder(ctx, who(ctx), in.ID, in.Lib, in.Path, in.View, in.Limit))
		})
	register(s, op("space-doc", http.MethodGet, "/spaces/{id}/libraries/{lib}/doc", "One file or folder with its columns and state"), Browser,
		func(ctx context.Context, in *docSelectionQuery) (*body[spaces.Doc], error) {
			d, err := s.spaces.Doc(ctx, who(ctx), in.ID, in.Lib, in.Path)
			if err == nil && ((in.ExpectedFileID != 0 && d.ID != in.ExpectedFileID) ||
				(in.ExpectedETag != "" && d.ReviewETag != in.ExpectedETag)) {
				return nil, fault.NotFound
			}
			return out(d, err)
		})
	register(s, op("space-doc-upload", http.MethodPut, "/spaces/{id}/libraries/{lib}/content", "Upload a file (editors)"), Browser,
		func(ctx context.Context, in *docUploadInput) (*body[spaces.Doc], error) {
			return out(s.spaces.Upload(ctx, who(ctx), in.ID, in.Lib, in.Path, in.body, in.size))
		})
	register(s, withBytes("The file, with its own media type", []string{"application/octet-stream"}, op("space-doc-download", http.MethodGet, "/spaces/{id}/libraries/{lib}/content", "A file's content")), Browser,
		func(ctx context.Context, in *docContentInput) (*huma.StreamResponse, error) {
			r, n, err := s.spaces.Download(ctx, who(ctx), in.ID, in.Lib, in.Path, in.ExpectedFileID, in.ExpectedETag)
			if err != nil {
				return nil, err
			}
			variant := "file"
			if in.AsPDF {
				r.Close()
				if current, sealed, err := s.spaces.Seen(ctx, who(ctx), in.ID, in.Lib, in.Path); err != nil || current.ID != n.ID || sealed {
					return nil, fault.NotFound
				}
				pdf, err := s.office.LibraryPDF(ctx, fuser(principal(ctx)), n, in.ID, in.Lib)
				if err != nil {
					return nil, err
				}
				// Taken whole before it is sent: the conversion keeps one of
				// the engine's few places until it is read, which must not
				// wait for the reader's line.
				tmp, size, err := spool(pdf, pdfops.MaxInput, office.ErrConvertTooLarge)
				pdf.Close()
				if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
					err = office.ErrConvertTimeout
				}
				if err != nil {
					return nil, err
				}
				os.Remove(tmp.Name()) // Gone once it is closed.
				r = tmp
				n.Name, n.Mime, n.Size = n.Name+".pdf", "application/pdf", size
				variant = "library-pdf"
			}
			action := readaudit.Opened
			if in.Download {
				action = readaudit.Downloaded
			}
			// Under a policy that marks views, a file the person only
			// reads is handed out marked (watermark.go).
			if m := markOfViewer(principal(ctx), n, time.Now()); m != nil {
				seen, encrypted, err := s.spaces.Seen(ctx, who(ctx), in.ID, in.Lib, in.Path)
				if err != nil || seen.ID != n.ID || (in.AsPDF && encrypted) {
					r.Close()
					return nil, fault.NotFound
				}
				sealed := func() bool { return encrypted }
				c, ok, err := s.marked(ctx, n, m, variant, n.Mime, sealed, func() (io.ReadCloser, error) { return r, nil })
				if err != nil || ok {
					r.Close()
				}
				if err != nil {
					return nil, err
				}
				if ok {
					s.reads.File(ctx, principal(ctx).User.ID, n.ID, n.Name, action)
					return serveMarked(c, dispositionOf(in.Download), markedName(n.Name, n.Mime, c.Type)), nil
				}
			}
			s.reads.File(ctx, principal(ctx).User.ID, n.ID, n.Name, action)
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				defer r.Close()
				kind := "inline"
				if in.Download {
					kind = "attachment"
				}
				hctx.SetHeader("Content-Type", n.Mime)
				hctx.SetHeader("Content-Disposition", contentDisposition(kind, n.Name))
				hctx.SetHeader("Content-Length", strconv.FormatInt(n.Size, 10))
				hctx.SetHeader("Cache-Control", "private, no-store")
				hctx.SetHeader("Content-Security-Policy", "default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'; sandbox")
				hctx.SetStatus(http.StatusOK)
				_, _ = io.Copy(hctx.BodyWriter(), r)
			}}, nil
		})
	register(s, withBytes("The thumbnail", []string{"image/*"}, op("space-doc-preview", http.MethodGet, "/spaces/{id}/libraries/{lib}/preview", "A file's thumbnail")), Browser,
		func(ctx context.Context, in *docPreviewInput) (*huma.StreamResponse, error) {
			data, ctype, etag, err := s.spaces.Preview(ctx, who(ctx), in.ID, in.Lib, in.Path, in.W, in.H, in.ExpectedFileID, in.ExpectedETag)
			if errors.Is(err, files.ErrNoPreview) {
				// As Files answers: a file without a picture is not an error.
				return nil, fault.New(404, "no_preview", "No preview")
			}
			if err != nil {
				return nil, err
			}
			tag := `"` + etag + "-" + strconv.Itoa(files.PreviewSize(in.W)) + `"`
			if viewsMarked(principal(ctx)) {
				n, sealed, err := s.spaces.Seen(ctx, who(ctx), in.ID, in.Lib, in.Path)
				if err != nil {
					return nil, err
				}
				if in.ExpectedFileID != 0 && n.ID != in.ExpectedFileID {
					return nil, fault.NotFound
				}
				if m := markOfViewer(principal(ctx), n, time.Now()); m != nil {
					if data, err = s.markedPreview(ctx, n, m, data, ctype, etag, in.W, func() bool { return sealed }); err != nil {
						return nil, err
					}
					tag = ""
				}
			}
			return previewResponse(data, ctype, tag, in.IfNoneMatch, "private, no-cache"), nil
		})
	register(s, created(op("space-doc-folder", http.MethodPost, "/spaces/{id}/libraries/{lib}/folders", "Make a folder (editors)")), Browser,
		func(ctx context.Context, in *docActionInput) (*body[spaces.Doc], error) {
			return out(s.spaces.Mkdir(ctx, who(ctx), in.ID, in.Lib, in.Body.Path))
		})
	register(s, op("space-doc-move", http.MethodPost, "/spaces/{id}/libraries/{lib}/move", "Rename or move within the library (editors)"), Browser,
		func(ctx context.Context, in *docMoveInput) (*body[spaces.Doc], error) {
			return out(s.spaces.Move(ctx, who(ctx), in.ID, in.Lib, in.Body.From, in.Body.To, in.Body.ExpectedFileID, in.Body.ExpectedETag))
		})
	register(s, op("space-doc-delete", http.MethodDelete, "/spaces/{id}/libraries/{lib}/content", "Delete to the library's trash (editors)"), Browser,
		func(ctx context.Context, in *docSelectionQuery) (*empty, error) {
			return &empty{}, s.spaces.DeleteDoc(ctx, who(ctx), in.ID, in.Lib, in.Path, in.ExpectedFileID, in.ExpectedETag)
		})
	register(s, op("space-doc-values", http.MethodPut, "/spaces/{id}/libraries/{lib}/values", "Set a file's column values (editors)"), Browser,
		func(ctx context.Context, in *docValuesInput) (*body[spaces.Doc], error) {
			return out(s.spaces.SetValues(ctx, who(ctx), in.ID, in.Lib, in.Body.Path, in.Body.Data))
		})
	register(s, op("space-doc-checkout", http.MethodPost, "/spaces/{id}/libraries/{lib}/checkout", "Check a file out (editors)"), Browser,
		func(ctx context.Context, in *docActionInput) (*body[spaces.Doc], error) {
			return out(s.spaces.CheckOut(ctx, who(ctx), in.ID, in.Lib, in.Body.Path))
		})
	register(s, op("space-doc-checkin", http.MethodPost, "/spaces/{id}/libraries/{lib}/checkin", "Check a file in with a comment"), Browser,
		func(ctx context.Context, in *docActionInput) (*body[spaces.Doc], error) {
			return out(s.spaces.CheckIn(ctx, who(ctx), in.ID, in.Lib, in.Body.Path, in.Body.Comment))
		})
	register(s, op("space-doc-discard", http.MethodPost, "/spaces/{id}/libraries/{lib}/discard", "Discard a check-out: the file as it was"), Browser,
		func(ctx context.Context, in *docActionInput) (*body[spaces.Doc], error) {
			return out(s.spaces.DiscardCheckOut(ctx, who(ctx), in.ID, in.Lib, in.Body.Path))
		})
	register(s, op("space-doc-approve", http.MethodPost, "/spaces/{id}/libraries/{lib}/approve", "Approve (on) or reject a pending file (full control)"), Browser,
		func(ctx context.Context, in *docApprovalInput) (*body[spaces.Doc], error) {
			return out(s.spaces.Approve(ctx, who(ctx), in.ID, in.Lib, in.Body.Path, in.Body.On, in.Body.Comment, in.Body.ExpectedFileID, in.Body.ExpectedETag))
		})
	register(s, op("space-doc-hold", http.MethodPost, "/spaces/{id}/libraries/{lib}/hold", "Put on hold (on) or release (full control)"), Browser,
		func(ctx context.Context, in *docActionInput) (*body[spaces.Doc], error) {
			return out(s.spaces.SetHold(ctx, who(ctx), in.ID, in.Lib, in.Body.Path, in.Body.On))
		})
	register(s, op("space-doc-versions", http.MethodGet, "/spaces/{id}/libraries/{lib}/versions", "A file's versions (editors)"), Browser,
		func(ctx context.Context, in *docQuery) (*body[fileVersions], error) {
			v, err := s.spaces.Versions(ctx, who(ctx), in.ID, in.Lib, in.Path)
			return out(fileVersions{v}, err)
		})
	register(s, op("space-doc-restore", http.MethodPost, "/spaces/{id}/libraries/{lib}/restore", "Restore a file's version (editors)"), Browser,
		func(ctx context.Context, in *docVersionInput) (*body[spaces.Doc], error) {
			return out(s.spaces.RestoreVersion(ctx, who(ctx), in.ID, in.Lib, in.Body.Path, in.Body.Version))
		})

	// ------------------------------------------------ columns and views --
	register(s, created(op("space-column-create", http.MethodPost, "/spaces/{id}/columns", "Add a column to a list or library (full control)")), Browser,
		func(ctx context.Context, in *columnCreateInput) (*body[cols.Column], error) {
			return out(s.spaces.CreateColumn(ctx, who(ctx), in.ID, in.Body))
		})
	register(s, op("space-column-update", http.MethodPut, "/spaces/{id}/columns/{col}", "Change a column (full control)"), Browser,
		func(ctx context.Context, in *columnEditInput) (*body[cols.Column], error) {
			return out(s.spaces.UpdateColumn(ctx, who(ctx), in.ID, in.Col, in.Body))
		})
	register(s, op("space-column-delete", http.MethodDelete, "/spaces/{id}/columns/{col}", "Remove a column and its values (full control)"), Browser,
		func(ctx context.Context, in *colPath) (*empty, error) {
			return &empty{}, s.spaces.DeleteColumn(ctx, who(ctx), in.ID, in.Col)
		})
	register(s, created(op("space-view-create", http.MethodPost, "/spaces/{id}/views", "Make a view (full control)")), Browser,
		func(ctx context.Context, in *viewCreateInput) (*body[spaces.SpaceView], error) {
			return out(s.spaces.SaveView(ctx, who(ctx), in.ID, 0, in.Body))
		})
	register(s, op("space-view-update", http.MethodPut, "/spaces/{id}/views/{view}", "Change a view (full control)"), Browser,
		func(ctx context.Context, in *viewEditInput) (*body[spaces.SpaceView], error) {
			return out(s.spaces.SaveView(ctx, who(ctx), in.ID, in.View, in.Body))
		})
	register(s, op("space-view-delete", http.MethodDelete, "/spaces/{id}/views/{view}", "Delete a view (full control)"), Browser,
		func(ctx context.Context, in *viewPath) (*empty, error) {
			return &empty{}, s.spaces.DeleteView(ctx, who(ctx), in.ID, in.View)
		})

	// ---------------------------------------------------------- lists --
	register(s, created(op("space-list-create", http.MethodPost, "/spaces/{id}/lists", "Make a list (full control)")), Browser,
		func(ctx context.Context, in *listCreateInput) (*body[spaces.ListInfo], error) {
			return out(s.spaces.CreateList(ctx, who(ctx), in.ID, in.Body))
		})
	register(s, op("space-list-update", http.MethodPut, "/spaces/{id}/lists/{list}", "Change a list's settings (full control)"), Browser,
		func(ctx context.Context, in *listEditInput) (*body[spaces.ListInfo], error) {
			return out(s.spaces.UpdateList(ctx, who(ctx), in.ID, in.List, in.Body))
		})
	register(s, op("space-list-delete", http.MethodDelete, "/spaces/{id}/lists/{list}", "Delete a list and its items (full control)"), Browser,
		func(ctx context.Context, in *listPath) (*empty, error) {
			return &empty{}, s.spaces.DeleteList(ctx, who(ctx), in.ID, in.List)
		})
	register(s, op("space-list", http.MethodGet, "/spaces/{id}/lists/{list}", "A list through a view: a page of items"), Browser,
		func(ctx context.Context, in *itemsQuery) (*body[spaces.ListPage], error) {
			return out(s.spaces.Items(ctx, who(ctx), in.ID, in.List, spaces.ItemQuery{ViewID: in.View, Q: in.Q, Offset: in.Offset, After: in.After, Limit: in.Limit}))
		})
	register(s, op("space-list-form", http.MethodGet, "/spaces/{id}/lists/{list}/form", "A list's form"), Browser,
		func(ctx context.Context, in *listPath) (*body[spaces.FormView], error) {
			return out(s.spaces.Form(ctx, who(ctx), in.ID, in.List))
		})
	register(s, created(op("space-item-create", http.MethodPost, "/spaces/{id}/lists/{list}/items", "Add an item")), Browser,
		func(ctx context.Context, in *itemCreateInput) (*body[spaces.Item], error) {
			return out(s.spaces.CreateItem(ctx, who(ctx), in.ID, in.List, in.Body.Data))
		})
	register(s, op("space-item", http.MethodGet, "/spaces/{id}/lists/{list}/items/{item}", "One item"), Browser,
		func(ctx context.Context, in *itemPath) (*body[spaces.Item], error) {
			return out(s.spaces.Item(ctx, who(ctx), in.ID, in.List, in.Item))
		})
	register(s, op("space-item-update", http.MethodPatch, "/spaces/{id}/lists/{list}/items/{item}", "Change an item's values"), Browser,
		func(ctx context.Context, in *itemEditInput) (*body[spaces.Item], error) {
			return out(s.spaces.UpdateItem(ctx, who(ctx), in.ID, in.List, in.Item, in.Body.Version, in.Body.Data))
		})
	register(s, op("space-item-delete", http.MethodDelete, "/spaces/{id}/lists/{list}/items/{item}", "Delete an item"), Browser,
		func(ctx context.Context, in *itemPath) (*empty, error) {
			return &empty{}, s.spaces.DeleteItem(ctx, who(ctx), in.ID, in.List, in.Item)
		})
	register(s, op("space-item-versions", http.MethodGet, "/spaces/{id}/lists/{list}/items/{item}/versions", "An item's earlier versions"), Browser,
		func(ctx context.Context, in *itemPath) (*body[struct {
			Versions []spaces.ItemVersion `json:"versions"`
		}], error) {
			v, err := s.spaces.ItemVersions(ctx, who(ctx), in.ID, in.List, in.Item)
			return out(struct {
				Versions []spaces.ItemVersion `json:"versions"`
			}{v}, err)
		})

	// ------------------------------------------------------ workflows --
	register(s, op("spaces-approvals", http.MethodGet, "/space-approvals", "What one is asked to approve, and asked for"), Browser,
		func(ctx context.Context, _ *empty) (*body[struct {
			Approvals []spaces.Approval `json:"approvals"`
		}], error) {
			a, err := s.spaces.Approvals(ctx, who(ctx))
			return out(struct {
				Approvals []spaces.Approval `json:"approvals"`
			}{a}, err)
		})
	register(s, op("spaces-approval-decide", http.MethodPost, "/space-approvals/{id}/decide", "Approve or reject (an approver)"), Browser,
		func(ctx context.Context, in *decideInput) (*empty, error) {
			return &empty{}, s.spaces.Decide(ctx, who(ctx), in.ID, in.Body.Approve, in.Body.Comment)
		})
	register(s, op("spaces-approval-cancel", http.MethodPost, "/space-approvals/{id}/cancel", "Withdraw an approval (its requester or the space's owners)"), Browser,
		func(ctx context.Context, in *idPath) (*empty, error) {
			return &empty{}, s.spaces.Cancel(ctx, who(ctx), in.ID)
		})
	register(s, created(op("space-signoff", http.MethodPost, "/spaces/{id}/signoffs", "Ask people to sign off a file or item")), Browser,
		func(ctx context.Context, in *signOffInput) (*body[idOut], error) {
			id, err := s.spaces.RequestSignOff(ctx, who(ctx), in.ID, in.Body)
			return out(idOut{id}, err)
		})
	register(s, op("space-approvals-of", http.MethodGet, "/spaces/{id}/approvals", "The approvals of a page, file or item"), Browser,
		func(ctx context.Context, in *approvalsOfQuery) (*body[struct {
			Approvals []spaces.Approval `json:"approvals"`
		}], error) {
			a, err := s.spaces.ApprovalsOf(ctx, who(ctx), in.ID, in.Target, in.Object)
			return out(struct {
				Approvals []spaces.Approval `json:"approvals"`
			}{a}, err)
		})
	register(s, op("space-alerts", http.MethodGet, "/spaces/{id}/alerts", "One's alerts on a space"), Browser,
		func(ctx context.Context, in *idPath) (*body[struct {
			Alerts []spaces.Alert `json:"alerts"`
		}], error) {
			a, err := s.spaces.Alerts(ctx, who(ctx), in.ID)
			return out(struct {
				Alerts []spaces.Alert `json:"alerts"`
			}{a}, err)
		})
	register(s, op("space-alert-set", http.MethodPut, "/spaces/{id}/alerts", "Be told of changes to a list or library, or stop"), Browser,
		func(ctx context.Context, in *alertInput) (*empty, error) {
			return &empty{}, s.spaces.SetAlert(ctx, who(ctx), in.ID, in.Body)
		})
}
