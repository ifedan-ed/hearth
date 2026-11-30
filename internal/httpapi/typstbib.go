package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/typstbib"
)

// Typst bibliographies from References (internal/typstbib): a document
// links its folder's bibliography file to a library or a collection, and
// the file is kept up to date when the document is opened, cited in or
// exported. Browser access, as the person, with their own rights in
// References and in Files.

type typstBibLinkIn struct {
	Body struct {
		Document   int64  `json:"document" doc:"The .typ file's id"`
		Library    int64  `json:"library"`
		Collection int64  `json:"collection,omitempty" doc:"0 or absent: the whole library"`
		Name       string `json:"name,omitempty" doc:"The file's name in the document's folder; references.bib when empty"`
	}
}

type typstBibOut struct{ Body typstbib.Bib }

type typstBibRefreshIn struct {
	Body struct {
		Document int64 `json:"document" doc:"The .typ file's id"`
	}
}

type typstBibsOut struct {
	Body struct {
		Bibliographies []typstbib.Bib `json:"bibliographies"`
	}
}

type typstBibPath struct {
	ID int64 `path:"id"`
}

// registerTypstBib registers the operations.
func (s *Server) registerTypstBib() {
	tags := []string{"Documents"}
	register(s, huma.Operation{OperationID: "typst-bibliography-link", Method: http.MethodPost, Path: "/typst/bibliographies", Tags: tags,
		Summary: "Keep a bibliography file in a Typst document's folder from a References library or collection"}, Browser,
		func(ctx context.Context, in *typstBibLinkIn) (*typstBibOut, error) {
			p := principal(ctx)
			b, err := s.typstbib.Link(ctx, fuser(p), refActor(p), in.Body.Document, in.Body.Library, in.Body.Collection, in.Body.Name)
			return &typstBibOut{Body: b}, err
		})
	register(s, huma.Operation{OperationID: "typst-bibliography-refresh", Method: http.MethodPost, Path: "/typst/bibliographies/refresh", Tags: tags,
		Summary: "Bring a Typst document's kept bibliographies up to date and list them with their citation keys"}, Browser,
		func(ctx context.Context, in *typstBibRefreshIn) (*typstBibsOut, error) {
			p := principal(ctx)
			bs, err := s.typstbib.Refresh(ctx, fuser(p), refActor(p), in.Body.Document)
			out := &typstBibsOut{}
			out.Body.Bibliographies = bs
			return out, err
		})
	register(s, huma.Operation{OperationID: "typst-bibliography-unlink", Method: http.MethodDelete, Path: "/typst/bibliographies/{id}", Tags: tags,
		Summary: "Stop keeping a bibliography file (the file stays)", DefaultStatus: http.StatusNoContent}, Browser,
		func(ctx context.Context, in *typstBibPath) (*struct{}, error) {
			return nil, s.typstbib.Unlink(ctx, fuser(principal(ctx)), in.ID)
		})
}
