package httpapi

// Saved pages (internal/savedpages): a person's own page archive
// (ArchiveBox), connected in Settings with their own key as Immich is, and
// the address the administrators offer. Every read is live, with the
// person's key; nothing is stored, indexed or searched by Hearth itself.
//
// A saved page is a stranger's page. Its text is cleaned on the server
// and again in the browser. The page as it was saved is served with
// savedPolicy, whose sandbox gives it an origin of its own, runs no
// script and lets it reach no network, whether it is opened in Hearth's
// frame or alone in a tab.

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"hearth/internal/fault"
	"hearth/internal/savedpages"
)

// savedPolicy is the Content-Security-Policy of a page as it was saved:
// no allow-scripts, no allow-same-origin, no allow-popups; only what is
// inside the file itself is drawn.
const savedPolicy = "sandbox; default-src 'none'; style-src 'unsafe-inline' data:; img-src data:; font-src data:; media-src data:; " +
	"form-action 'none'; base-uri 'none'; frame-ancestors 'self'"

// savedFilePolicy is that of a page's other files.
const savedFilePolicy = "default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'; sandbox"

type savedListInput struct {
	Q      string `query:"q" maxLength:"300" doc:"Words in titles, addresses and tags; empty: the newest first"`
	Tag    string `query:"tag" maxLength:"300"`
	Cursor string `query:"cursor" maxLength:"64"`
}

type savedInsideInput struct {
	Q string `query:"q" minLength:"1" maxLength:"300" required:"true"`
}

type savedListOutput struct{ Body savedpages.SavedPageList }

type savedTagsOutput struct {
	Body struct {
		Tags []savedpages.SavedPageTag `json:"tags"`
	}
}

type savedPageInput struct {
	ID string `path:"id" format:"uuid"`
}

type savedPageOutput struct{ Body savedpages.SavedPageOpen }

type savedTextInput struct {
	ID  string `path:"id" format:"uuid"`
	All bool   `query:"all" doc:"Every word on the page, not the clean text"`
}

type savedTextOutput struct{ Body savedpages.SavedPageText }

type savedCopyInput struct {
	ID    string `path:"id" format:"uuid"`
	As    string `path:"as" enum:"page,picture,pdf"`
	Range string `header:"Range"`
}

type savedMediaInput struct {
	ID       string `path:"id" format:"uuid"`
	N        int    `path:"n" minimum:"0" maximum:"1000"`
	Download bool   `query:"download"`
	Range    string `header:"Range"`
}

type savedAddInput struct {
	Body struct {
		URL string `json:"url" minLength:"1" maxLength:"2000"`
	}
}

type savedAddOutput struct{ Body savedpages.SavedPageAdded }

type savedStatusOutput struct{ Body savedpages.SavedPagesStatus }

type savedConnectInput struct {
	Body struct {
		URL string `json:"url" minLength:"1" maxLength:"2048"`
		Key string `json:"key" minLength:"1" maxLength:"512"`
	}
}

type savedOfferOutput struct{ Body savedpages.SavedPagesOffer }

type savedOfferInput struct {
	Body struct {
		URL       string `json:"url" maxLength:"2048" doc:"The archive's address, as people open it; empty: none offered"`
		ServerURL string `json:"serverUrl,omitempty" maxLength:"2048" doc:"Where this server reaches it, when that is another address"`
	}
}

type savedTestOutput struct{ Body savedpages.SavedPagesTest }

