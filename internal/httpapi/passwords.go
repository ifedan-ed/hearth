package httpapi

import (
	"context"
	"io"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/fault"
	"hearth/internal/passwords"
	"hearth/internal/vaultwarden"
)

// Passwords (internal/passwords): the person's state and settings, making
// their vault account, the sealed key behind "Unlock with Hearth's
// sign-in", whom an organisation can add, and the relay to Vaultwarden.
// Every route is for members' browsers (Member): guests have no
// Passwords, and an app password never reaches a vault.

var errPasswordsOff = fault.New(404, "passwords_off", "Passwords is not set up on this server")

// pwPerson is who a Passwords call is for, with whether this sign-in
// passed a second factor (Member access means a session is always there).
func pwPerson(p *Principal) passwords.Person {
	return passwords.Person{ID: p.User.ID, Username: p.User.Username, DisplayName: p.User.DisplayName,
		SecondFactor: p.Session != nil && p.Session.SecondFactor()}
}

type passwordsStateOutput struct{ Body passwords.State }

type pwKDF struct {
	Type        int  `json:"type" enum:"0,1" doc:"0 PBKDF2-SHA256, 1 Argon2id"`
	Iterations  int  `json:"iterations" minimum:"1"`
	Memory      *int `json:"memory,omitempty" doc:"Argon2id memory in MiB"`
	Parallelism *int `json:"parallelism,omitempty"`
}

type passwordsCreateInput struct {
	Body struct {
		// The browser's derived and wrapped values; never the vault password.
		AuthHash          string `json:"authHash" maxLength:"128"`
		WrappedUserKey    string `json:"wrappedUserKey" maxLength:"1024"`
		PublicKey         string `json:"publicKey" maxLength:"4096"`
		WrappedPrivateKey string `json:"wrappedPrivateKey" maxLength:"8192"`
		KDF               pwKDF  `json:"kdf"`
		UnlockWithSignin  bool   `json:"unlockWithSignin"`
		// The 64-byte user key, only with UnlockWithSignin.
		UserKey []byte `json:"userKey,omitempty" maxLength:"128"`
	}
}

type passwordsSettingsInput struct {
	Body struct {
		Settings passwords.Settings `json:"settings"`
		// The user key from the unlocked vault, when turning "Unlock with
		// Hearth's sign-in" on.
		UserKey []byte `json:"userKey,omitempty" maxLength:"128"`
	}
}

// passwordsQRInput is the secret Vaultwarden handed out for two-step
// login (in the body: never in a URL or a log).
type passwordsQRInput struct {
	Body struct {
		Key string `json:"key" minLength:"32" maxLength:"32" pattern:"^[A-Za-z2-7]+$"`
	}
}

type passwordsQROutput struct {
	Body struct {
		URI string `json:"uri" doc:"The otpauth:// link"`
		QR  string `json:"qr" doc:"The link as an SVG QR code"`
	}
}

type passwordsKeyOutput struct {
	Body struct {
		UserKey []byte `json:"userKey"`
	}
}

// pwHolder is a person who has a vault, for adding to an organisation.
type pwHolder struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email"`
}

type passwordsPeopleOutput struct {
	Body struct {
		People []pwHolder `json:"people"`
	}
}

type passwordsTeamInput struct {
	ID int64 `path:"id"`
}

// passwordsRelayInput is one call for Vaultwarden. The body is read as a
// stream (attachments may be large); the service caps it.
type passwordsRelayInput struct {
	Path string `path:"path" maxLength:"512"`
	streamBody
	ContentType string `header:"Content-Type"`
	Query       relayQuery
}

// relayQuery is the call's query string as sent (Vaultwarden reads its
// own keys from it: a sync's excludeDomains, an attachment's token).
type relayQuery struct{ raw string }

// Resolve keeps the raw query.
func (q *relayQuery) Resolve(ctx huma.Context) []error {
	q.raw = ctx.URL().RawQuery
	return nil
}

type passwordsRelayOutput struct {
	Status      int
	ContentType string `header:"Content-Type"`
	Body        []byte
}

