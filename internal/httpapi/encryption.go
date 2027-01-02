package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/db/store"
	"hearth/internal/e2ee"
	"hearth/internal/files"
)

// The encryption API (decisions.md, "file encryption"): a folder's
// encryption, people's end-to-end keys, end-to-end folders' metadata, and
// the admin's overview. The server only stores and checks shapes here;
// every key that opens anything stays on the device.

type cryptOutput struct {
	Body struct {
		// Crypt is absent when the folder is not encrypted (the
		// document cannot say null for an object).
		Crypt *files.Crypt `json:"crypt,omitempty"`
	}
}

// sealedBody is the request body that carries an end-to-end folder's
// sealed metadata, or a link's manifest of it: both grow with the folder,
// to e2ee's 16 MB, a third more in base64. Huma's own 1 MB is reached at
// some two thousand files.
const sealedBody = 24 << 20

type cryptSetInput struct {
	Body struct {
		Path string `json:"path" maxLength:"4096"`
		Mode string `json:"mode" enum:"rest,e2ee,none"`
		// Envelope is the first metadata, signed, for end to end.
		Envelope []byte `json:"envelope,omitempty" maxLength:"22369622"`
	}
}

type identityOutput struct{ Body e2ee.Identity }

type identityInput struct {
	Body struct {
		Public        []byte `json:"public" maxLength:"2048"`
		SealedPrivate []byte `json:"sealedPrivate" maxLength:"4096"`
		PassWrap      []byte `json:"passWrap" maxLength:"4096"`
		RecoveryWrap  []byte `json:"recoveryWrap" maxLength:"4096"`
	}
}

type passWrapInput struct {
	Body struct {
		Fingerprint string `json:"fingerprint" maxLength:"64"`
		PassWrap    []byte `json:"passWrap" maxLength:"4096"`
	}
}

type personInput struct {
	Username string `path:"username" maxLength:"64"`
}

type personOutput struct{ Body e2ee.PublicKeys }

type metadataOutput struct{ Body files.E2EEFolder }

type metadataPutInput struct {
	Body struct {
		Path     string `json:"path" maxLength:"4096"`
		Counter  int64  `json:"counter" minimum:"2"`
		Envelope []byte `json:"envelope" maxLength:"22369622"`
	}
}

type cryptAdminOutput struct {
	Body struct {
		// Folders encrypted at rest and end to end, and those converting.
		Rest       int64 `json:"rest"`
		E2EE       int64 `json:"e2ee"`
		Converting int64 `json:"converting"`
		// Reviewed: whether an independent review of the design and code
		// has been done. False until one has.
		Reviewed bool `json:"reviewed"`
	}
}