func (s *Server) registerSavedPages() {
	op := func(id, method, p, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: p, Summary: summary, Tags: []string{"Saved pages"}}
	}
	me := func(ctx context.Context) int64 { return principal(ctx).User.ID }
	pageID := func(raw string) (uuid.UUID, error) {
		id, err := uuid.Parse(raw)
		if err != nil {
			return uuid.Nil, savedpages.ErrGone
		}
		return id, nil
	}

	// The connection.
	register(s, op("saved-pages-connection", http.MethodGet, "/saved-pages/connection", "The person's page archive connection"), MemberDevice,
		func(ctx context.Context, _ *empty) (*savedStatusOutput, error) {
			st, err := s.savedPages.Status(ctx, me(ctx))
			return &savedStatusOutput{Body: st}, err
		})
	register(s, op("saved-pages-connect", http.MethodPut, "/saved-pages/connection", "Connect the person's page archive (ArchiveBox) with their own key"), Member,
		func(ctx context.Context, in *savedConnectInput) (*savedStatusOutput, error) {
			st, err := s.savedPages.Connect(ctx, me(ctx), in.Body.URL, in.Body.Key)
			return &savedStatusOutput{Body: st}, err
		})
	disc := op("saved-pages-disconnect", http.MethodDelete, "/saved-pages/connection", "Forget the person's page archive and key")
	disc.DefaultStatus = 204
	register(s, disc, Member,
		func(ctx context.Context, _ *empty) (*empty, error) { return nil, s.savedPages.Disconnect(ctx, me(ctx)) })
	register(s, op("saved-pages-test", http.MethodPost, "/saved-pages/connection/test", "Try the person's connection, their key and a page's files"), Member,
		func(ctx context.Context, _ *empty) (*savedTestOutput, error) {
			t, err := s.savedPages.Test(ctx, me(ctx))
			return &savedTestOutput{Body: t}, err
		})
	register(s, op("admin-saved-pages", http.MethodGet, "/admin/saved-pages", "Saved pages: the archive offered"), Admin,
		func(ctx context.Context, _ *empty) (*savedOfferOutput, error) {
			o, err := s.savedPages.Offer(ctx)
			return &savedOfferOutput{Body: o}, err
		})
	register(s, op("admin-saved-pages-set", http.MethodPut, "/admin/saved-pages", "Saved pages: set the archive offered (empty: none)"), AdminFresh,
		func(ctx context.Context, in *savedOfferInput) (*savedOfferOutput, error) {
			o, err := s.savedPages.SetOffer(ctx, savedpages.SavedPagesOffer{URL: in.Body.URL, ServerURL: in.Body.ServerURL})
			return &savedOfferOutput{Body: o}, err
		})

	// The pages.
	register(s, op("saved-pages", http.MethodGet, "/saved-pages", "The saved pages, newest first, or found by words or a tag"), MemberDevice,
		func(ctx context.Context, in *savedListInput) (*savedListOutput, error) {
			l, err := s.savedPages.List(ctx, me(ctx), in.Q, in.Tag, in.Cursor)
			return &savedListOutput{Body: l}, err
		})
	register(s, op("saved-pages-inside", http.MethodGet, "/saved-pages/inside", "Saved pages with words in their own text, by the archive's search"), MemberDevice,
		func(ctx context.Context, in *savedInsideInput) (*savedListOutput, error) {
			l, err := s.savedPages.Inside(ctx, me(ctx), in.Q)
			return &savedListOutput{Body: l}, err
		})
	register(s, op("saved-pages-tags", http.MethodGet, "/saved-pages/tags", "The saved pages' tags"), MemberDevice,
		func(ctx context.Context, _ *empty) (*savedTagsOutput, error) {
			out := &savedTagsOutput{}
			var err error
			out.Body.Tags, err = s.savedPages.Tags(ctx, me(ctx))
			return out, err
		})
	register(s, op("saved-pages-add", http.MethodPost, "/saved-pages", "Ask the archive to save an address (one it has already is the answer)"), Member,
		func(ctx context.Context, in *savedAddInput) (*savedAddOutput, error) {
			a, err := s.savedPages.Add(ctx, me(ctx), in.Body.URL)
			return &savedAddOutput{Body: a}, err
		})
	register(s, op("saved-page", http.MethodGet, "/saved-pages/{id}", "A saved page and the ways it can be seen"), MemberDevice,
		func(ctx context.Context, in *savedPageInput) (*savedPageOutput, error) {
			id, err := pageID(in.ID)
			if err != nil {
				return nil, err
			}
			p, err := s.savedPages.Open(ctx, me(ctx), id)
			return &savedPageOutput{Body: p}, err
		})
	register(s, op("saved-page-text", http.MethodGet, "/saved-pages/{id}/text", "A saved page's clean text, or every word of it"), MemberDevice,
		func(ctx context.Context, in *savedTextInput) (*savedTextOutput, error) {
			id, err := pageID(in.ID)
			if err != nil {
				return nil, err
			}
			t, err := s.savedPages.ReadText(ctx, me(ctx), id, in.All)
			return &savedTextOutput{Body: t}, err
		})
	parts := func() map[string]*huma.Response {
		return map[string]*huma.Response{"206": {Description: "The range asked for"}, "200": {Description: "The whole file"}}
	}
	copyOp := op("saved-page-copy", http.MethodGet, "/saved-pages/{id}/saved/{as}", "A page as it was saved: the page itself (sandboxed, no scripts), its picture or its PDF")
	copyOp.Responses = parts()
	register(s, withBytes("The copy", []string{"text/html", "image/png", "application/pdf"}, copyOp), MemberDevice,
		func(ctx context.Context, in *savedCopyInput) (*huma.StreamResponse, error) {
			id, err := pageID(in.ID)
			if err != nil {
				return nil, err
			}
			f, err := s.savedPages.ReadSaved(ctx, me(ctx), id, in.As, in.Range)
			if err != nil {
				return nil, savedErr(err)
			}
			// The kind is the one asked for, whatever the archive calls it.
			mime, policy := map[string]string{"page": "text/html; charset=utf-8", "picture": "image/png", "pdf": "application/pdf"}[in.As], savedFilePolicy
			if in.As == "page" {
				policy = savedPolicy
			}
			return savedFile(f, mime, policy, false), nil
		})
	mediaOp := op("saved-page-media", http.MethodGet, "/saved-pages/{id}/media/{n}", "A video or sound kept with a page")
	mediaOp.Responses = parts()
	register(s, withBytes("The video or sound", []string{"video/*", "audio/*"}, mediaOp), MemberDevice,
		func(ctx context.Context, in *savedMediaInput) (*huma.StreamResponse, error) {
			id, err := pageID(in.ID)
			if err != nil {
				return nil, err
			}
			f, err := s.savedPages.ReadMedia(ctx, me(ctx), id, in.N, in.Range)
			if err != nil {
				return nil, savedErr(err)
			}
			return savedFile(f, f.Mime, savedFilePolicy, in.Download), nil
		})
}

