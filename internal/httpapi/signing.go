package httpapi

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/audit"
	"hearth/internal/auth/session"
	"hearth/internal/db/store"
	"hearth/internal/signing"
)

// Signing (internal/signing): one's own signatures and certificates,
// signing a PDF oneself, signing requests and their trail, verifying, and
// the routes a signer reaches through their link (access level SignLink:
// the link's token is checked before any handler, like a session).

// suser is the principal as the signing service sees them.
func suser(p *Principal) signing.User {
	u := signing.User{ID: p.User.ID, Username: p.User.Username, DisplayName: p.User.DisplayName, Guest: p.User.Kind == "guest"}
	if p.User.Email != nil {
		u.Email = *p.User.Email
	}
	return u
}

// sclient is where a request came from, for the audit trail.
func sclient(ctx context.Context) signing.Client {
	c := clientOf(ctx)
	ip := ""
	if c.IP.IsValid() {
		ip = c.IP.String()
	}
	return signing.Client{IP: ip, UserAgent: c.UserAgent}
}

// signerKey holds a signing link's signer (SignLink).
type signerKey struct{}

func linkSigner(ctx context.Context) *signing.LinkSigner {
	ls, _ := ctx.Value(signerKey{}).(*signing.LinkSigner)
	return ls
}

// signCookie is the cookie a browser keeps once it passed a signer's code
// check, scoped to that link's API path so each link has its own.
const signCookie = "hearth_sign"

// signCookiePath is the path a link's cookie is sent to.
func signCookiePath(token string) string { return "/api/v1/sign/" + token }

// signLinkAccess resolves the {token} of a signing link; an unknown one
// is refused as not found, whoever asks. It also reads who is visiting:
// the Hearth account signed in, if any (for account checks; a changing
// request from a signed-in browser must carry its CSRF token like any
// other), and the browser's proof of a passed code check.
func (s *Server) signLinkAccess(ctx huma.Context, next func(huma.Context)) {
	if s.signing == nil {
		s.writeErr(ctx, signing.ErrNoEngine)
		return
	}
	var v signing.Visitor
	sess, bearer, err := s.requestSession(ctx)
	if err == nil && sess != nil && sess.State == session.Full {
		if !bearer && unsafeMethod(ctx.Method()) && subtle.ConstantTimeCompare([]byte(ctx.Header("X-CSRF-Token")), []byte(sess.CSRF)) != 1 {
			s.writeErr(ctx, errCSRF)
			return
		}
		if row, err := s.users.Row(ctx.Context(), sess.UserID); err == nil && row != nil && row.DisabledAt == nil {
			v.UserID, v.Username, v.SessionMethod, v.AccountTOTP = row.ID, row.Username, sess.Method, row.TotpEnabledAt != nil
		}
	}
	if c, err := huma.ReadCookie(ctx, signCookie); err == nil {
		v.Proof = c.Value
	}
	ls, err := s.signing.SignerByLink(ctx.Context(), ctx.Param("token"), v)
	if err != nil {
		s.writeErr(ctx, err)
		return
	}
	next(huma.WithContext(ctx, context.WithValue(ctx.Context(), signerKey{}, ls)))
}

type idParam struct {
	ID int64 `path:"id"`
}

type marksOutput struct {
	Body struct {
		Marks []signing.SignatureMark `json:"marks"`
	}
}

type markOutput struct{ Body signing.SignatureMark }

type certsOutput struct{ Body signing.SigningCertificates }

type requestOutput struct{ Body signing.SignRequest }

type requestsOutput struct {
	Body struct {
		Requests []signing.SignRequest `json:"requests"`
		// OnYourFiles are open requests other people sent.
		OnYourFiles []signing.RequestOnFile `json:"onYourFiles"`
	}
}

type draftOutput struct{ Body signing.SignDraft }

type draftsOutput struct {
	Body struct {
		Drafts []signing.SignDraft `json:"drafts"`
	}
}

type inboxOutput struct {
	Body struct {
		Items []signing.SigningInboxItem `json:"items"`
	}
}

type signerViewOutput struct{ Body signing.SignerView }

type verifyOutput struct{ Body signing.SignatureVerification }

type signedOutput struct{ Body signing.SignedFile }