func (s *Server) registerEncryption() {
	tags := []string{"Encryption"}
	reg := func(op huma.Operation) huma.Operation { op.Tags = tags; return op }
	ids := e2ee.NewIdentities(s.pool)

	register(s, reg(huma.Operation{OperationID: "crypt-folder", Method: http.MethodGet, Path: "/crypt/folder",
		Summary: "A folder's encryption (null: none)"}), Browser,
		func(ctx context.Context, in *pathQuery) (*cryptOutput, error) {
			c, err := s.files.CryptOf(ctx, fuser(principal(ctx)), in.Path)
			out := &cryptOutput{}
			out.Body.Crypt = c
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "crypt-folder-set", Method: http.MethodPut, Path: "/crypt/folder",
		Summary: "Turn a folder's encryption on (at rest or end to end) or off", MaxBodyBytes: sealedBody}), Member,
		func(ctx context.Context, in *cryptSetInput) (*cryptOutput, error) {
			c, err := s.files.SetEncryption(ctx, fuser(principal(ctx)), in.Body.Path, in.Body.Mode, in.Body.Envelope)
			out := &cryptOutput{}
			out.Body.Crypt = c
			return out, err
		})

	register(s, reg(huma.Operation{OperationID: "crypt-identity", Method: http.MethodGet, Path: "/crypt/identity",
		Summary: "One's own end-to-end keys (the private part sealed)"}), Browser,
		func(ctx context.Context, _ *struct{}) (*identityOutput, error) {
			p := principal(ctx)
			id, err := ids.Get(ctx, p.User.ID)
			id.Username = p.User.Username
			return &identityOutput{Body: id}, err
		})

	put := func(replace bool) func(context.Context, *identityInput) (*identityOutput, error) {
		return func(ctx context.Context, in *identityInput) (*identityOutput, error) {
			b := in.Body
			p := principal(ctx)
			id, err := ids.Put(ctx, p.User.ID, e2ee.Identity{Public: b.Public, SealedPrivate: b.SealedPrivate,
				PassWrap: b.PassWrap, RecoveryWrap: b.RecoveryWrap}, replace)
			id.Username = p.User.Username
			return &identityOutput{Body: id}, err
		}
	}
	register(s, reg(huma.Operation{OperationID: "crypt-identity-create", Method: http.MethodPost, Path: "/crypt/identity",
		Summary: "Set up one's end-to-end keys (made on the device)", DefaultStatus: 201}), Browser, put(false))

	register(s, reg(huma.Operation{OperationID: "crypt-identity-reset", Method: http.MethodPut, Path: "/crypt/identity",
		Summary: "Replace one's end-to-end keys (what the old ones opened is lost to this person)"}), Fresh, put(true))

	register(s, reg(huma.Operation{OperationID: "crypt-passphrase", Method: http.MethodPut, Path: "/crypt/identity/passphrase",
		Summary: "A new passphrase: the account key's new wrap"}), Browser,
		func(ctx context.Context, in *passWrapInput) (*struct{}, error) {
			return nil, ids.SetPassWrap(ctx, principal(ctx).User.ID, in.Body.Fingerprint, in.Body.PassWrap)
		})

	register(s, reg(huma.Operation{OperationID: "crypt-person", Method: http.MethodGet, Path: "/crypt/people/{username}",
		Summary: "Someone's public keys, to share an end-to-end folder with them"}), Member,
		func(ctx context.Context, in *personInput) (*personOutput, error) {
			p, err := ids.Public(ctx, in.Username)
			return &personOutput{Body: p}, err
		})

	register(s, reg(huma.Operation{OperationID: "crypt-metadata", Method: http.MethodGet, Path: "/crypt/metadata",
		Summary: "The signed metadata of the end-to-end folder at or above a path"}), Browser,
		func(ctx context.Context, in *pathQuery) (*metadataOutput, error) {
			f, err := s.files.E2EEMetadata(ctx, fuser(principal(ctx)), in.Path)
			return &metadataOutput{Body: f}, err
		})

	register(s, reg(huma.Operation{OperationID: "crypt-metadata-put", Method: http.MethodPut, Path: "/crypt/metadata",
		Summary: "Store an end-to-end folder's next metadata (counter one above the stored one)", MaxBodyBytes: sealedBody}), Browser,
		func(ctx context.Context, in *metadataPutInput) (*metadataOutput, error) {
			f, err := s.files.PutE2EEMetadata(ctx, fuser(principal(ctx)), in.Body.Path, in.Body.Counter, in.Body.Envelope)
			return &metadataOutput{Body: f}, err
		})

	register(s, huma.Operation{OperationID: "admin-crypt", Method: http.MethodGet, Path: "/admin/crypt", Tags: []string{"Administration"},
		Summary: "Encryption on this instance"}, Admin,
		func(ctx context.Context, _ *struct{}) (*cryptAdminOutput, error) {
			c, err := store.New(s.pool).CryptFolderCounts(ctx)
			out := &cryptAdminOutput{}
			out.Body.Rest, out.Body.E2EE, out.Body.Converting = c.Rest, c.E2ee, c.Converting
			return out, err
		})
}