// savedErr is a stream's refusal: a range past the file's end is the
// browser's to hear, the rest are the service's own.
func savedErr(err error) error {
	var st *savedpages.StatusError
	if errors.As(err, &st) && st.Code == http.StatusRequestedRangeNotSatisfiable {
		return errRange
	}
	if _, ok := fault.As(err); ok || errors.Is(err, context.Canceled) {
		return err
	}
	return savedpages.Public(err)
}

// savedFile sends a page's file on as it arrives from the archive.
func savedFile(f savedpages.OpenFile, mime, policy string, download bool) *huma.StreamResponse {
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		defer f.Body.Close()
		kind := "inline"
		if download {
			kind = "attachment"
		}
		hctx.SetHeader("Content-Type", mime)
		hctx.SetHeader("Content-Disposition", contentDisposition(kind, f.Name))
		hctx.SetHeader("X-Content-Type-Options", "nosniff")
		hctx.SetHeader("Content-Security-Policy", policy)
		hctx.SetHeader("X-Frame-Options", "SAMEORIGIN")
		hctx.SetHeader("Referrer-Policy", "no-referrer")
		hctx.SetHeader("Accept-Ranges", "bytes")
		hctx.SetHeader("Cache-Control", "private, max-age=300")
		if f.Size >= 0 {
			hctx.SetHeader("Content-Length", strconv.FormatInt(f.Size, 10))
		}
		if f.Range != "" {
			hctx.SetHeader("Content-Range", f.Range)
			hctx.SetStatus(http.StatusPartialContent)
		} else {
			hctx.SetStatus(http.StatusOK)
		}
		// Fewer bytes than said ends the connection, which the browser sees
		// as a failure, rather than a file that looks whole.
		n, err := io.Copy(hctx.BodyWriter(), f.Body)
		if err != nil || (f.Size >= 0 && n != f.Size) {
			panic(http.ErrAbortHandler)
		}
	}}
}
