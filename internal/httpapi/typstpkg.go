package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/auth/session"
	"hearth/internal/typstpkg"
)

// Typst packages (internal/typstpkg): the browser's compiler gets a
// package's archive from Hearth's mirror, never from the registry; the
// admins see what is mirrored, fetch the package list again and remove a
// version.

type typstPackagePath struct {
	Namespace string `path:"namespace" doc:"preview (Typst Universe)"`
	Name      string `path:"name"`
	Version   string `path:"version"`
}

func (p typstPackagePath) spec() typstpkg.Spec {
	return typstpkg.Spec{Namespace: p.Namespace, Name: p.Name, Version: p.Version}
}

type typstPackagesOut struct {
	Body struct {
		On       bool                `json:"on" doc:"Whether packages are on (TYPST_PACKAGES)"`
		Index    typstpkg.IndexInfo  `json:"index"`
		Packages []typstpkg.Mirrored `json:"packages"`
	}
}

// registerTypstPackages registers the operations.
func (s *Server) registerTypstPackages() {
	tags := []string{"Documents"}
	// Public: a visitor of a shared document compiles it too. Only a
	// signed-in person's request mirrors a version not held yet; a
	// visitor gets what is mirrored.
	register(s, huma.Operation{OperationID: "typst-package", Method: http.MethodGet, Path: "/typst/packages/{namespace}/{name}/{version}", Tags: tags,
		Summary:   "A Typst package version's archive, from Hearth's mirror",
		Responses: map[string]*huma.Response{"200": {Description: "The archive (.tar.gz)", Content: map[string]*huma.MediaType{"application/gzip": {}}}}}, Public,
		func(ctx context.Context, in *typstPackagePath) (*huma.StreamResponse, error) {
			sess := cookieSession(ctx)
			data, err := s.typstpkg.Archive(ctx, in.spec(), sess != nil && sess.State == session.Full)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", "application/gzip")
				// A version never changes: the browser keeps it.
				hctx.SetHeader("Cache-Control", "public, max-age=31536000, immutable")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(data)
			}}, nil
		})
	list := func(ctx context.Context) (*typstPackagesOut, error) {
		out := &typstPackagesOut{}
		out.Body.Packages = []typstpkg.Mirrored{}
		if !s.typstpkg.Enabled() {
			return out, nil
		}
		ps, err := s.typstpkg.List(ctx)
		if err != nil {
			return nil, err
		}
		out.Body.On, out.Body.Index, out.Body.Packages = true, s.typstpkg.Index(), ps
		return out, nil
	}
	register(s, huma.Operation{OperationID: "admin-typst-packages", Method: http.MethodGet, Path: "/admin/typst/packages", Tags: tags,
		Summary: "The Typst packages mirrored, and the package list"}, Admin,
		func(ctx context.Context, _ *struct{}) (*typstPackagesOut, error) { return list(ctx) })
	register(s, huma.Operation{OperationID: "admin-typst-packages-index", Method: http.MethodPost, Path: "/admin/typst/packages/index", Tags: tags,
		Summary: "Fetch Typst Universe's package list now"}, Admin,
		func(ctx context.Context, _ *struct{}) (*typstPackagesOut, error) {
			if _, err := s.typstpkg.RefreshIndex(ctx); err != nil {
				return nil, err
			}
			return list(ctx)
		})
	register(s, huma.Operation{OperationID: "admin-typst-package-remove", Method: http.MethodDelete, Path: "/admin/typst/packages/{namespace}/{name}/{version}", Tags: tags,
		Summary: "Remove a mirrored package version", DefaultStatus: http.StatusNoContent}, Admin,
		func(ctx context.Context, in *typstPackagePath) (*struct{}, error) {
			return nil, s.typstpkg.Remove(ctx, in.spec())
		})
}
