package httpapi

import (
	"context"
	"io"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/auth/session"
	"hearth/internal/theming"
)

type themingOutput struct{ Body theming.Instance }

type themingInput struct{ Body theming.Instance }

type personalThemingOutput struct{ Body theming.Personal }

type personalThemingInput struct{ Body theming.Personal }

type imageKindInput struct {
	Kind string `path:"kind" enum:"logo,logoheader,favicon,background"`
}

type imagePutInput struct {
	Kind string `path:"kind" enum:"logo,logoheader,favicon,background"`
	streamBody
}

type imageGetInput struct {
	Kind string `path:"kind" enum:"logo,logoheader,favicon,background"`
	V    string `query:"v" maxLength:"64"`
}

type versionQuery struct {
	V string `query:"v" maxLength:"64"`
}

// themeCSSQuery is the theme stylesheet's address: its version, and
// "instance" when the page is drawn in the instance's theming whoever
// asks (a public link's page; internal/theming, Effective).
type themeCSSQuery struct {
	V   string `query:"v" maxLength:"64"`
	For string `query:"for" enum:"instance,"`
}

// imageResponse sends an image. The URL carries the image's version, so it
// is cached for good; the policy keeps an SVG from ever running script.
func imageResponse(mime string, data []byte, etag string, public bool) *huma.StreamResponse {
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		hctx.SetHeader("Content-Type", mime)
		hctx.SetHeader("Content-Length", strconv.Itoa(len(data)))
		hctx.SetHeader("ETag", `"`+etag+`"`)
		scope := "private"
		if public {
			scope = "public"
		}
		hctx.SetHeader("Cache-Control", scope+", max-age=31536000, immutable")
		hctx.SetHeader("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
		hctx.SetHeader("X-Content-Type-Options", "nosniff")
		hctx.SetStatus(http.StatusOK)
		_, _ = hctx.BodyWriter().Write(data)
	}}
}

// readImage reads an uploaded image body, refusing more than MaxImage.
func readImage(b streamBody) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(b.body, theming.MaxImage+1))
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Server) registerTheming() {
	tags := []string{"Theming"}
	register(s, huma.Operation{OperationID: "theming", Method: http.MethodGet, Path: "/theming", Tags: tags,
		Summary: "The instance's theming (admins)"}, Admin,
		func(ctx context.Context, _ *struct{}) (*themingOutput, error) {
			in, err := s.theming.Instance(ctx)
			return &themingOutput{Body: in}, err
		})

	register(s, huma.Operation{OperationID: "theming-set", Method: http.MethodPut, Path: "/theming", Tags: tags,
		Summary: "Change the instance's theming"}, AdminFresh,
		func(ctx context.Context, in *themingInput) (*themingOutput, error) {
			out, err := s.theming.SetInstance(ctx, in.Body)
			return &themingOutput{Body: out}, err
		})

	register(s, huma.Operation{OperationID: "theming-image-set", Method: http.MethodPut, Path: "/theming/images/{kind}", Tags: tags,
		Summary: "Upload a logo, header logo, favicon or background (PNG, JPEG, WebP, GIF or SVG, up to 5 MB)"}, AdminFresh,
		func(ctx context.Context, in *imagePutInput) (*themingOutput, error) {
			data, err := readImage(in.streamBody)
			if err != nil {
				return nil, err
			}
			if err := s.theming.PutImage(ctx, in.Kind, data); err != nil {
				return nil, err
			}
			out, err := s.theming.Instance(ctx)
			return &themingOutput{Body: out}, err
		})

	register(s, huma.Operation{OperationID: "theming-image-delete", Method: http.MethodDelete, Path: "/theming/images/{kind}", Tags: tags,
		Summary: "Remove an instance image"}, AdminFresh,
		func(ctx context.Context, in *imageKindInput) (*themingOutput, error) {
			if err := s.theming.DeleteImage(ctx, in.Kind); err != nil {
				return nil, err
			}
			out, err := s.theming.Instance(ctx)
			return &themingOutput{Body: out}, err
		})

	// Images are public: the sign-in page and the Nextcloud apps show them
	// before anyone signs in.
	register(s, huma.Operation{OperationID: "theming-image", Method: http.MethodGet, Path: "/theming/images/{kind}", Tags: tags,
		Summary:   "An instance image",
		Responses: map[string]*huma.Response{"200": {Description: "The image", Content: map[string]*huma.MediaType{"image/*": {}}}}}, Public,
		func(ctx context.Context, in *imageGetInput) (*huma.StreamResponse, error) {
			mime, data, etag, err := s.theming.Image(ctx, in.Kind)
			if err != nil {
				return nil, err
			}
			return imageResponse(mime, data, etag, true), nil
		})

	register(s, huma.Operation{OperationID: "me-theming", Method: http.MethodGet, Path: "/me/theming", Tags: tags,
		Summary: "Your theme, colour, Home layout and order of the apps"}, Browser,
		func(ctx context.Context, _ *struct{}) (*personalThemingOutput, error) {
			p, err := s.theming.Personal(ctx, principal(ctx).User.ID)
			return &personalThemingOutput{Body: p}, err
		})

	register(s, huma.Operation{OperationID: "me-theming-set", Method: http.MethodPut, Path: "/me/theming", Tags: tags,
		Summary: "Change your theme, colour, Home layout and order of the apps"}, Browser,
		func(ctx context.Context, in *personalThemingInput) (*personalThemingOutput, error) {
			p, err := s.theming.SetPersonal(ctx, principal(ctx).User.ID, in.Body)
			return &personalThemingOutput{Body: p}, err
		})

	// The theme stylesheet: the primary colour's tokens (signed in: the
	// person's own colour on top) and the signed-out pages' background. The page
	// links it only when it differs from the built-in default theme.
	register(s, huma.Operation{OperationID: "theming-css", Method: http.MethodGet, Path: "/theming/theme.css", Tags: tags,
		Summary:   "The theme stylesheet",
		Responses: map[string]*huma.Response{"200": {Description: "CSS", Content: map[string]*huma.MediaType{"text/css": {}}}}}, Public,
		func(ctx context.Context, in *themeCSSQuery) (*huma.StreamResponse, error) {
			var uid int64
			if sess := cookieSession(ctx); in.For == "" && sess != nil && sess.State == session.Full {
				uid = sess.UserID
			}
			e, err := s.theming.Effective(ctx, uid)
			if err != nil {
				return nil, err
			}
			css := theming.CSS(e)
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", "text/css; charset=utf-8")
				// The URL's version names the content; per person, so private.
				hctx.SetHeader("Cache-Control", "private, max-age=31536000, immutable")
				hctx.SetStatus(http.StatusOK)
				_, _ = io.WriteString(hctx.BodyWriter(), css)
			}}, nil
		})
}
