package httpapi

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/fault"
	"hearth/internal/kerbsignin"
)

// Kerberos sign-in (internal/kerbsignin; docs/decisions.md, "Kerberos
// sign-in"): the sign-in page's request, answered the HTTP Negotiate way
// (RFC 4559), the confirmation before security changes, and
// Administration, Sign-in, Kerberos.
//
// The exchange is one request the page makes with fetch: the first answer
// is 401 with "WWW-Authenticate: Negotiate"; a browser that has a ticket
// for Hearth's service principal sends the request again with
// "Authorization: Negotiate <token>" by itself, and gets the same answer
// as a password sign-in (the session cookie and the Boot), with the
// mutual-authentication token in WWW-Authenticate. A browser that has none
// hands the 401 to the page, which says so. A reverse proxy in front of
// Hearth must pass the Authorization header through and must not answer
// the 401 itself (docs/admin-manual.md, "Kerberos sign-in").

// kerberosInput is the request: its Negotiate token, when the browser
// sent one.
type kerberosInput struct {
	Authorization string `header:"Authorization" maxLength:"90000"`
}

// kerberosOutput is a sign-in's answer with the mutual-authentication
// token.
type kerberosOutput struct {
	SetCookie       []string `header:"Set-Cookie"`
	WWWAuthenticate string   `header:"WWW-Authenticate"`
	Body            Boot
}

// negotiate is the 401 that asks the browser for a token.
func negotiate() error {
	f := kerbsignin.ErrChallenge
	return &apiError{Status: f.Status, Code: f.Code, Message: f.Message,
		headers: http.Header{"Www-Authenticate": {"Negotiate"}}}
}

// mutualHeader is the WWW-Authenticate value carrying the reply token
// ("" when there is none to send).
func mutualHeader(reply []byte) string {
	if len(reply) == 0 {
		return ""
	}
	return "Negotiate " + base64.StdEncoding.EncodeToString(reply)
}

type kerberosAdminOutput struct {
	Body struct {
		Settings kerbsignin.KerberosSettings `json:"settings"`
		Status   kerbsignin.KeytabStatus     `json:"status"`
	}
}

type kerberosSaveInput struct {
	Body kerbsignin.KerberosInput
}

func (s *Server) registerKerberos() {
	tags := []string{"Sign-in"}
	register(s, huma.Operation{OperationID: "signin-kerberos", Method: http.MethodPost, Path: "/auth/kerberos", Tags: tags,
		Summary: "Sign in with the computer's Kerberos ticket (HTTP Negotiate)",
		Description: "Without an Authorization header: 401 with WWW-Authenticate: Negotiate. With \"Authorization: Negotiate <SPNEGO token>\": " +
			"the same answer as a password sign-in (a second step may follow), with the mutual-authentication token in WWW-Authenticate; " +
			"403 kerberos_* when the token is refused (no ticket, a clock more than 5 minutes off, another realm, no account); 404 while Kerberos is off.",
		Errors: []int{401, 403, 404, 429}}, Public,
		func(ctx context.Context, in *kerberosInput) (*kerberosOutput, error) {
			out, err := s.kerberos.SignIn(ctx, clientOf(ctx), in.Authorization)
			if errors.Is(err, kerbsignin.ErrChallenge) {
				return nil, negotiate()
			}
			countSignin("kerberos", err)
			if err != nil {
				return nil, err
			}
			res, err := s.signedIn(ctx, out.Result)
			if err != nil {
				return nil, err
			}
			return &kerberosOutput{SetCookie: res.SetCookie, WWWAuthenticate: mutualHeader(out.Reply), Body: res.Body}, nil
		})

	register(s, huma.Operation{OperationID: "confirm-kerberos", Method: http.MethodPost, Path: "/auth/confirm/kerberos", Tags: tags,
		Summary:     "Confirm it is you with a fresh Kerberos ticket before security changes",
		Description: "The Negotiate exchange as for signing in; the ticket must be the signed-in account's.",
		Errors:      []int{401, 403, 404}}, Browser,
		func(ctx context.Context, in *kerberosInput) (*kerberosOutput, error) {
			p := principal(ctx)
			reply, err := s.kerberos.Confirm(ctx, clientOf(ctx), p.Session, in.Authorization)
			if errors.Is(err, kerbsignin.ErrChallenge) {
				return nil, negotiate()
			}
			if err != nil {
				return nil, err
			}
			b, err := s.boot(ctx, p.Session)
			return &kerberosOutput{WWWAuthenticate: mutualHeader(reply), Body: b}, err
		})

	admin := []string{"Administration"}
	register(s, huma.Operation{OperationID: "admin-kerberos", Method: http.MethodGet, Path: "/admin/kerberos", Tags: admin,
		Summary: "Kerberos sign-in: the settings and whether the keytab loads"}, Admin,
		func(ctx context.Context, _ *empty) (*kerberosAdminOutput, error) {
			st, status, err := s.kerberos.Get(ctx)
			out := &kerberosAdminOutput{}
			out.Body.Settings, out.Body.Status = st, status
			return out, err
		})

	register(s, huma.Operation{OperationID: "admin-kerberos-save", Method: http.MethodPut, Path: "/admin/kerberos", Tags: admin,
		Summary: "Save Kerberos sign-in", MaxBodyBytes: 128 << 10}, AdminFresh,
		func(ctx context.Context, in *kerberosSaveInput) (*kerberosAdminOutput, error) {
			st, status, err := s.kerberos.Save(ctx, actor(principal(ctx)), in.Body)
			out := &kerberosAdminOutput{}
			out.Body.Settings, out.Body.Status = st, status
			return out, err
		})
}

// errKerberosOff is unused by the routes (internal/kerbsignin answers
// 404 itself) and kept out: nothing here may differ from the service.
var _ = fault.New
