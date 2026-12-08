package httpapi

// Mail's signatures and the composer's default font (internal/mailapp
// signatures.go does the work): the list and saving them, copying a mail
// server's own signature in once, the pictures in them, and the font and
// size new text is written in.

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/mailapp"
)

type mailSignaturesOutput struct {
	Body struct {
		Signatures []mailapp.Signature `json:"signatures"`
	}
}

type mailSignatureBody struct {
	Account  int64  `json:"account"`
	Email    string `json:"email" maxLength:"254"`
	HTML     string `json:"html" maxLength:"65536"`
	OnNew    bool   `json:"onNew"`
	OnReply  bool   `json:"onReply"`
	Position string `json:"position" enum:"above,below"`
}

type mailSignatureInput struct{ Body mailSignatureBody }

type mailSignatureOutput struct {
	Body struct {
		Signature mailapp.Signature `json:"signature"`
	}
}

type mailAdoptInput struct {
	Body struct {
		Account int64  `json:"account"`
		Email   string `json:"email" maxLength:"254"`
		HTML    string `json:"html" maxLength:"65536"`
	}
}

type mailAdoptOutput struct {
	Body struct {
		Adopted bool `json:"adopted"`
	}
}

type mailPictureInput struct {
	RawBody []byte
}

type mailPictureOutput struct {
	Body struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
}

type mailPicturePath struct {
	ID string `path:"id" maxLength:"36"`
}

type mailComposeFontInput struct {
	Body struct {
		Font string `json:"font" maxLength:"20"`
		Size int16  `json:"size"`
	}
}

func (s *Server) registerMailSignatures() {
	reg := func(op huma.Operation) huma.Operation {
		op.Tags = []string{"Mail"}
		return op
	}

	register(s, reg(huma.Operation{OperationID: "mail-signatures", Method: http.MethodGet, Path: "/mail/signatures",
		Summary: "The person's signatures, one per sending address of each mailbox"}), Member,
		func(ctx context.Context, _ *struct{}) (*mailSignaturesOutput, error) {
			list, err := s.mail.Signatures(ctx, muser(principal(ctx)))
			out := &mailSignaturesOutput{}
			out.Body.Signatures = list
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-signature-save", Method: http.MethodPut, Path: "/mail/signatures",
		Summary: "Save the signature of one sending address (empty HTML: none)"}), Member,
		func(ctx context.Context, in *mailSignatureInput) (*mailSignatureOutput, error) {
			b := in.Body
			sig, err := s.mail.SaveSignature(ctx, muser(principal(ctx)), mailapp.Signature{Account: b.Account, Email: b.Email, HTML: b.HTML,
				OnNew: b.OnNew, OnReply: b.OnReply, Position: b.Position})
			out := &mailSignatureOutput{}
			out.Body.Signature = sig
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-signature-adopt", Method: http.MethodPost, Path: "/mail/signatures/adopt",
		Summary: "Copy a mail server's own signature of an address into Hearth, once"}), Member,
		func(ctx context.Context, in *mailAdoptInput) (*mailAdoptOutput, error) {
			ok, err := s.mail.AdoptSignature(ctx, muser(principal(ctx)), mailapp.Signature{Account: in.Body.Account, Email: in.Body.Email, HTML: in.Body.HTML})
			out := &mailAdoptOutput{}
			out.Body.Adopted = ok
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "mail-signature-picture-add", Method: http.MethodPost, Path: "/mail/signature-pictures",
		Summary: "Store a picture for a signature (PNG, JPEG, GIF or WebP, up to 1 MB)", DefaultStatus: 201, MaxBodyBytes: mailapp.SignaturePictureMax + 1}), Member,
		func(ctx context.Context, in *mailPictureInput) (*mailPictureOutput, error) {
			id, err := s.mail.AddSignaturePicture(ctx, muser(principal(ctx)), in.RawBody)
			if err != nil {
				return nil, err
			}
			out := &mailPictureOutput{}
			out.Body.ID = id
			out.Body.URL = "/api/v1/mail/signature-pictures/" + id
			return out, nil
		})

	register(s, withBytes("The picture", []string{"image/*"}, reg(huma.Operation{OperationID: "mail-signature-picture", Method: http.MethodGet, Path: "/mail/signature-pictures/{id}",
		Summary: "A picture of the person's signatures"})), Member,
		func(ctx context.Context, in *mailPicturePath) (*huma.StreamResponse, error) {
			mime, data, err := s.mail.SignaturePicture(ctx, muser(principal(ctx)), in.ID)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", mime)
				// A picture never changes under its id: kept by the browser,
				// never by a shared cache, and never run as a page.
				hctx.SetHeader("Cache-Control", "private, max-age=31536000, immutable")
				hctx.SetHeader("X-Content-Type-Options", "nosniff")
				hctx.SetHeader("Content-Security-Policy", "default-src 'none'; sandbox")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(data)
			}}, nil
		})

	register(s, reg(huma.Operation{OperationID: "mail-compose-font", Method: http.MethodPut, Path: "/mail/compose-font",
		Summary: "The font and size new mail is written in", DefaultStatus: 204}), Member,
		func(ctx context.Context, in *mailComposeFontInput) (*empty, error) {
			return &empty{}, s.mail.SetComposeFont(ctx, muser(principal(ctx)), in.Body.Font, in.Body.Size)
		})
}
