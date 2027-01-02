package httpapi

import (
	"cmp"
	"context"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"hearth/internal/nativeapp"
	"hearth/internal/notes"
	notesdoc "hearth/internal/notes/doc"
	"hearth/internal/reader"
)

// The readers (internal/reader): the Library, opening an EPUB or PDF in
// the reading view, an EPUB's chapters and pictures, progress, highlights
// and notes, reading settings and read aloud, and audiobooks (an .m4b
// file or a folder of audio files: its tracks and chapters, its audio
// with ranges, its cover). Every route works on a file the person can
// read, found by id through internal/files as them; marks and progress
// are their own.

type readerFileInput struct {
	ID int64 `path:"id" doc:"The file's id"`
}

type readerChapterInput struct {
	ID int64 `path:"id" doc:"The file's id"`
	N  int   `path:"n" doc:"The chapter's index in reading order"`
}

type readerMarkInput struct {
	ID int64 `path:"id" doc:"The file's id"`
	N  int64 `path:"n" doc:"The highlight's id"`
}

type readerAudioInput struct {
	ID    int64  `path:"id" doc:"The audiobook's id: its .m4b file's, or its folder's"`
	N     int    `path:"n" doc:"The track's place in the book's tracks, from 0"`
	File  int64  `query:"file" doc:"The track's file, as tracks names it: that file is answered even when the book's files changed since"`
	Range string `header:"Range"`
}

type readerOpenedOutput struct{ Body reader.Opened }

type readerLibraryOutput struct {
	Body struct {
		Items []reader.LibraryItem `json:"items"`
	}
}

type readerChapterOutput struct {
	Body struct {
		Index int    `json:"index"`
		HTML  string `json:"html" doc:"The chapter as safe HTML (cleaned on the server)"`
	}
}

type readerProgressInput struct {
	ID   int64 `path:"id"`
	Body reader.SaveProgress
}

type readerProgressOutput struct{ Body reader.Progress }

type readerMarksOutput struct {
	Body struct {
		Marks []reader.Mark `json:"marks"`
	}
}

type readerMarkOutput struct{ Body reader.Mark }

type readerNewMarkInput struct {
	ID   int64 `path:"id"`
	Body reader.NewMark
}

type readerChangeMarkInput struct {
	ID   int64 `path:"id"`
	N    int64 `path:"n"`
	Body reader.MarkChange
}

type readerSettingsOutput struct{ Body reader.Mine }

type readerSettingsInput struct{ Body reader.Settings }

type readerAdminOutput struct{ Body reader.Admin }

type readerAdminInput struct {
	Body struct {
		Model string `json:"model" minLength:"1" maxLength:"200"`
		Voice string `json:"voice" minLength:"1" maxLength:"64"`
	}
}

type readerModelsOutput struct {
	Body struct {
		Models []reader.SpeechModel `json:"models"`
	}
}

type readerSampleInput struct {
	Body struct {
		Model string `json:"model" minLength:"1" maxLength:"200"`
		Voice string `json:"voice" minLength:"1" maxLength:"64"`
	}
}

type readerSpeechInput struct {
	Body struct {
		Text string `json:"text" minLength:"1" maxLength:"8000" doc:"A sentence or paragraph, at most 2000 characters"`
	}
}

type readerFindInput struct {
	ID int64  `path:"id"`
	Q  string `query:"q" minLength:"1" maxLength:"200" doc:"The words to find"`
}

type readerFindOutput struct{ Body reader.Search }

type readerLibrarySearchInput struct {
	Q string `query:"q" minLength:"1" maxLength:"200" doc:"The words to find"`
}

type readerLibrarySearchOutput struct{ Body reader.LibrarySearch }

type readerBookmarkInput struct {
	ID   int64 `path:"id"`
	Body reader.NewBookmark
}

type readerBookmarkOutput struct{ Body reader.Bookmark }

type readerHubInput struct {
	Q        string    `query:"q" maxLength:"200" doc:"Words in the quote or the note"`
	Color    string    `query:"color" enum:"yellow,green,blue,pink,purple," doc:"Only this colour"`
	BeforeAt time.Time `query:"beforeAt" doc:"The last highlight shown's created time, for the next page"`
	BeforeID int64     `query:"beforeId"`
	Limit    int       `query:"limit" minimum:"0" maximum:"500" doc:"0 is 100"`
}

type readerHubOutput struct {
	Body struct {
		Marks []reader.HubMark `json:"marks"`
		More  bool             `json:"more"`
	}
}

