package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/audit"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/signer/api"
	"hearth/internal/signerclient"
)

// Administration, Profile signing: which certificate signs the native
// apps' profile of contacts, calendars and mail accounts (davaccounts.go), as the profile
// signer (cmd/hearth-signer) reports and keeps it. Hearth stores none of
// it: the choice and an uploaded certificate live in the signer, so a
// self-host without a signer sees only that there is none.

// SignerCertificate is one of the signer's two certificates.
type SignerCertificate struct {
	Present  bool       `json:"present"`
	Usable   bool       `json:"usable" doc:"It signs: the server's must be publicly trusted for this domain; an uploaded one within its dates"`
	Problem  string     `json:"problem,omitempty" doc:"Why a present certificate is not usable, or why the server's could not be read"`
	Subject  string     `json:"subject,omitempty"`
	Issuer   string     `json:"issuer,omitempty"`
	NotAfter *time.Time `json:"notAfter,omitempty"`
	Trusted  bool       `json:"trusted" doc:"Its chain reaches a root in the public trust list (an Apple distribution certificate's does not: Apple's devices trust it themselves)"`
}

type profileSigningOutput struct {
	Body struct {
		Configured bool   `json:"configured" doc:"A signer is set up (SIGNER_URL)"`
		Reachable  bool   `json:"reachable" doc:"It answered just now"`
		Mode       string `json:"mode,omitempty" enum:"domain,uploaded,off" doc:"The admins' choice"`
		Active     string `json:"active,omitempty" enum:"domain,uploaded" doc:"What signs the next profile; empty: it goes out unsigned"`
		// Domain is the server's own TLS certificate for its domain.
		Domain *SignerCertificate `json:"domain,omitempty"`
		// Uploaded is the certificate an admin uploaded.
		Uploaded *SignerCertificate `json:"uploaded,omitempty"`
	}
}

type profileSigningModeInput struct {
	Body struct {
		Mode string `json:"mode" enum:"domain,uploaded,off"`
	}
}

type profileSigningUploadInput struct {
	Body struct {
		// A .p12 or .pfx file, or PEM with the certificate, its chain and
		// its key; 256 KB at most (base64: 349,528 characters).
		File     []byte `json:"file" maxLength:"349528" doc:"The file's bytes, base64"`
		Password string `json:"password,omitempty" maxLength:"1024" doc:"Opens a .p12 or .pfx file"`
	}
}

// signerCert is the web's view of one certificate.
func signerCert(c api.Certificate) *SignerCertificate {
	return &SignerCertificate{Present: c.Present, Usable: c.Usable, Problem: c.Problem, Subject: c.Subject, Issuer: c.Issuer, NotAfter: c.NotAfter, Trusted: c.Trusted}
}

// profileSigningView is the section's answer from the signer's status.
func profileSigningView(st api.Status) *profileSigningOutput {
	out := &profileSigningOutput{}
	out.Body.Configured, out.Body.Reachable = true, true
	out.Body.Mode, out.Body.Active = string(st.Mode), string(st.Active)
	out.Body.Domain, out.Body.Uploaded = signerCert(st.Domain), signerCert(st.Uploaded)
	return out
}

// signerFault turns the signer's answer into what Administration shows.
func signerFault(err error) error {
	var r *signerclient.Refused
	if errors.As(err, &r) {
		return fault.Invalid("signer_refused", r.Message)
	}
	return fault.New(http.StatusBadGateway, "signer_unreachable", "The signing service did not answer")
}

