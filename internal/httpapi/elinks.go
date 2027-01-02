package httpapi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/elinks"
)

// End-to-end public links (internal/elinks; docs/encryption.md, "Public
// links (end to end)"). The members' side under /crypt/links: make, list,
// change, revoke, and store a manifest sealed again. The visitors' side
// under /elink/{token}: the link's first facts, the unlock (the access
// proof for the sealed manifest and a cookie), and the sealed bytes in
// ranges. Nothing here can read a manifest or a byte: the key is in the
// address's fragment, which never reaches the server.

// ELinkPagePrefix is the link page's address (/e/<token>#<fragment>).
const ELinkPagePrefix = "/e/"

type elinksOutput struct {
	Body struct {
		Links []elinks.ELink `json:"links" nullable:"false"`
	}
}

type elinkOutput struct{ Body elinks.ELink }

// Byte fields' maxLength is of their base64 text (4/3 of the bytes);
// the exact sizes are checked by elinks.
type elinkCreateInput struct {
	Body struct {
		Path     string     `json:"path" maxLength:"4096"`
		Token    string     `json:"token" minLength:"22" maxLength:"22"`
		Gen      int64      `json:"gen" minimum:"1"`
		Salt     []byte     `json:"salt,omitempty" maxLength:"24"`
		Verifier []byte     `json:"verifier" maxLength:"44"`
		Manifest []byte     `json:"manifest" maxLength:"22369668"`
		Keep     []byte     `json:"keep" maxLength:"132"`
		Download bool       `json:"download"`
		Expires  *time.Time `json:"expiresAt,omitempty"`
	}
}

type elinkIDInput struct {
	ID int64 `path:"id"`
}

type elinkOptionsInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Download bool       `json:"download"`
		Expires  *time.Time `json:"expiresAt,omitempty"`
	}
}

type elinkManifestInput struct {
	ID   int64 `path:"id"`
	Body struct {
		// Path is the end-to-end folder, as the member sees it.
		Path     string `json:"path" maxLength:"4096"`
		Manifest []byte `json:"manifest" maxLength:"22369668"`
	}
}

type elinkTokenInput struct {
	Token string `path:"token" maxLength:"64"`
}

type elinkInfoOutput struct{ Body elinks.LinkInfo }

type elinkUnlockInput struct {
	Token string `path:"token" maxLength:"64"`
	Body  struct {
		Proof []byte `json:"proof" maxLength:"44"`
	}
}

type elinkUnlockOutput struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
	Body      struct {
		Info     elinks.LinkInfo `json:"info"`
		Manifest []byte          `json:"manifest"`
	}
}

type elinkContentInput struct {
	Token  string `path:"token" maxLength:"64"`
	Path   string `query:"path" maxLength:"4096"`
	Range  string `header:"Range"`
	cookie string
}

// Resolve reads the link's unlock cookie (Huma has no cookie field for a
// name made from a path parameter).
func (in *elinkContentInput) Resolve(ctx huma.Context) []error {
	if c, err := huma.ReadCookie(ctx, elinks.CookieName(ctx.Param("token"))); err == nil {
		in.cookie = c.Value
	}
	return nil
}