type readerExportInput struct {
	File   int64  `query:"file" doc:"One file's highlights; 0 for every file's"`
	Format string `query:"format" enum:"md,csv,json" required:"true"`
}

type readerToNotesInput struct {
	Body struct {
		File    int64  `json:"file" doc:"One file's highlights; 0 for every file's"`
		Section int64  `json:"section" doc:"The Notes section the page goes in"`
		Title   string `json:"title,omitempty" maxLength:"200"`
	}
}

type readerToNotesOutput struct {
	Body struct {
		Page string `json:"page" doc:"The new page's id"`
	}
}

type readerShelvesOutput struct {
	Body struct {
		Shelves []reader.Shelf `json:"shelves"`
	}
}

type readerShelfNameInput struct {
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"100"`
	}
}

type readerShelfInput struct {
	N    int64 `path:"n" doc:"The shelf's id"`
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"100"`
	}
}

type readerShelfIDInput struct {
	N int64 `path:"n" doc:"The shelf's id"`
}

type readerShelveInput struct {
	N  int64 `path:"n" doc:"The shelf's id"`
	ID int64 `path:"id" doc:"The file's id"`
}

type readerResourceInput struct {
	ID   int64  `path:"id"`
	Path string `query:"path" minLength:"1" maxLength:"1024" doc:"The picture's path inside the book"`
}

// readerResourceURL is where the browser fetches a picture of book id.
func readerResourceURL(id int64) func(string) string {
	base := Prefix + "/reader/" + strconv.FormatInt(id, 10) + "/resource?path="
	return func(p string) string { return base + url.QueryEscape(p) }
}

