package httpapi

import (
	"context"
	"hearth/internal/readaudit"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/index"
	"hearth/internal/index/filesrc"
	"hearth/internal/reader"
	"hearth/internal/searchpage"
	"hearth/internal/signals"
)

// The content index's API (internal/index): the search the header's
// search box asks for "in contents", the admins' settings and state, and
// a person's folders kept out. Search is Member, as the Copilot is.

// opened counts a file (or Notes page) a person opened to look at, for
// the search's personal ranking (internal/signals): memory only, so the
// viewers' routes that call it wait for nothing. Only after the open
// succeeded, so nothing is counted that the person may not read.
func (s *Server) opened(ctx context.Context, p *Principal, fileID int64, err error) {
	if err == nil && fileID != 0 {
		s.signals.Note(p.User.ID, signals.KindFile, strconv.FormatInt(fileID, 10), signals.Open)
		// The organisation's audit of reads (memory only; O6).
		s.reads.File(ctx, p.User.ID, fileID, "", readaudit.Opened)
	}
}

// viewer is the signed-in person as the index's sources see them.
func viewer(p *Principal) index.Viewer {
	return index.Viewer{ID: p.User.ID, Files: fuser(p)}
}

type indexSearchInput struct {
	Q       string    `query:"q" minLength:"1" maxLength:"500"`
	Kind    string    `query:"kind" enum:"file,note,mail,event,task,contact,page,row," doc:"Only one kind of thing"`
	Without []string  `query:"without" maxItems:"8" enum:"file,note,mail,event,task,contact,page,row" doc:"Every kind but these, comma-separated (the header's In contents leaves mail, events and contacts to their own groups)"`
	Folder  string    `query:"folder" maxLength:"4000" doc:"Only inside this folder of yours"`
	Limit   int       `query:"limit" minimum:"1" maximum:"50" default:"10"`
	After   time.Time `query:"after" doc:"Only what is dated after this moment"`
	Match   string    `query:"match" enum:"both,words,meaning," doc:"Which finders: both (default), words only, meaning only"`
	Paged   bool      `query:"paged" doc:"Paged through (the search's group view): every page ranks the same, deeper lists"`
	Cursor  string    `query:"cursor" maxLength:"200" doc:"The next page of a paged search: the answer's next, as it was"`
}

// indexSearchPage is a page of hits; next asks for the page after it.
type indexSearchPage struct {
	index.Result
	Next string `json:"next,omitempty"`
}

type indexSearchOutput struct{ Body indexSearchPage }

type indexStatusOutput struct{ Body index.Status }

type indexSettingsInput struct{ Body index.Settings }

type indexExcludedOutput struct {
	Body struct {
		Folders []filesrc.Excluded `json:"folders"`
	}
}

type indexExcludeInput struct {
	Body struct {
		Path string `json:"path" minLength:"1" maxLength:"4000"`
	}
}

type indexExcludedPath struct {
	ID int64 `path:"id"`
}

func (s *Server) registerIndex() {
	tags := []string{"Search index"}
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Tags: tags, Summary: summary}
	}
	register(s, op("index-search", http.MethodGet, "/index/search", "Search the contents of everything you can read"), Member,
		func(ctx context.Context, in *indexSearchInput) (*indexSearchOutput, error) {
			at, err := searchpage.At(in.Cursor)
			if err != nil {
				return nil, err
			}
			// A cursor is only ever a paged search's.
			q := index.Query{Text: in.Q, Folder: in.Folder, After: in.After, Limit: in.Limit, Match: in.Match, Offset: at, Paged: in.Paged || in.Cursor != ""}
			if in.Kind != "" {
				q.Kinds = []string{in.Kind}
			} else if len(in.Without) > 0 {
				q.Kinds = slices.DeleteFunc(s.content.Kinds(), func(k string) bool { return slices.Contains(in.Without, k) })
			}
			start := time.Now()
			res, err := s.content.Search(ctx, viewer(principal(ctx)), q)
			s.log.DebugContext(ctx, "index search", "ms", time.Since(start).Milliseconds(), "hits", len(res.Hits), "meaning", res.Meaning)
			for _, h := range res.Hits {
				for i, p := range h.Passages {
					h.Passages[i].Link = reader.PlaceLink(h.Ref, p)
				}
			}
			return &indexSearchOutput{Body: indexSearchPage{Result: res, Next: searchpage.Next(res.End, res.More)}}, err
		})
	register(s, op("admin-index", http.MethodGet, "/admin/index", "The content index's settings and state"), Admin,
		func(ctx context.Context, _ *empty) (*indexStatusOutput, error) {
			st, err := s.content.Status(ctx)
			return &indexStatusOutput{Body: st}, err
		})
	register(s, op("admin-index-set", http.MethodPut, "/admin/index", "Change the content index's settings"), AdminFresh,
		func(ctx context.Context, in *indexSettingsInput) (*indexStatusOutput, error) {
			if _, err := s.content.SetSettings(ctx, in.Body); err != nil {
				return nil, err
			}
			st, err := s.content.Status(ctx)
			return &indexStatusOutput{Body: st}, err
		})
	register(s, huma.Operation{OperationID: "admin-index-rebuild", Method: http.MethodPost, Path: "/admin/index/rebuild", Tags: tags,
		Summary: "Read every file again (unchanged ones keep their text)", DefaultStatus: 204}, AdminFresh,
		func(ctx context.Context, _ *empty) (*empty, error) {
			return &empty{}, s.content.Rebuild(ctx)
		})
	register(s, op("me-index", http.MethodGet, "/me/index", "Your folders kept out of search"), Member,
		func(ctx context.Context, _ *empty) (*indexExcludedOutput, error) {
			list, err := s.contentFiles.Excluded(ctx, viewer(principal(ctx)))
			out := &indexExcludedOutput{}
			out.Body.Folders = list
			return out, err
		})
	register(s, op("me-index-exclude", http.MethodPost, "/me/index/excluded", "Keep one of your folders out of search"), Member,
		func(ctx context.Context, in *indexExcludeInput) (*indexExcludedOutput, error) {
			v := viewer(principal(ctx))
			p := "/" + strings.Trim(in.Body.Path, "/")
			if _, err := s.contentFiles.Exclude(ctx, v, p); err != nil {
				return nil, err
			}
			list, err := s.contentFiles.Excluded(ctx, v)
			out := &indexExcludedOutput{}
			out.Body.Folders = list
			return out, err
		})
	register(s, huma.Operation{OperationID: "me-index-signals-clear", Method: http.MethodDelete, Path: "/me/index/signals", Tags: tags,
		Summary: "Clear what personal ranking recorded about you", DefaultStatus: 204}, Member,
		func(ctx context.Context, _ *empty) (*empty, error) {
			return &empty{}, s.signals.Clear(ctx, principal(ctx).User.ID)
		})
	register(s, huma.Operation{OperationID: "me-index-include", Method: http.MethodDelete, Path: "/me/index/excluded/{id}", Tags: tags,
		Summary: "Search a folder you kept out again", DefaultStatus: 204}, Member,
		func(ctx context.Context, in *indexExcludedPath) (*empty, error) {
			return &empty{}, s.contentFiles.Include(ctx, viewer(principal(ctx)), in.ID)
		})
}