func (s *Server) registerPasswords() {
	tags := []string{"passwords"}
	need := func() error {
		if s.passwords == nil {
			return errPasswordsOff
		}
		return nil
	}

	register(s, huma.Operation{OperationID: "passwords-state", Method: http.MethodGet, Path: "/passwords", Tags: tags,
		Summary: "The person's Passwords state and settings"}, Member,
		func(ctx context.Context, _ *empty) (*passwordsStateOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			st, err := s.passwords.State(ctx, pwPerson(principal(ctx)))
			return &passwordsStateOutput{Body: st}, err
		})

	register(s, huma.Operation{OperationID: "passwords-create", Method: http.MethodPost, Path: "/passwords/account", Tags: tags,
		Summary: "Make the person's vault account from the keys their browser made"}, Member,
		func(ctx context.Context, in *passwordsCreateInput) (*passwordsStateOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			b := in.Body
			st, err := s.passwords.Create(ctx, pwPerson(principal(ctx)), clientOf(ctx).IP, passwords.NewVault{
				AuthHash: b.AuthHash, WrappedUserKey: b.WrappedUserKey, PublicKey: b.PublicKey, WrappedPrivateKey: b.WrappedPrivateKey,
				KDF:              vaultwarden.KDF{Type: b.KDF.Type, Iterations: b.KDF.Iterations, Memory: b.KDF.Memory, Parallelism: b.KDF.Parallelism},
				UnlockWithSignin: b.UnlockWithSignin, UserKey: b.UserKey,
			})
			return &passwordsStateOutput{Body: st}, err
		})

	register(s, huma.Operation{OperationID: "passwords-settings", Method: http.MethodPut, Path: "/passwords/settings", Tags: tags,
		Summary: "Change the person's Passwords settings"}, Member,
		func(ctx context.Context, in *passwordsSettingsInput) (*passwordsStateOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			st, err := s.passwords.SetSettings(ctx, pwPerson(principal(ctx)), in.Body.Settings, in.Body.UserKey)
			return &passwordsStateOutput{Body: st}, err
		})

	// POST: it hands out a key and is recorded, so it carries the CSRF
	// token like any change.
	register(s, huma.Operation{OperationID: "passwords-unlock", Method: http.MethodPost, Path: "/passwords/unlock", Tags: tags,
		Summary: "The vault key, for unlocking with Hearth's sign-in"}, Member,
		func(ctx context.Context, _ *empty) (*passwordsKeyOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			key, err := s.passwords.SigninKey(ctx, pwPerson(principal(ctx)))
			out := &passwordsKeyOutput{}
			out.Body.UserKey = key
			return out, err
		})

	// POST: the secret travels in the body, and only with the CSRF token.
	register(s, huma.Operation{OperationID: "passwords-two-step-qr", Method: http.MethodPost, Path: "/passwords/two-step/qr", Tags: tags,
		Summary: "The QR code for turning on two-step login in Bitwarden's apps"}, Member,
		func(ctx context.Context, in *passwordsQRInput) (*passwordsQROutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			out := &passwordsQROutput{}
			var err error
			out.Body.URI, out.Body.QR, err = s.passwords.TwoStepQR(ctx, pwPerson(principal(ctx)), in.Body.Key)
			return out, err
		})

	register(s, huma.Operation{OperationID: "passwords-people", Method: http.MethodGet, Path: "/passwords/people", Tags: tags,
		Summary: "Find people who have a vault, to add to an organisation"}, Member,
		func(ctx context.Context, in *peopleInput) (*passwordsPeopleOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			found, err := s.users.SearchPeople(ctx, in.Q, 20)
			if err != nil {
				return nil, err
			}
			people := make([]pwHolder, 0, len(found))
			for _, f := range found {
				if !f.Guest {
					people = append(people, pwHolder{ID: f.ID, Username: f.Username, DisplayName: f.DisplayName})
				}
			}
			return s.withVaults(ctx, people)
		})

	register(s, huma.Operation{OperationID: "passwords-team", Method: http.MethodGet, Path: "/passwords/teams/{id}", Tags: tags,
		Summary: "The members of one of the person's teams who have a vault"}, Member,
		func(ctx context.Context, in *passwordsTeamInput) (*passwordsPeopleOutput, error) {
			if err := need(); err != nil {
				return nil, err
			}
			_, members, err := s.teams.Get(ctx, teamActor(principal(ctx)), in.ID)
			if err != nil {
				return nil, err
			}
			people := make([]pwHolder, 0, len(members))
			for _, m := range members {
				if !m.Guest {
					people = append(people, pwHolder{ID: m.ID, Username: m.Username, DisplayName: m.DisplayName})
				}
			}
			return s.withVaults(ctx, people)
		})

	relay := func(method string) {
		register(s, huma.Operation{OperationID: "passwords-vault-" + strings.ToLower(method), Method: method, Path: "/passwords/vault/{path...}", Tags: tags,
			Summary: "One of the vault's calls, passed to Vaultwarden as the person (an allowed list; internal/passwords)"}, Member,
			func(ctx context.Context, in *passwordsRelayInput) (*passwordsRelayOutput, error) {
				if err := need(); err != nil {
					return nil, err
				}
				// A DELETE may carry a body too (turning two-step login off).
				var body io.Reader
				if method != http.MethodGet {
					body = in.body
				}
				res, err := s.passwords.Pass(ctx, pwPerson(principal(ctx)), passwords.Call{
					Method: method, Path: "/" + in.Path, RawQuery: in.Query.raw, ContentType: in.ContentType, Body: body, IP: clientOf(ctx).IP,
				})
				if err != nil {
					return nil, err
				}
				ct := res.ContentType
				if ct == "" {
					ct = "application/octet-stream"
				}
				return &passwordsRelayOutput{Status: res.Status, ContentType: ct, Body: res.Body}, nil
			})
	}
	for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
		relay(m)
	}
}

// withVaults keeps the people who have a vault, with its sign-in name.
func (s *Server) withVaults(ctx context.Context, people []pwHolder) (*passwordsPeopleOutput, error) {
	ids := make([]int64, len(people))
	for i, p := range people {
		ids[i] = p.ID
	}
	holders, err := s.passwords.Holders(ctx, ids)
	if err != nil {
		return nil, err
	}
	email := make(map[int64]string, len(holders))
	for _, h := range holders {
		email[h.UserID] = h.Email
	}
	out := &passwordsPeopleOutput{}
	out.Body.People = []pwHolder{}
	for _, p := range people {
		if e, ok := email[p.ID]; ok {
			p.Email = e
			out.Body.People = append(out.Body.People, p)
		}
	}
	return out, nil
}