// registerReader registers the readers' routes.
func (s *Server) registerReader() {
	s.registerLookup()
	tags := []string{"Reader"}

	register(s, huma.Operation{OperationID: "reader-library", Method: http.MethodGet, Path: "/reader/library", Tags: tags,
		Summary: "Books, PDFs and audiobooks you opened in the reader, latest first"}, Browser,
		func(ctx context.Context, _ *struct{}) (*readerLibraryOutput, error) {
			items, err := s.reader.Library(ctx, fuser(principal(ctx)))
			// A native app's build that cannot open an audiobook does not
			// list one (nativeapp.AudiobooksFrom).
			if a, ok := nativeapp.AppOf(ctx); ok && !a.OpensAudiobooks() {
				items = slices.DeleteFunc(items, func(it reader.LibraryItem) bool { return it.Kind == reader.KindAudiobook })
			}
			out := &readerLibraryOutput{}
			out.Body.Items = items
			return out, err
		})

	register(s, huma.Operation{OperationID: "reader-open", Method: http.MethodPost, Path: "/reader/{id}/open", Tags: tags,
		Summary: "Open a file in the reader: where you were, your highlights, an EPUB's contents, an audiobook's tracks and chapters (a folder of audio files is added as one)"}, Browser,
		func(ctx context.Context, in *readerFileInput) (*readerOpenedOutput, error) {
			o, err := s.reader.Open(ctx, fuser(principal(ctx)), in.ID)
			s.opened(ctx, principal(ctx), in.ID, err)
			return &readerOpenedOutput{Body: o}, err
		})

	register(s, huma.Operation{OperationID: "reader-forget", Method: http.MethodDelete, Path: "/reader/{id}", Tags: tags,
		Summary: "Take a file out of your Library (its highlights are kept)"}, Browser,
		func(ctx context.Context, in *readerFileInput) (*empty, error) {
			return &empty{}, s.reader.Forget(ctx, fuser(principal(ctx)), in.ID)
		})

	register(s, huma.Operation{OperationID: "reader-chapter", Method: http.MethodGet, Path: "/reader/{id}/chapters/{n}", Tags: tags,
		Summary: "One chapter of an EPUB as safe HTML"}, Browser,
		func(ctx context.Context, in *readerChapterInput) (*readerChapterOutput, error) {
			html, err := s.reader.Chapter(ctx, fuser(principal(ctx)), in.ID, in.N, readerResourceURL(in.ID))
			out := &readerChapterOutput{}
			out.Body.Index, out.Body.HTML = in.N, html
			return out, err
		})

	register(s, huma.Operation{OperationID: "reader-resource", Method: http.MethodGet, Path: "/reader/{id}/resource", Tags: tags,
		Summary:   "A picture inside an EPUB",
		Responses: map[string]*huma.Response{"200": {Description: "The picture", Content: map[string]*huma.MediaType{"image/*": {}}}}}, Browser,
		func(ctx context.Context, in *readerResourceInput) (*huma.StreamResponse, error) {
			data, media, etag, err := s.reader.Resource(ctx, fuser(principal(ctx)), in.ID, in.Path)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", media)
				hctx.SetHeader("Content-Length", strconv.Itoa(len(data)))
				hctx.SetHeader("ETag", `"`+etag+`"`)
				hctx.SetHeader("Cache-Control", "private, max-age=3600")
				hctx.SetHeader("X-Content-Type-Options", "nosniff")
				// A book's SVG opened on its own must not run as a page of
				// this space.
				hctx.SetHeader("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(data)
			}}, nil
		})

	register(s, huma.Operation{OperationID: "reader-find", Method: http.MethodGet, Path: "/reader/{id}/find", Tags: tags,
		Summary: "Find words inside a book or PDF you can read, in order"}, Browser,
		func(ctx context.Context, in *readerFindInput) (*readerFindOutput, error) {
			found, err := s.reader.Find(ctx, fuser(principal(ctx)), in.ID, in.Q)
			return &readerFindOutput{Body: found}, err
		})

	register(s, huma.Operation{OperationID: "reader-bookmark-add", Method: http.MethodPost, Path: "/reader/{id}/bookmarks", Tags: tags,
		Summary: "Keep a place in a file to come back to", DefaultStatus: 201}, Browser,
		func(ctx context.Context, in *readerBookmarkInput) (*readerBookmarkOutput, error) {
			b, err := s.reader.AddBookmark(ctx, fuser(principal(ctx)), in.ID, in.Body)
			return &readerBookmarkOutput{Body: b}, err
		})

	register(s, huma.Operation{OperationID: "reader-bookmark-delete", Method: http.MethodDelete, Path: "/reader/{id}/bookmarks/{n}", Tags: tags,
		Summary: "Remove a bookmark"}, Browser,
		func(ctx context.Context, in *readerMarkInput) (*empty, error) {
			return &empty{}, s.reader.DeleteBookmark(ctx, fuser(principal(ctx)), in.ID, in.N)
		})

	register(s, huma.Operation{OperationID: "reader-library-search", Method: http.MethodGet, Path: "/reader/library/search", Tags: tags,
		Summary: "Find words in the text of your books and PDFs, with the places they are"}, Browser,
		func(ctx context.Context, in *readerLibrarySearchInput) (*readerLibrarySearchOutput, error) {
			found, err := s.reader.SearchLibrary(ctx, fuser(principal(ctx)), in.Q)
			return &readerLibrarySearchOutput{Body: found}, err
		})

	register(s, huma.Operation{OperationID: "reader-hub", Method: http.MethodGet, Path: "/reader/library/highlights", Tags: tags,
		Summary: "Your highlights in every book and PDF, newest first"}, Browser,
		func(ctx context.Context, in *readerHubInput) (*readerHubOutput, error) {
			marks, more, err := s.reader.Hub(ctx, fuser(principal(ctx)), reader.HubQuery{Words: in.Q, Color: in.Color, BeforeAt: in.BeforeAt, BeforeID: in.BeforeID, Limit: cmp.Or(in.Limit, 100)})
			out := &readerHubOutput{}
			out.Body.Marks, out.Body.More = marks, more
			return out, err
		})

	register(s, withBytes("The highlights", []string{"text/markdown", "text/csv", "application/json"}, huma.Operation{OperationID: "reader-export", Method: http.MethodGet, Path: "/reader/library/highlights/export", Tags: tags,
		Summary:   "Your highlights as Markdown, CSV or JSON",
		Responses: map[string]*huma.Response{"200": {Description: "The file"}}}), Browser,
		func(ctx context.Context, in *readerExportInput) (*huma.StreamResponse, error) {
			data, media, name, err := s.reader.Export(ctx, fuser(principal(ctx)), in.File, in.Format)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", media)
				hctx.SetHeader("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
				hctx.SetHeader("X-Content-Type-Options", "nosniff")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(data)
			}}, nil
		})

	register(s, huma.Operation{OperationID: "reader-export-notes", Method: http.MethodPost, Path: "/reader/library/highlights/notes", Tags: tags,
		Summary: "Your highlights as a new page in Notes", DefaultStatus: 201}, Browser,
		func(ctx context.Context, in *readerToNotesInput) (*readerToNotesOutput, error) {
			if err := s.switches.Refuse(ctx, "notes"); err != nil {
				return nil, err
			}
			u := fuser(principal(ctx))
			data, _, name, err := s.reader.Export(ctx, u, in.Body.File, reader.ExportMarkdown)
			if err != nil {
				return nil, err
			}
			// The page's title is its heading; the Markdown goes in under it.
			md, title := string(data), cmp.Or(strings.TrimSpace(in.Body.Title), strings.TrimSuffix(name, ".md"))
			if first, rest, ok := strings.Cut(md, "\n"); ok && strings.HasPrefix(first, "# ") {
				md = strings.TrimLeft(rest, "\n")
			}
			p, err := s.notebook.CreatePage(ctx, u, in.Body.Section, notes.NewNotePage{Title: title, Doc: notesdoc.ParseMarkdown([]byte(md))})
			out := &readerToNotesOutput{}
			out.Body.Page = p.ID
			return out, err
		})

	register(s, huma.Operation{OperationID: "reader-shelves", Method: http.MethodGet, Path: "/reader/library/shelves", Tags: tags,
		Summary: "Your shelves in the Library"}, Browser,
		func(ctx context.Context, _ *struct{}) (*readerShelvesOutput, error) {
			list, err := s.reader.Shelves(ctx, fuser(principal(ctx)))
			out := &readerShelvesOutput{}
			out.Body.Shelves = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "reader-shelf-add", Method: http.MethodPost, Path: "/reader/library/shelves", Tags: tags,
		Summary: "Make a shelf", DefaultStatus: 201}, Browser,
		func(ctx context.Context, in *readerShelfNameInput) (*struct{ Body reader.Shelf }, error) {
			sh, err := s.reader.AddShelf(ctx, fuser(principal(ctx)), in.Body.Name)
			return &struct{ Body reader.Shelf }{Body: sh}, err
		})

	register(s, huma.Operation{OperationID: "reader-shelf-rename", Method: http.MethodPut, Path: "/reader/library/shelves/{n}", Tags: tags,
		Summary: "Rename a shelf"}, Browser,
		func(ctx context.Context, in *readerShelfInput) (*empty, error) {
			return &empty{}, s.reader.RenameShelf(ctx, fuser(principal(ctx)), in.N, in.Body.Name)
		})

	register(s, huma.Operation{OperationID: "reader-shelf-delete", Method: http.MethodDelete, Path: "/reader/library/shelves/{n}", Tags: tags,
		Summary: "Remove a shelf (its books stay in the Library)"}, Browser,
		func(ctx context.Context, in *readerShelfIDInput) (*empty, error) {
			return &empty{}, s.reader.DeleteShelf(ctx, fuser(principal(ctx)), in.N)
		})

	register(s, huma.Operation{OperationID: "reader-shelve", Method: http.MethodPut, Path: "/reader/library/shelves/{n}/files/{id}", Tags: tags,
		Summary: "Put a book or PDF on a shelf"}, Browser,
		func(ctx context.Context, in *readerShelveInput) (*empty, error) {
			return &empty{}, s.reader.Shelve(ctx, fuser(principal(ctx)), in.N, in.ID, true)
		})

	register(s, huma.Operation{OperationID: "reader-unshelve", Method: http.MethodDelete, Path: "/reader/library/shelves/{n}/files/{id}", Tags: tags,
		Summary: "Take a book or PDF off a shelf"}, Browser,
		func(ctx context.Context, in *readerShelveInput) (*empty, error) {
			return &empty{}, s.reader.Shelve(ctx, fuser(principal(ctx)), in.N, in.ID, false)
		})

	register(s, huma.Operation{OperationID: "reader-progress", Method: http.MethodPut, Path: "/reader/{id}/progress", Tags: tags,
		Summary: "Save where you are in a file"}, Browser,
		func(ctx context.Context, in *readerProgressInput) (*readerProgressOutput, error) {
			p, err := s.reader.Save(ctx, fuser(principal(ctx)), in.ID, in.Body)
			return &readerProgressOutput{Body: p}, err
		})

	register(s, huma.Operation{OperationID: "reader-progress-get", Method: http.MethodGet, Path: "/reader/{id}/progress", Tags: tags,
		Summary: "Where you are in a file, as last saved from any device"}, Browser,
		func(ctx context.Context, in *readerFileInput) (*readerProgressOutput, error) {
			p, err := s.reader.Place(ctx, fuser(principal(ctx)), in.ID)
			return &readerProgressOutput{Body: p}, err
		})

	// Audiobooks (internal/reader audiobook.go): a part's bytes go out
	// as Files' content does (fileBytes: read as the person, ranges), by
	// the book's id and the part's place in it, so a player's address
	// outlives a rename.
	register(s, huma.Operation{OperationID: "reader-audio", Method: http.MethodGet, Path: "/reader/{id}/audio/{n}", Tags: tags,
		Summary:   "One track of an audiobook, as the audio file it is (Range supported)",
		Responses: map[string]*huma.Response{"200": {Description: "The audio", Content: map[string]*huma.MediaType{"audio/*": {}}}, "206": {Description: "The range asked for", Content: map[string]*huma.MediaType{"audio/*": {}}}}}, Browser,
		func(ctx context.Context, in *readerAudioInput) (*huma.StreamResponse, error) {
			u := fuser(principal(ctx))
			n, mime, err := s.reader.Track(ctx, u, in.ID, in.N, in.File)
			if err != nil {
				return nil, err
			}
			return s.fileBytes(ctx, u, n.Path, bytesAsked{rng: in.Range, mime: mime, expectedFileID: n.ID})
		})

	register(s, huma.Operation{OperationID: "reader-cover", Method: http.MethodGet, Path: "/reader/{id}/cover", Tags: tags,
		Summary:   "An audiobook's cover picture",
		Responses: map[string]*huma.Response{"200": {Description: "The picture", Content: map[string]*huma.MediaType{"image/*": {}}}}}, Browser,
		func(ctx context.Context, in *readerFileInput) (*huma.StreamResponse, error) {
			c, err := s.reader.Cover(ctx, fuser(principal(ctx)), in.ID)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				defer c.Body.Close()
				hctx.SetHeader("Content-Type", c.Mime)
				hctx.SetHeader("Content-Length", strconv.FormatInt(c.Length, 10))
				hctx.SetHeader("ETag", `"`+c.Version+`"`)
				// Asked for by the book's version (?v=), so it may be kept.
				hctx.SetHeader("Cache-Control", "private, max-age=86400")
				hctx.SetHeader("X-Content-Type-Options", "nosniff")
				hctx.SetHeader("Content-Security-Policy", "default-src 'none'; sandbox")
				hctx.SetStatus(http.StatusOK)
				_, _ = io.Copy(hctx.BodyWriter(), io.LimitReader(c.Body, c.Length))
			}}, nil
		})

	register(s, huma.Operation{OperationID: "reader-marks", Method: http.MethodGet, Path: "/reader/{id}/marks", Tags: tags,
		Summary: "Your highlights and notes in a file"}, Browser,
		func(ctx context.Context, in *readerFileInput) (*readerMarksOutput, error) {
			marks, err := s.reader.Marks(ctx, fuser(principal(ctx)), in.ID)
			out := &readerMarksOutput{}
			out.Body.Marks = marks
			return out, err
		})

	register(s, huma.Operation{OperationID: "reader-mark-add", Method: http.MethodPost, Path: "/reader/{id}/marks", Tags: tags,
		Summary: "Highlight text, with a note if you like", DefaultStatus: 201}, Browser,
		func(ctx context.Context, in *readerNewMarkInput) (*readerMarkOutput, error) {
			m, err := s.reader.AddMark(ctx, fuser(principal(ctx)), in.ID, in.Body)
			return &readerMarkOutput{Body: m}, err
		})

	register(s, huma.Operation{OperationID: "reader-mark-change", Method: http.MethodPut, Path: "/reader/{id}/marks/{n}", Tags: tags,
		Summary: "Change a highlight's note or colour"}, Browser,
		func(ctx context.Context, in *readerChangeMarkInput) (*readerMarkOutput, error) {
			m, err := s.reader.ChangeMark(ctx, fuser(principal(ctx)), in.ID, in.N, in.Body)
			return &readerMarkOutput{Body: m}, err
		})

	register(s, huma.Operation{OperationID: "reader-mark-delete", Method: http.MethodDelete, Path: "/reader/{id}/marks/{n}", Tags: tags,
		Summary: "Remove a highlight and its note"}, Browser,
		func(ctx context.Context, in *readerMarkInput) (*empty, error) {
			return &empty{}, s.reader.DeleteMark(ctx, fuser(principal(ctx)), in.ID, in.N)
		})

	register(s, huma.Operation{OperationID: "me-reader", Method: http.MethodGet, Path: "/me/reader", Tags: tags,
		Summary: "Your reading settings and read-aloud voice"}, Browser,
		func(ctx context.Context, _ *struct{}) (*readerSettingsOutput, error) {
			m, err := s.reader.For(ctx, principal(ctx).User.ID)
			return &readerSettingsOutput{Body: m}, err
		})

	register(s, huma.Operation{OperationID: "me-reader-set", Method: http.MethodPut, Path: "/me/reader", Tags: tags,
		Summary: "Change your reading settings and read-aloud voice"}, Browser,
		func(ctx context.Context, in *readerSettingsInput) (*readerSettingsOutput, error) {
			m, err := s.reader.SetMine(ctx, principal(ctx).User.ID, in.Body)
			return &readerSettingsOutput{Body: m}, err
		})

	register(s, huma.Operation{OperationID: "reader-models", Method: http.MethodGet, Path: "/reader/models", Tags: tags,
		Summary: "The speech models LiteLLM offers for read aloud"}, Browser,
		func(ctx context.Context, _ *struct{}) (*readerModelsOutput, error) {
			models, err := s.reader.Models(ctx)
			out := &readerModelsOutput{}
			out.Body.Models = models
			return out, err
		})

	register(s, huma.Operation{OperationID: "admin-reader", Method: http.MethodGet, Path: "/admin/reader", Tags: tags,
		Summary: "The read-aloud model and voice everyone uses unless they chose another"}, Admin,
		func(ctx context.Context, _ *struct{}) (*readerAdminOutput, error) {
			a, err := s.reader.AdminSettings(ctx)
			return &readerAdminOutput{Body: a}, err
		})

	register(s, huma.Operation{OperationID: "admin-reader-set", Method: http.MethodPut, Path: "/admin/reader", Tags: tags,
		Summary: "Change the default read-aloud model and voice"}, AdminFresh,
		func(ctx context.Context, in *readerAdminInput) (*readerAdminOutput, error) {
			a, err := s.reader.SetAdmin(ctx, reader.Admin{Model: in.Body.Model, Voice: in.Body.Voice})
			return &readerAdminOutput{Body: a}, err
		})

	register(s, huma.Operation{OperationID: "reader-speech", Method: http.MethodPost, Path: "/reader/speech", Tags: tags,
		Summary:   "Text read aloud in your voice, as audio. Nothing is kept.",
		Responses: map[string]*huma.Response{"200": {Description: "The audio", Content: map[string]*huma.MediaType{"audio/mpeg": {}, "audio/wav": {}}}}}, Browser,
		func(ctx context.Context, in *readerSpeechInput) (*huma.StreamResponse, error) {
			a, err := s.reader.Speak(ctx, principal(ctx).User.ID, in.Body.Text)
			if err != nil {
				return nil, err
			}
			return s.audioStream(a), nil
		})

	register(s, huma.Operation{OperationID: "reader-sample", Method: http.MethodPost, Path: "/reader/voices/sample", Tags: tags,
		Summary:   "A sample sentence in a model's voice, as audio, for choosing a voice. Nothing is kept.",
		Responses: map[string]*huma.Response{"200": {Description: "The audio", Content: map[string]*huma.MediaType{"audio/mpeg": {}, "audio/wav": {}}}}}, Browser,
		func(ctx context.Context, in *readerSampleInput) (*huma.StreamResponse, error) {
			a, err := s.reader.Sample(ctx, in.Body.Model, in.Body.Voice)
			if err != nil {
				return nil, err
			}
			return s.audioStream(a), nil
		})
}

// audioStream passes spoken audio on as it comes from LiteLLM, so
// playback can start early, and frees its speech slot at the end.
func (s *Server) audioStream(a *reader.Audio) *huma.StreamResponse {
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		defer a.Body.Close()
		// A listener who takes nothing gives its place back too.
		_, rw := humago.Unwrap(hctx)
		rc := http.NewResponseController(rw)
		_ = rc.SetWriteDeadline(time.Now().Add(reader.SpeechTime))
		defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
		hctx.SetHeader("Content-Type", a.ContentType)
		hctx.SetHeader("Cache-Control", "no-store")
		hctx.SetStatus(http.StatusOK)
		w := hctx.BodyWriter()
		f, _ := w.(http.Flusher)
		buf := make([]byte, 16<<10)
		for {
			n, err := a.Body.Read(buf)
			if n > 0 {
				if _, err := w.Write(buf[:n]); err != nil {
					return
				}
				if f != nil {
					f.Flush()
				}
			}
			if err != nil {
				if err != io.EOF {
					s.log.Warn("reader: speech cut off", "err", err)
				}
				return
			}
		}
	}}
}