func (s *Server) registerELinks() {
	tags := []string{"Encryption"}
	register(s, huma.Operation{OperationID: "elinks", Method: http.MethodGet, Path: "/crypt/links", Tags: tags,
		Summary: "The end-to-end links of the end-to-end folder at or above a path"}, Browser,
		func(ctx context.Context, in *pathQuery) (*elinksOutput, error) {
			list, err := s.elinks.Of(ctx, fuser(principal(ctx)), in.Path)
			out := &elinksOutput{}
			out.Body.Links = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "elink-create", Method: http.MethodPost, Path: "/crypt/links", Tags: tags,
		Summary: "Make an end-to-end link (sealed on the device; the key stays in the address's fragment)", MaxBodyBytes: sealedBody}, Browser,
		func(ctx context.Context, in *elinkCreateInput) (*elinkOutput, error) {
			b := in.Body
			l, err := s.elinks.Create(ctx, fuser(principal(ctx)), elinks.CreateRequest{Path: b.Path, Token: b.Token, Gen: b.Gen, Salt: b.Salt,
				Verifier: b.Verifier, Manifest: b.Manifest, Keep: b.Keep, Download: b.Download, Expires: b.Expires})
			return &elinkOutput{Body: l}, err
		})

	register(s, huma.Operation{OperationID: "elink-options", Method: http.MethodPatch, Path: "/crypt/links/{id}", Tags: tags,
		Summary: "Change an end-to-end link's download and end"}, Browser,
		func(ctx context.Context, in *elinkOptionsInput) (*elinkOutput, error) {
			l, err := s.elinks.SetOptions(ctx, fuser(principal(ctx)), in.ID, in.Body.Download, in.Body.Expires)
			return &elinkOutput{Body: l}, err
		})

	register(s, huma.Operation{OperationID: "elink-revoke", Method: http.MethodDelete, Path: "/crypt/links/{id}", Tags: tags,
		Summary: "Revoke an end-to-end link"}, Browser,
		func(ctx context.Context, in *elinkIDInput) (*struct{}, error) {
			return nil, s.elinks.Revoke(ctx, fuser(principal(ctx)), in.ID)
		})

	register(s, huma.Operation{OperationID: "elink-manifest", Method: http.MethodPut, Path: "/crypt/links/{id}/manifest", Tags: tags,
		Summary: "Store an end-to-end link's manifest, sealed again after the folder changed", MaxBodyBytes: sealedBody}, Browser,
		func(ctx context.Context, in *elinkManifestInput) (*struct{}, error) {
			return nil, s.elinks.SetManifest(ctx, fuser(principal(ctx)), in.Body.Path, in.ID, in.Body.Manifest)
		})

	ptags := []string{"Public links"}
	register(s, huma.Operation{OperationID: "elink-info", Method: http.MethodGet, Path: "/elink/{token}", Tags: ptags,
		Summary: "An end-to-end link's first facts: whether it has a password (and its salt), view only or download"}, Public,
		func(ctx context.Context, in *elinkTokenInput) (*elinkInfoOutput, error) {
			i, err := s.elinks.Peek(ctx, in.Token)
			return &elinkInfoOutput{Body: i}, err
		})

	register(s, huma.Operation{OperationID: "elink-unlock", Method: http.MethodPost, Path: "/elink/{token}/unlock", Tags: ptags,
		Summary: "Prove an end-to-end link's key: the sealed manifest, and a cookie for its bytes"}, Public,
		func(ctx context.Context, in *elinkUnlockInput) (*elinkUnlockOutput, error) {
			o, err := s.elinks.Unlock(ctx, clientOf(ctx).IP, in.Token, in.Body.Proof)
			if err != nil {
				return nil, err
			}
			out := &elinkUnlockOutput{}
			// Only the link's own API gets it back: Strict, so no other
			// site's page can make the browser read with it.
			out.SetCookie = http.Cookie{Name: elinks.CookieName(in.Token), Value: o.Cookie, Path: Prefix + "/elink/" + in.Token, HttpOnly: true,
				Secure: s.cfg.Secure(), SameSite: http.SameSiteStrictMode, MaxAge: int((12 * time.Hour).Seconds())}
			out.Body.Info, out.Body.Manifest = o.Info, o.Manifest
			return out, nil
		})

	register(s, huma.Operation{OperationID: "elink-content", Method: http.MethodGet, Path: "/elink/{token}/content", Tags: ptags,
		Summary:   "Sealed bytes below an end-to-end link (Range supported), after the unlock",
		Responses: map[string]*huma.Response{"200": {Description: "The sealed file", Content: map[string]*huma.MediaType{"application/octet-stream": {}}}}}, Public,
		func(ctx context.Context, in *elinkContentInput) (*huma.StreamResponse, error) {
			it, partial, err := s.elinks.Read(ctx, in.Token, in.cookie, strings.Trim(in.Path, "/"), func(size int64) (int64, int64, bool, error) {
				return parseRange(in.Range, size)
			})
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				defer it.Body.Close()
				// Sealed bytes only, never shown as anything: no type to
				// sniff, nothing to run.
				hctx.SetHeader("Content-Type", "application/octet-stream")
				hctx.SetHeader("Content-Length", strconv.FormatInt(it.Length, 10))
				hctx.SetHeader("Accept-Ranges", "bytes")
				hctx.SetHeader("ETag", `"`+it.ETag+`"`)
				hctx.SetHeader("Cache-Control", "private, no-cache")
				hctx.SetHeader("Content-Security-Policy", "default-src 'none'; sandbox")
				if partial {
					hctx.SetHeader("Content-Range", fmt.Sprintf("bytes %d-%d/%d", it.Offset, it.Offset+it.Length-1, it.Size))
					hctx.SetStatus(http.StatusPartialContent)
				} else {
					hctx.SetStatus(http.StatusOK)
				}
				_, _ = io.Copy(hctx.BodyWriter(), it.Body)
			}}, nil
		})
}

// ELinkBoot is the link page's first-screen data (in Boot.ELink): its
// facts, so the page asks for a password or derives the key with no
// request first, or why it does not open.
type ELinkBoot struct {
	Info  *elinks.LinkInfo `json:"info,omitempty"`
	Token string           `json:"token"`
	Error string           `json:"error,omitempty"`
}

func (s *Server) ELinkBootFor(r *http.Request, token string) *ELinkBoot {
	b := &ELinkBoot{Token: token}
	i, err := s.elinks.Peek(r.Context(), token)
	if err != nil {
		b.Error = "link_not_found"
		return b
	}
	b.Info = &i
	return b
}