// pdfStream answers with a PDF (inline, so the browser's viewer can read it).
func pdfStream(data []byte, name string) *huma.StreamResponse {
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		hctx.SetHeader("Content-Type", "application/pdf")
		hctx.SetHeader("Content-Disposition", contentDisposition("inline", name))
		hctx.SetHeader("Cache-Control", "no-store")
		hctx.SetHeader("Content-Length", strconv.Itoa(len(data)))
		hctx.SetStatus(http.StatusOK)
		_, _ = hctx.BodyWriter().Write(data)
	}}
}

func derStream(data []byte, ctype string) *huma.StreamResponse {
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		hctx.SetHeader("Content-Type", ctype)
		hctx.SetHeader("Cache-Control", "public, max-age=3600")
		hctx.SetStatus(http.StatusOK)
		_, _ = hctx.BodyWriter().Write(data)
	}}
}

// bigJSON lets an operation take a body of up to 4 MB (signature pictures
// and certificate files, base64 in JSON).
func bigJSON(op huma.Operation) huma.Operation {
	op.MaxBodyBytes = 4 << 20
	return op
}

func (s *Server) registerSigning() {
	tags := []string{"Signing"}
	pdfResp := map[string]*huma.Response{"200": {Description: "The PDF", Content: map[string]*huma.MediaType{"application/pdf": {}}}}

	// Hearth's authority, published for validators and for installing.
	register(s, huma.Operation{OperationID: "signing-ca-cert", Method: http.MethodGet, Path: "/signing/ca.crt", Tags: tags,
		Summary:   "Hearth's signing authority's certificate (DER)",
		Responses: map[string]*huma.Response{"200": {Description: "DER", Content: map[string]*huma.MediaType{"application/pkix-cert": {}}}}}, Public,
		func(ctx context.Context, _ *struct{}) (*huma.StreamResponse, error) {
			if s.signing == nil {
				return nil, signing.ErrNoEngine
			}
			der, err := s.signing.CACert(ctx)
			if err != nil {
				return nil, err
			}
			return derStream(der, "application/pkix-cert"), nil
		})
	register(s, huma.Operation{OperationID: "signing-ca-crl", Method: http.MethodGet, Path: "/signing/ca.crl", Tags: tags,
		Summary:   "Hearth's signing authority's revocation list (DER), issued now",
		Responses: map[string]*huma.Response{"200": {Description: "DER", Content: map[string]*huma.MediaType{"application/pkix-crl": {}}}}}, Public,
		func(ctx context.Context, _ *struct{}) (*huma.StreamResponse, error) {
			if s.signing == nil {
				return nil, signing.ErrNoEngine
			}
			der, err := s.signing.CRL(ctx)
			if err != nil {
				return nil, err
			}
			return derStream(der, "application/pkix-crl"), nil
		})

	// One's own signatures.
	register(s, huma.Operation{OperationID: "signing-marks", Method: http.MethodGet, Path: "/signing/marks", Tags: tags,
		Summary: "Your saved signatures and initials"}, Browser,
		func(ctx context.Context, _ *struct{}) (*marksOutput, error) {
			m, err := s.signing.Marks(ctx, principal(ctx).User.ID)
			out := &marksOutput{}
			out.Body.Marks = m
			return out, err
		})
	register(s, bigJSON(huma.Operation{OperationID: "signing-mark-add", Method: http.MethodPost, Path: "/signing/marks", Tags: tags,
		Summary: "Save a signature or initials (a PNG picture)"}), Browser,
		func(ctx context.Context, in *struct{ Body signing.NewSignatureMark }) (*markOutput, error) {
			m, err := s.signing.AddMark(ctx, principal(ctx).User.ID, in.Body)
			return &markOutput{Body: m}, err
		})
	register(s, huma.Operation{OperationID: "signing-mark-png", Method: http.MethodGet, Path: "/signing/marks/{id}/png", Tags: tags,
		Summary:   "A saved signature's picture",
		Responses: map[string]*huma.Response{"200": {Description: "PNG", Content: map[string]*huma.MediaType{"image/png": {}}}}}, Browser,
		func(ctx context.Context, in *idParam) (*huma.StreamResponse, error) {
			png, err := s.signing.MarkPNG(ctx, principal(ctx).User.ID, in.ID)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", "image/png")
				hctx.SetHeader("Cache-Control", "private, max-age=86400")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(png)
			}}, nil
		})
	register(s, huma.Operation{OperationID: "signing-mark-default", Method: http.MethodPut, Path: "/signing/marks/{id}/default", Tags: tags,
		Summary: "Make a signature the default"}, Browser,
		func(ctx context.Context, in *idParam) (*marksOutput, error) {
			if err := s.signing.SetDefaultMark(ctx, principal(ctx).User.ID, in.ID); err != nil {
				return nil, err
			}
			m, err := s.signing.Marks(ctx, principal(ctx).User.ID)
			out := &marksOutput{}
			out.Body.Marks = m
			return out, err
		})
	register(s, huma.Operation{OperationID: "signing-mark-delete", Method: http.MethodDelete, Path: "/signing/marks/{id}", Tags: tags,
		Summary: "Remove a signature"}, Browser,
		func(ctx context.Context, in *idParam) (*struct{}, error) {
			return nil, s.signing.DeleteMark(ctx, principal(ctx).User.ID, in.ID)
		})

	// Certificates.
	register(s, huma.Operation{OperationID: "signing-certificates", Method: http.MethodGet, Path: "/signing/certificates", Tags: tags,
		Summary: "The certificates you can sign with, and Hearth's authority"}, Browser,
		func(ctx context.Context, _ *struct{}) (*certsOutput, error) {
			c, err := s.signing.CertificatesOf(ctx, suser(principal(ctx)))
			return &certsOutput{Body: c}, err
		})
	register(s, huma.Operation{OperationID: "signing-certificate-issue", Method: http.MethodPost, Path: "/signing/certificates/hearth", Tags: tags,
		Summary: "Get a certificate from Hearth's authority (replaces and revokes the last one)"}, MemberFresh,
		func(ctx context.Context, _ *struct{}) (*certsOutput, error) {
			c, err := s.signing.IssuePersonal(ctx, suser(principal(ctx)))
			return &certsOutput{Body: c}, err
		})
	register(s, huma.Operation{OperationID: "signing-certificate-revoke", Method: http.MethodDelete, Path: "/signing/certificates/hearth", Tags: tags,
		Summary: "Revoke your certificate from Hearth's authority"}, Fresh,
		func(ctx context.Context, _ *struct{}) (*certsOutput, error) {
			c, err := s.signing.RevokePersonal(ctx, suser(principal(ctx)))
			return &certsOutput{Body: c}, err
		})
	register(s, bigJSON(huma.Operation{OperationID: "signing-certificate-own", Method: http.MethodPut, Path: "/signing/certificates/own", Tags: tags,
		Summary: "Use your own certificate (a PKCS#12 file and its password); an empty file removes it. Kept with your Office settings."}), Fresh,
		func(ctx context.Context, in *struct {
			Body struct {
				P12      []byte `json:"p12"`
				Password string `json:"password" maxLength:"200"`
			}
		}) (*certsOutput, error) {
			c, err := s.signing.ImportOwn(ctx, suser(principal(ctx)), in.Body.P12, in.Body.Password)
			return &certsOutput{Body: c}, err
		})

	// Signing a file oneself.
	register(s, huma.Operation{OperationID: "signing-sign", Method: http.MethodPost, Path: "/signing/sign", Tags: tags,
		Summary: "Sign a PDF yourself: your signature on a page, with or without a certificate"}, Browser,
		func(ctx context.Context, in *struct{ Body signing.SelfSign }) (*signedOutput, error) {
			out, err := s.signing.Sign(ctx, suser(principal(ctx)), in.Body)
			return &signedOutput{Body: out}, err
		})

	register(s, huma.Operation{OperationID: "signing-file", Method: http.MethodGet, Path: "/signing/file", Tags: tags,
		Summary: "A PDF of yours, by id, as the signing screens open it"}, Browser,
		func(ctx context.Context, in *struct {
			ID int64 `query:"id"`
		}) (*struct{ Body signing.FileRef }, error) {
			f, err := s.signing.File(ctx, suser(principal(ctx)), in.ID)
			return &struct{ Body signing.FileRef }{Body: f}, err
		})

	register(s, huma.Operation{OperationID: "signing-verify", Method: http.MethodGet, Path: "/signing/verify", Tags: tags,
		Summary: "Every signature in a PDF, checked"}, Browser,
		func(ctx context.Context, in *struct {
			File int64 `query:"file"`
		}) (*verifyOutput, error) {
			v, err := s.signing.Verify(ctx, suser(principal(ctx)), in.File)
			return &verifyOutput{Body: v}, err
		})

	// Requests.
	register(s, huma.Operation{OperationID: "signing-requests", Method: http.MethodGet, Path: "/signing/requests", Tags: tags,
		Summary: "Your signing requests, and open ones other people sent for your files"}, Member,
		func(ctx context.Context, _ *struct{}) (*requestsOutput, error) {
			r, err := s.signing.Sent(ctx, suser(principal(ctx)))
			out := &requestsOutput{}
			if err != nil {
				return nil, err
			}
			out.Body.Requests = r
			out.Body.OnYourFiles, err = s.signing.OnFilesOf(ctx, suser(principal(ctx)))
			return out, err
		})
	register(s, huma.Operation{OperationID: "signing-request-create", Method: http.MethodPost, Path: "/signing/requests", Tags: tags,
		Summary: "Send a PDF for signing"}, Member,
		func(ctx context.Context, in *struct{ Body signing.NewSignRequest }) (*requestOutput, error) {
			r, err := s.signing.Create(ctx, suser(principal(ctx)), in.Body, sclient(ctx))
			return &requestOutput{Body: r}, err
		})
	register(s, huma.Operation{OperationID: "signing-request", Method: http.MethodGet, Path: "/signing/requests/{id}", Tags: tags,
		Summary: "A request: signers, fields and audit trail"}, Member,
		func(ctx context.Context, in *idParam) (*requestOutput, error) {
			r, err := s.signing.Get(ctx, suser(principal(ctx)), in.ID)
			return &requestOutput{Body: r}, err
		})
	register(s, huma.Operation{OperationID: "signing-request-document", Method: http.MethodGet, Path: "/signing/requests/{id}/document", Tags: tags,
		Summary: "A request's document as it stands", Responses: pdfResp}, Member,
		func(ctx context.Context, in *idParam) (*huma.StreamResponse, error) {
			data, name, err := s.signing.Document(ctx, suser(principal(ctx)), in.ID)
			if err != nil {
				return nil, err
			}
			return pdfStream(data, name), nil
		})
	register(s, huma.Operation{OperationID: "signing-request-remind", Method: http.MethodPost, Path: "/signing/requests/{id}/remind", Tags: tags,
		Summary: "Remind the signers whose turn it is"}, Member,
		func(ctx context.Context, in *idParam) (*requestOutput, error) {
			r, err := s.signing.Remind(ctx, suser(principal(ctx)), in.ID, sclient(ctx))
			return &requestOutput{Body: r}, err
		})
	register(s, huma.Operation{OperationID: "signing-request-cancel", Method: http.MethodPost, Path: "/signing/requests/{id}/cancel", Tags: tags,
		Summary: "Cancel a request you sent, or one on your file"}, Member,
		func(ctx context.Context, in *idParam) (*requestOutput, error) {
			r, err := s.signing.Cancel(ctx, suser(principal(ctx)), in.ID, sclient(ctx))
			return &requestOutput{Body: r}, err
		})
	register(s, huma.Operation{OperationID: "signing-request-add-signer", Method: http.MethodPost, Path: "/signing/requests/{id}/signers", Tags: tags,
		Summary: "Add a signer, and their fields, to a request that is still open"}, Member,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Body signing.LateSigner
		}) (*requestOutput, error) {
			r, err := s.signing.AddSigner(ctx, suser(principal(ctx)), in.ID, in.Body, sclient(ctx))
			return &requestOutput{Body: r}, err
		})
	register(s, huma.Operation{OperationID: "signing-request-assign", Method: http.MethodPost, Path: "/signing/requests/{id}/signers/{signer}/assign", Tags: tags,
		Summary: "Name the person for a placeholder signer of an open request"}, Member,
		func(ctx context.Context, in *struct {
			ID     int64 `path:"id"`
			Signer int64 `path:"signer"`
			Body   signing.NewRequestSigner
		}) (*requestOutput, error) {
			r, err := s.signing.Assign(ctx, suser(principal(ctx)), in.ID, in.Signer, in.Body, sclient(ctx))
			return &requestOutput{Body: r}, err
		})
	register(s, huma.Operation{OperationID: "signing-request-placeholder-remove", Method: http.MethodDelete, Path: "/signing/requests/{id}/signers/{signer}", Tags: tags,
		Summary: "Remove a placeholder signer from an open request (its fields stay in the document, empty)"}, Member,
		func(ctx context.Context, in *struct {
			ID     int64 `path:"id"`
			Signer int64 `path:"signer"`
		}) (*requestOutput, error) {
			r, err := s.signing.RemovePlaceholder(ctx, suser(principal(ctx)), in.ID, in.Signer, sclient(ctx))
			return &requestOutput{Body: r}, err
		})
	register(s, huma.Operation{OperationID: "signing-request-finish", Method: http.MethodPost, Path: "/signing/requests/{id}/finish", Tags: tags,
		Summary: "Finish without the placeholders not yet named, once everyone named has signed"}, Member,
		func(ctx context.Context, in *idParam) (*requestOutput, error) {
			r, err := s.signing.FinishWithoutRest(ctx, suser(principal(ctx)), in.ID, sclient(ctx))
			return &requestOutput{Body: r}, err
		})
	register(s, huma.Operation{OperationID: "signing-request-delete", Method: http.MethodDelete, Path: "/signing/requests/{id}", Tags: tags,
		Summary: "Delete a request that is no longer open"}, Member,
		func(ctx context.Context, in *idParam) (*struct{}, error) {
			return nil, s.signing.Delete(ctx, suser(principal(ctx)), in.ID)
		})
	// Drafts: requests being prepared (internal/signing drafts.go). A draft
	// reaches nobody: sending is signing-request-create with its id.
	register(s, huma.Operation{OperationID: "signing-drafts", Method: http.MethodGet, Path: "/signing/drafts", Tags: tags,
		Summary: "Your unsent signing requests"}, Member,
		func(ctx context.Context, _ *struct{}) (*draftsOutput, error) {
			d, err := s.signing.Drafts(ctx, suser(principal(ctx)))
			out := &draftsOutput{}
			out.Body.Drafts = d
			return out, err
		})
	register(s, huma.Operation{OperationID: "signing-draft-create", Method: http.MethodPost, Path: "/signing/drafts", Tags: tags,
		Summary: "Save a signing request as a draft"}, Member,
		func(ctx context.Context, in *struct{ Body signing.NewSignDraft }) (*draftOutput, error) {
			d, err := s.signing.SaveDraft(ctx, suser(principal(ctx)), in.Body)
			return &draftOutput{Body: d}, err
		})
	register(s, huma.Operation{OperationID: "signing-draft", Method: http.MethodGet, Path: "/signing/drafts/{id}", Tags: tags,
		Summary: "A draft, as it was left"}, Member,
		func(ctx context.Context, in *idParam) (*draftOutput, error) {
			d, err := s.signing.Draft(ctx, suser(principal(ctx)), in.ID)
			return &draftOutput{Body: d}, err
		})
	register(s, huma.Operation{OperationID: "signing-draft-update", Method: http.MethodPut, Path: "/signing/drafts/{id}", Tags: tags,
		Summary: "Save a draft's changes"}, Member,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Body signing.DraftBody
		}) (*draftOutput, error) {
			d, err := s.signing.UpdateDraft(ctx, suser(principal(ctx)), in.ID, in.Body)
			return &draftOutput{Body: d}, err
		})
	register(s, huma.Operation{OperationID: "signing-draft-delete", Method: http.MethodDelete, Path: "/signing/drafts/{id}", Tags: tags,
		Summary: "Delete a draft"}, Member,
		func(ctx context.Context, in *idParam) (*struct{}, error) {
			return nil, s.signing.DeleteDraft(ctx, suser(principal(ctx)), in.ID)
		})
	register(s, huma.Operation{OperationID: "signing-inbox", Method: http.MethodGet, Path: "/signing/inbox", Tags: tags,
		Summary: "Requests you are asked to sign"}, Browser,
		func(ctx context.Context, _ *struct{}) (*inboxOutput, error) {
			items, err := s.signing.Inbox(ctx, suser(principal(ctx)))
			out := &inboxOutput{}
			out.Body.Items = items
			return out, err
		})

	register(s, huma.Operation{OperationID: "signing-request-hold", Method: http.MethodPut, Path: "/signing/requests/{id}/hold", Tags: tags,
		Summary: "Put a request on legal hold (kept whatever the retention settings say) or release it"}, Member,
		func(ctx context.Context, in *struct {
			ID   int64 `path:"id"`
			Body struct {
				Hold bool `json:"hold"`
			}
		}) (*requestOutput, error) {
			r, err := s.signing.SetHold(ctx, suser(principal(ctx)), in.ID, in.Body.Hold, sclient(ctx))
			return &requestOutput{Body: r}, err
		})
	register(s, huma.Operation{OperationID: "signing-request-record", Method: http.MethodGet, Path: "/signing/requests/{id}/record", Tags: tags,
		Summary: "A request's sealed signing record (the signing certificate, with the audit trail attached)", Responses: pdfResp}, Member,
		func(ctx context.Context, in *idParam) (*huma.StreamResponse, error) {
			data, name, err := s.signing.Record(ctx, suser(principal(ctx)), in.ID)
			if err != nil {
				return nil, err
			}
			return pdfStream(data, name), nil
		})
	register(s, huma.Operation{OperationID: "signing-request-statement", Method: http.MethodGet, Path: "/signing/requests/{id}/statement", Tags: tags,
		Summary: "A technical description of how the request's records were produced", Responses: pdfResp}, Member,
		func(ctx context.Context, in *idParam) (*huma.StreamResponse, error) {
			data, name, err := s.signing.Statement(ctx, suser(principal(ctx)), in.ID)
			if err != nil {
				return nil, err
			}
			return pdfStream(data, name), nil
		})

	// Admins: the instance's signing settings.
	register(s, huma.Operation{OperationID: "admin-signing", Method: http.MethodGet, Path: "/admin/signing", Tags: tags,
		Summary: "Signing settings: disclosure, archive timestamps, retention, remote signing service"}, Admin,
		func(ctx context.Context, _ *struct{}) (*signingSettingsOutput, error) {
			v, err := s.signing.AdminSettings(ctx)
			return &signingSettingsOutput{Body: v}, err
		})
	register(s, huma.Operation{OperationID: "admin-signing-set", Method: http.MethodPut, Path: "/admin/signing", Tags: tags,
		Summary: "Change the signing settings"}, AdminFresh,
		func(ctx context.Context, in *struct{ Body signing.SigningSettingsInput }) (*signingSettingsOutput, error) {
			v, err := s.signing.SetAdminSettings(ctx, in.Body)
			if err == nil {
				p := principal(ctx)
				_ = audit.Record(ctx, store.New(s.pool), audit.Actor{ID: p.User.ID, Name: p.User.Username}, "signing.settings_changed",
					audit.Target{Type: "signing_settings"}, map[string]any{"archive": v.Settings.Archive, "keepCompletedDays": v.Settings.KeepCompletedDays,
						"keepClosedDays": v.Settings.KeepClosedDays, "keepEvidenceDays": v.Settings.KeepEvidenceDays, "qtspUrl": v.Settings.QTSPURL})
			}
			return &signingSettingsOutput{Body: v}, err
		})
	// A signing mail as it will look with the wording being edited, with
	// sample values (Administration, Signing, Mail wording).
	type mailPreviewIn struct {
		Body struct {
			Kind    signing.MailKind `json:"kind" enum:"invite,reminder,completed,declined,cancelled,expired,owner_completed,owner_declined,paper"`
			Wording signing.Wording  `json:"wording"`
		}
	}
	type mailPreviewOut struct {
		Body struct {
			Subject string `json:"subject"`
			HTML    string `json:"html"`
			Text    string `json:"text"`
		}
	}
	register(s, huma.Operation{OperationID: "admin-signing-mail-preview", Method: http.MethodPost, Path: "/admin/signing/mail-preview", Tags: tags,
		Summary: "A signing mail with the given wording and sample values"}, Admin,
		func(ctx context.Context, in *mailPreviewIn) (*mailPreviewOut, error) {
			out := &mailPreviewOut{}
			subject, html, err := s.signing.PreviewMail(ctx, in.Body.Kind, in.Body.Wording, false)
			if err != nil {
				return nil, err
			}
			_, text, err := s.signing.PreviewMail(ctx, in.Body.Kind, in.Body.Wording, true)
			out.Body.Subject, out.Body.HTML, out.Body.Text = subject, html, text
			return out, err
		})
	// The same mail's HTML as a page of its own, for the preview's frame:
	// served with a policy that runs no script and loads nothing, inline
	// styles only, framed by Hearth's own pages alone, so the admin sees
	// the mail as it is mailed (the page's own policy and Trusted Types
	// forbid writing it in from the page). Its button and address lead
	// nowhere (PreviewMailPage), and the sandbox opens no window.
	type mailPreviewPage struct {
		Kind    signing.MailKind `query:"kind" enum:"invite,reminder,completed,declined,cancelled,expired,owner_completed,owner_declined,paper"`
		Subject string           `query:"subject" maxLength:"200"`
		Heading string           `query:"heading" maxLength:"1000"`
	}
	register(s, withBytes("The page", []string{"text/html"}, huma.Operation{OperationID: "admin-signing-mail-preview-page", Method: http.MethodGet, Path: "/admin/signing/mail-preview", Tags: tags,
		Summary: "A signing mail's HTML with the given wording, as a page for the preview's frame"}), Admin,
		func(ctx context.Context, in *mailPreviewPage) (*huma.StreamResponse, error) {
			html, err := s.signing.PreviewMailPage(ctx, in.Kind, signing.Wording{Subject: in.Subject, Heading: in.Heading})
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", "text/html; charset=utf-8")
				hctx.SetHeader("Cache-Control", "no-store")
				hctx.SetHeader("X-Content-Type-Options", "nosniff")
				hctx.SetHeader("X-Frame-Options", "SAMEORIGIN")
				hctx.SetHeader("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'; sandbox")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write([]byte(html))
			}}, nil
		})
	register(s, huma.Operation{OperationID: "admin-signing-qtsp-check", Method: http.MethodPost, Path: "/admin/signing/qtsp-check", Tags: tags,
		Summary: "Reach the remote signing service: what it is and the credentials it offers"}, Admin,
		func(ctx context.Context, _ *struct{}) (*struct{ Body signing.QTSPCheck }, error) {
			c, err := s.signing.CheckQTSP(ctx)
			return &struct{ Body signing.QTSPCheck }{Body: c}, err
		})

	// A signer's link.
	type tokenIn struct {
		Token string `path:"token" maxLength:"100"`
	}
	register(s, huma.Operation{OperationID: "sign-link", Method: http.MethodGet, Path: "/sign/{token}", Tags: tags,
		Summary: "What a signer sees"}, SignLink,
		func(ctx context.Context, _ *tokenIn) (*signerViewOutput, error) {
			v, err := s.signing.View(ctx, linkSigner(ctx), sclient(ctx))
			return &signerViewOutput{Body: v}, err
		})
	register(s, huma.Operation{OperationID: "sign-link-document", Method: http.MethodGet, Path: "/sign/{token}/document", Tags: tags,
		Summary: "The document, as signed so far (after the identity check)", Responses: pdfResp}, SignLink,
		func(ctx context.Context, _ *tokenIn) (*huma.StreamResponse, error) {
			data, name, err := s.signing.SignerDocument(ctx, linkSigner(ctx), sclient(ctx))
			if err != nil {
				return nil, err
			}
			return pdfStream(data, name), nil
		})
	register(s, huma.Operation{OperationID: "sign-link-record", Method: http.MethodGet, Path: "/sign/{token}/record", Tags: tags,
		Summary: "The signing certificate of a completed request", Responses: pdfResp}, SignLink,
		func(ctx context.Context, _ *tokenIn) (*huma.StreamResponse, error) {
			data, name, err := s.signing.SignerRecord(ctx, linkSigner(ctx), sclient(ctx))
			if err != nil {
				return nil, err
			}
			return pdfStream(data, name), nil
		})
	register(s, huma.Operation{OperationID: "sign-link-code", Method: http.MethodPost, Path: "/sign/{token}/code", Tags: tags,
		Summary: "Mail the signer a code"}, SignLink,
		func(ctx context.Context, _ *tokenIn) (*struct{}, error) {
			return nil, s.signing.SendCode(ctx, linkSigner(ctx), sclient(ctx))
		})
	register(s, huma.Operation{OperationID: "sign-link-verify", Method: http.MethodPost, Path: "/sign/{token}/verify", Tags: tags,
		Summary: "Check the mailed code; this browser then counts as the signer's"}, SignLink,
		func(ctx context.Context, in *struct {
			Token string `path:"token" maxLength:"100"`
			Body  struct {
				Code string `json:"code" maxLength:"20"`
			}
		}) (*signVerifyOutput, error) {
			ls := linkSigner(ctx)
			proof, err := s.signing.CheckCode(ctx, ls, in.Body.Code, sclient(ctx))
			if err != nil {
				return nil, err
			}
			ls2, err := s.signing.SignerByLink(ctx, in.Token, ls.WithProof(proof))
			if err != nil {
				return nil, err
			}
			v, err := s.signing.View(ctx, ls2, sclient(ctx))
			c := http.Cookie{Name: signCookie, Value: proof, Path: signCookiePath(in.Token), HttpOnly: true, Secure: s.cfg.Secure(),
				SameSite: http.SameSiteStrictMode, MaxAge: 30 * 24 * 3600}
			return &signVerifyOutput{SetCookie: c, Body: v}, err
		})
	register(s, huma.Operation{OperationID: "sign-link-consent", Method: http.MethodPost, Path: "/sign/{token}/consent", Tags: tags,
		Summary: "Agree to sign electronically"}, SignLink,
		func(ctx context.Context, _ *tokenIn) (*signerViewOutput, error) {
			v, err := s.signing.Consent(ctx, linkSigner(ctx), sclient(ctx))
			return &signerViewOutput{Body: v}, err
		})
	register(s, huma.Operation{OperationID: "sign-link-paper", Method: http.MethodPost, Path: "/sign/{token}/paper", Tags: tags,
		Summary: "Ask to sign on paper instead (the sender is told)"}, SignLink,
		func(ctx context.Context, in *struct {
			Token string `path:"token" maxLength:"100"`
			Body  struct {
				Note string `json:"note,omitempty" maxLength:"1000"`
			}
		}) (*signerViewOutput, error) {
			v, err := s.signing.PaperCopy(ctx, linkSigner(ctx), in.Body.Note, sclient(ctx))
			return &signerViewOutput{Body: v}, err
		})
	register(s, bigJSON(huma.Operation{OperationID: "sign-link-sign", Method: http.MethodPost, Path: "/sign/{token}/sign", Tags: tags,
		Summary: "Sign: adopt a signature, fill in the fields, and sign"}), SignLink,
		func(ctx context.Context, in *struct {
			Token string `path:"token" maxLength:"100"`
			Body  signing.SignerInput
		}) (*signerViewOutput, error) {
			v, err := s.signing.SignAsSigner(ctx, linkSigner(ctx), in.Body, sclient(ctx))
			return &signerViewOutput{Body: v}, err
		})
	register(s, huma.Operation{OperationID: "sign-link-decline", Method: http.MethodPost, Path: "/sign/{token}/decline", Tags: tags,
		Summary: "Decline to sign (closes the request for everyone)"}, SignLink,
		func(ctx context.Context, in *struct {
			Token string `path:"token" maxLength:"100"`
			Body  struct {
				Reason string `json:"reason,omitempty" maxLength:"1000"`
			}
		}) (*signerViewOutput, error) {
			v, err := s.signing.DeclineAsSigner(ctx, linkSigner(ctx), in.Body.Reason, sclient(ctx))
			return &signerViewOutput{Body: v}, err
		})
}

type signingSettingsOutput struct{ Body signing.SigningSettingsView }

// signVerifyOutput is a passed code check: the view, and the cookie that
// makes this browser count as the signer's.
type signVerifyOutput struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
	Body      signing.SignerView
}