func (s *Server) registerProfileSigning() {
	tags := []string{"Profile signing"}
	// change runs one of the signer's changes and records it in the audit
	// log under what, with details from the new status.
	change := func(ctx context.Context, what string, do func() (api.Status, error), details func(api.Status) map[string]any) (*profileSigningOutput, error) {
		if s.profileSigner == nil {
			return nil, fault.Conflict("no_signer", "No signing service is set up on this server")
		}
		st, err := do()
		if err != nil {
			return nil, signerFault(err)
		}
		p := principal(ctx)
		_ = audit.Record(ctx, store.New(s.pool), audit.Actor{ID: p.User.ID, Name: p.User.Username}, what,
			audit.Target{Type: "profile_signing"}, details(st))
		return profileSigningView(st), nil
	}

	register(s, huma.Operation{OperationID: "admin-profile-signing", Method: http.MethodGet, Path: "/admin/profile-signing", Tags: tags,
		Summary: "Which certificate signs the contacts and calendars profile",
		Description: "From the profile signer. configured false: no signer is set up and profiles go out unsigned; " +
			"reachable false: it did not answer (profile downloads fail until it does)."}, Admin,
		func(ctx context.Context, _ *struct{}) (*profileSigningOutput, error) {
			if s.profileSigner == nil {
				return &profileSigningOutput{}, nil
			}
			st, err := s.profileSigner.Status(ctx)
			if err != nil {
				out := &profileSigningOutput{}
				out.Body.Configured = true
				return out, nil
			}
			return profileSigningView(st), nil
		})

	register(s, huma.Operation{OperationID: "admin-profile-signing-mode", Method: http.MethodPut, Path: "/admin/profile-signing/mode", Tags: tags,
		Summary: "Choose what signs: the server's certificate, the uploaded one, or nothing"}, AdminFresh,
		func(ctx context.Context, in *profileSigningModeInput) (*profileSigningOutput, error) {
			return change(ctx, "profile_signing.mode_changed",
				func() (api.Status, error) { return s.profileSigner.SetMode(ctx, api.ModeName(in.Body.Mode)) },
				func(st api.Status) map[string]any { return map[string]any{"mode": string(st.Mode)} })
		})

	register(s, huma.Operation{OperationID: "admin-profile-signing-upload", Method: http.MethodPut, Path: "/admin/profile-signing/certificate", Tags: tags,
		Summary:      "Upload a certificate to sign with (kept by the signer only)",
		Description:  "A .p12 or .pfx file with its password, or PEM. The signer keeps it; Hearth passes it on and keeps no copy. It becomes the mode.",
		MaxBodyBytes: 512 << 10}, AdminFresh,
		func(ctx context.Context, in *profileSigningUploadInput) (*profileSigningOutput, error) {
			return change(ctx, "profile_signing.certificate_uploaded",
				func() (api.Status, error) { return s.profileSigner.Upload(ctx, in.Body.File, in.Body.Password) },
				func(st api.Status) map[string]any {
					return map[string]any{"subject": st.Uploaded.Subject, "issuer": st.Uploaded.Issuer, "notAfter": st.Uploaded.NotAfter}
				})
		})

	register(s, huma.Operation{OperationID: "admin-profile-signing-remove", Method: http.MethodDelete, Path: "/admin/profile-signing/certificate", Tags: tags,
		Summary: "Remove the uploaded certificate (the server's certificate signs again if it was the mode)"}, AdminFresh,
		func(ctx context.Context, _ *struct{}) (*profileSigningOutput, error) {
			return change(ctx, "profile_signing.certificate_removed",
				func() (api.Status, error) { return s.profileSigner.RemoveUploaded(ctx) },
				func(st api.Status) map[string]any { return map[string]any{"mode": string(st.Mode)} })
		})
}

// errProfileNotSigned is signProfile's answer when a signer is set up but
// did not sign: it refused the profile or could not be reached.
var errProfileNotSigned = errors.New("the profile signer did not sign the profile")

// signProfile signs a profile (contacts, calendars and any mail accounts)
// when a signer is set up. There are exactly two ways a profile goes out
// unsigned, both chosen and shown in Administration, Profile signing: no
// signer is set up (SIGNER_URL empty), or the signer says nothing signs
// now (the admins chose Unsigned, or the chosen certificate cannot sign).
// Every other answer (a refusal, an error, no answer) is
// errProfileNotSigned, and the download fails: serving the profile
// unsigned then would hide a signer that rejects what Hearth makes (as
// mail profiles were, unseen, before the signer took mail accounts) and
// would hand out an unsigned profile the admins asked to be signed.
func (s *Server) signProfile(ctx context.Context, profile []byte) ([]byte, error) {
	if s.profileSigner == nil {
		return profile, nil
	}
	signed, err := s.profileSigner.Sign(ctx, profile)
	switch {
	case err == nil:
		return signed, nil
	case errors.Is(err, signerclient.ErrUnsigned):
		return profile, nil
	}
	// The signer's refusal names keys and kinds only, never a value: the
	// log may carry it whole, so an admin reads why.
	s.log.ErrorContext(ctx, "profile signing failed; the download fails", "err", err)
	return nil, errProfileNotSigned
}
