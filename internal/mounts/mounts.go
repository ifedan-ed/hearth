// Package mounts is external storage as people manage it: admins mount
// storage for everyone (or some groups); members mount their own. Each
// mount is a row (external_mounts) with its kind's plain settings and its
// secrets sealed with the master key; internal/storage/external turns it
// into a backend, and internal/files shows it as a folder.
//
// Cloud drives (Google Drive, OneDrive, Dropbox) are connected through the
// provider's consent page: Connect gives the address to send the browser
// to, and Finish stores the refresh token it brings back.
package mounts

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"
	"golang.org/x/oauth2"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/kv"
	"hearth/internal/secretbox"
	"hearth/internal/storage"
	"hearth/internal/storage/external"
)

// Mount is one external storage as its manager sees it: plain settings,
// and only the names of the secrets that are set.
type Mount struct {
	ID       int64             `json:"id"`
	Name     string            `json:"name"`
	Kind     string            `json:"kind"`
	Params   map[string]string `json:"params"`
	Secrets  []string          `json:"secrets"`
	ReadOnly bool              `json:"readOnly"`
	GroupIDs []int64           `json:"groupIds"`
	Global   bool              `json:"global"`
}

// Input is what a manager sends. Secrets left out keep their stored value.
type Input struct {
	Name     string            `json:"name" maxLength:"64"`
	Kind     string            `json:"kind" maxLength:"32"`
	Params   map[string]string `json:"params"`
	Secret   map[string]string `json:"secret,omitempty"`
	ReadOnly bool              `json:"readOnly,omitempty"`
	GroupIDs []int64           `json:"groupIds,omitempty" maxItems:"100"`
}

// Service manages mounts.
type Service struct {
	pool        *pgxpool.Pool
	kv          valkey.Client
	box         *secretbox.Box
	files       *files.Service
	localRoots  []string
	callbackURL string
	// ownDialer makes the connections of mounts that have an owner
	// (external.OwnDialer: the open internet only).
	ownDialer *net.Dialer
	// owners are the other parts of Hearth that connect cloud drives
	// through this consent flow, by name (AddOAuthOwner).
	owners map[string]OAuthOwner
}

// New makes the Service. localRoots are the server folders admins may
// mount (EXTERNAL_LOCAL_ROOTS); publicURL is Hearth's address, for the
// OAuth callback; ownAllowPrivate (EXTERNAL_OWN_ALLOW_PRIVATE, tests on
// one machine) lets people's own mounts reach private addresses.
func New(pool *pgxpool.Pool, c valkey.Client, box *secretbox.Box, f *files.Service, localRoots []string, publicURL string, ownAllowPrivate bool) *Service {
	return &Service{pool: pool, kv: c, box: box, files: f, localRoots: localRoots, callbackURL: publicURL + "/api/v1/mounts/oauth/callback",
		ownDialer: external.OwnDialer(ownAllowPrivate), owners: map[string]OAuthOwner{}}
}

func secretContext(id int64) string { return "mount:" + strconv.FormatInt(id, 10) }

// secrets opens a mount's sealed secrets.
func (s *Service) secrets(id int64, sealed []byte) (map[string]string, error) {
	out := map[string]string{}
	if len(sealed) == 0 {
		return out, nil
	}
	raw, err := s.box.Open(sealed, secretContext(id))
	if err != nil {
		return nil, err
	}
	return out, json.Unmarshal(raw, &out)
}

func (s *Service) seal(id int64, secrets map[string]string) ([]byte, error) {
	raw, _ := json.Marshal(secrets)
	return s.box.Seal(raw, secretContext(id))
}

// Opener is files.Service's way to open an external mount. Whose the
// mount is, is read from its row here (files does not carry it, and
// which addresses a mount may reach must not rest on what a caller
// says): one query each time a mount's backend is built, which files
// then keeps.
func (s *Service) Opener() files.ExternalOpener {
	return func(ctx context.Context, m files.ExternalMount) (storage.Backend, error) {
		row, err := store.New(s.pool).GetExternalMount(ctx, m.ID)
		if db.NotFound(err) {
			return nil, files.ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		return s.open(ctx, m, row.OwnerID != nil)
	}
}

// open builds a mount's backend. A mount with an owner (owned) reaches
// the open internet only (external.OwnDialer); the admins' mounts reach
// the local network too, which is what a NAS needs. That is the whole
// rule: there is no per-mount switch.
func (s *Service) open(ctx context.Context, m files.ExternalMount, owned bool) (storage.Backend, error) {
	sec, err := s.secrets(m.ID, m.Secret)
	if err != nil {
		return nil, err
	}
	cfg := external.Config{Kind: m.Kind, Params: m.Params, Secret: sec}
	if m.ReadOnly {
		cfg.Params["read_only"] = "true"
	}
	opts := external.Options{LocalRoots: s.localRoots, SaveSecret: func(name, value string) error {
		// A provider rotated a token: keep the new one, sealed.
		was := sec[name]
		sec[name] = value
		return s.keepRotated(context.WithoutCancel(ctx), m.ID, name, was, value)
	}}
	if owned {
		opts.Dialer = s.ownDialer
	}
	return external.Open(ctx, cfg, opts)
}

// keepRotated stores the value a provider put in place of was, among the
// mount's secrets as they are stored now: they may have been changed since
// this backend was opened. When was itself has been replaced (the mount
// was connected anew), the stored one stays.
func (s *Service) keepRotated(ctx context.Context, id int64, name, was, value string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var old []byte
		if err := tx.QueryRow(ctx, "SELECT secret_enc FROM external_mounts WHERE id = $1 FOR UPDATE", id).Scan(&old); err != nil {
			return err
		}
		stored, err := s.secrets(id, old)
		if err != nil {
			return err
		}
		if stored[name] != was {
			return nil
		}
		stored[name] = value
		sealed, err := s.seal(id, stored)
		if err != nil {
			return err
		}
		return store.New(tx).SetExternalSecret(ctx, store.SetExternalSecretParams{ID: id, SecretEnc: sealed})
	})
}

// Kinds lists the kinds one may mount (server folders: admins only).
func Kinds(admin bool) []external.Kind {
	var out []external.Kind
	for _, k := range external.Kinds() {
		if k.Name == "local" && !admin {
			continue
		}
		out = append(out, k)
	}
	return out
}

func toMount(r store.ExternalMount, secretNames []string) Mount {
	params := map[string]string{}
	_ = json.Unmarshal(r.Params, &params)
	if secretNames == nil {
		secretNames = []string{}
	}
	return Mount{ID: r.ID, Name: r.Name, Kind: r.Kind, Params: params, Secrets: secretNames, ReadOnly: r.ReadOnly,
		GroupIDs: append([]int64{}, r.GroupIds...), Global: r.OwnerID == nil}
}

// List gives the admins' mounts (owner nil) or one person's own.
func (s *Service) List(ctx context.Context, owner *int64) ([]Mount, error) {
	rows, err := store.New(s.pool).ListExternalMounts(ctx, owner)
	if err != nil {
		return nil, err
	}
	out := make([]Mount, len(rows))
	for i, r := range rows {
		sec, _ := s.secrets(r.ID, r.SecretEnc)
		names := make([]string, 0, len(sec))
		for k, v := range sec {
			if v != "" {
				names = append(names, k)
			}
		}
		out[i] = toMount(r, names)
	}
	return out, nil
}

// get loads a mount its manager may change: an admin's (owner nil) or
// the person's own.
func (s *Service) get(ctx context.Context, id int64, owner *int64) (store.ExternalMount, error) {
	r, err := store.New(s.pool).GetExternalMount(ctx, id)
	if db.NotFound(err) {
		return r, files.ErrNotFound
	}
	if err != nil {
		return r, err
	}
	if (owner == nil) != (r.OwnerID == nil) || (owner != nil && *owner != *r.OwnerID) {
		return r, files.ErrNotFound
	}
	return r, nil
}

// validate checks a mount's settings against its kind, keeping stored
// secrets that were not sent again.
func (s *Service) validate(in Input, admin bool, stored map[string]string) (external.Config, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len([]rune(in.Name)) > 64 || strings.ContainsAny(in.Name, "/\\") {
		return external.Config{}, fault.Invalid("mount_name", "Use 1 to 64 characters, no slashes")
	}
	if in.Kind == "local" && !admin {
		return external.Config{}, files.ErrForbidden
	}
	sec := map[string]string{}
	for k, v := range stored {
		sec[k] = v
	}
	for k, v := range in.Secret {
		sec[k] = v
	}
	params := map[string]string{}
	for k, v := range in.Params {
		params[k] = v
	}
	cfg := external.Config{Kind: in.Kind, Params: params, Secret: sec}
	// Validate names fields and rules, never values, so its words can be
	// shown as they are.
	if err := cfg.Validate(external.Options{LocalRoots: s.localRoots}); err != nil {
		return cfg, fault.Invalid("mount_settings", err.Error())
	}
	return cfg, nil
}

func target(id int64, name string) audit.Target {
	return audit.Target{Type: "mount", ID: id, Name: name}
}

// Save creates (id 0) or updates a mount. owner nil: an admin's, offered
// to everyone or to groupIDs.
func (s *Service) Save(ctx context.Context, actor audit.Actor, owner *int64, id int64, in Input, admin bool) (Mount, error) {
	var stored map[string]string
	var row store.ExternalMount
	var err error
	if id != 0 {
		if row, err = s.get(ctx, id, owner); err != nil {
			return Mount{}, err
		}
		if in.Kind != row.Kind {
			return Mount{}, fault.Invalid("mount_kind", "The kind of a mount cannot change")
		}
		if stored, err = s.secrets(row.ID, row.SecretEnc); err != nil {
			return Mount{}, err
		}
	}
	cfg, err := s.validate(in, admin, stored)
	if err != nil {
		return Mount{}, err
	}
	if owner != nil {
		in.GroupIDs = nil
	}
	params, _ := json.Marshal(cfg.Params)
	groups := in.GroupIDs
	if groups == nil {
		groups = []int64{}
	}
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		action := audit.MountChanged
		if id == 0 {
			r, err := q.CreateExternalMount(ctx, store.CreateExternalMountParams{OwnerID: owner, Name: strings.TrimSpace(in.Name),
				Kind: in.Kind, Params: params, ReadOnly: in.ReadOnly, GroupIds: groups})
			if err != nil {
				return err
			}
			id, action = r.ID, audit.MountCreated
		} else if err := q.UpdateExternalMount(ctx, store.UpdateExternalMountParams{ID: id, Name: strings.TrimSpace(in.Name),
			Params: params, ReadOnly: in.ReadOnly, GroupIds: groups}); err != nil {
			return err
		}
		sealed, err := s.seal(id, cfg.Secret)
		if err != nil {
			return err
		}
		if err := q.SetExternalSecret(ctx, store.SetExternalSecretParams{ID: id, SecretEnc: sealed}); err != nil {
			return err
		}
		// Only the kind and name: never a setting that could be a secret.
		return audit.Record(ctx, q, actor, action, target(id, in.Name), map[string]any{"kind": in.Kind, "global": owner == nil})
	})
	if err != nil {
		return Mount{}, err
	}
	s.files.ForgetExternal(id)
	s.files.Invalidate()
	list, err := s.List(ctx, owner)
	if err != nil {
		return Mount{}, err
	}
	for _, m := range list {
		if m.ID == id {
			return m, nil
		}
	}
	return Mount{}, files.ErrNotFound
}

// Delete removes a mount (the storage itself is untouched).
func (s *Service) Delete(ctx context.Context, actor audit.Actor, owner *int64, id int64) error {
	row, err := s.get(ctx, id, owner)
	if err != nil {
		return err
	}
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		if err := q.DeleteStorageEntries(ctx, "ext:"+strconv.FormatInt(id, 10)); err != nil {
			return err
		}
		if err := q.DeleteExternalMount(ctx, id); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.MountDeleted, target(id, row.Name), map[string]any{"kind": row.Kind})
	})
	if err == nil {
		s.files.ForgetExternal(id)
		s.files.Invalidate()
	}
	return err
}

// Check opens a mount and reads its top folder: "ok", or what failed.
func (s *Service) Check(ctx context.Context, owner *int64, id int64) (string, error) {
	row, err := s.get(ctx, id, owner)
	if err != nil {
		return "", err
	}
	params := map[string]string{}
	_ = json.Unmarshal(row.Params, &params)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	b, err := s.open(ctx, files.ExternalMount{ID: row.ID, Kind: row.Kind, Params: params, Secret: row.SecretEnc, ReadOnly: row.ReadOnly}, row.OwnerID != nil)
	if err == nil {
		_, err = b.List(ctx, "")
		_ = storage.Close(b)
	}
	if err != nil {
		return external.CheckFailure(err), nil
	}
	s.files.ForgetExternal(id)
	return "ok", nil
}

// ----------------------------------------------------------------- OAuth --

type oauthState struct {
	MountID int64 `json:"m"`
	UserID  int64 `json:"u"`
	Admin   bool  `json:"a"`
	// For names the owner of the item (AddOAuthOwner); "" is a mount.
	For string `json:"f,omitempty"`
}

// OAuthOwner is another part of Hearth that connects a cloud drive
// (Google Drive, OneDrive) through the same consent flow and callback as
// external storage, so a person registers one redirect address with
// their provider for all of it: personal backups' targets.
type OAuthOwner interface {
	// OAuthClient gives the kind and the provider client of item id,
	// checking it is the person's.
	OAuthClient(ctx context.Context, userID, id int64) (kind, clientID, clientSecret string, err error)
	// SaveRefreshToken keeps the token the consent brought, and says
	// where to send the browser back to.
	SaveRefreshToken(ctx context.Context, userID, id int64, token string) (string, error)
}

// AddOAuthOwner registers an owner under name (once, at start).
func (s *Service) AddOAuthOwner(name string, o OAuthOwner) { s.owners[name] = o }

// clientFor is the provider's OAuth client for a kind.
func (s *Service) clientFor(kind, clientID, clientSecret string) (*oauth2.Config, error) {
	authURL, tokenURL, scopes, ok := external.OAuthEndpoints(kind)
	if !ok {
		return nil, fault.Invalid("mount_kind", "This kind is not connected through a provider")
	}
	return &oauth2.Config{ClientID: clientID, ClientSecret: clientSecret, Scopes: scopes,
		Endpoint: oauth2.Endpoint{AuthURL: authURL, TokenURL: tokenURL}, RedirectURL: s.callbackURL}, nil
}

// consent stores the flow's state and gives the provider's consent
// address.
func (s *Service) consent(ctx context.Context, oc *oauth2.Config, st oauthState) (string, error) {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	state := hex.EncodeToString(b)
	raw, _ := json.Marshal(st)
	if err := s.kv.Do(ctx, s.kv.B().Set().Key(stateKey(state)).Value(string(raw)).Ex(10*time.Minute).Build()).Error(); err != nil {
		return "", err
	}
	// offline + consent: so the provider hands out a refresh token.
	return oc.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "consent"),
		oauth2.SetAuthURLParam("token_access_type", "offline")), nil
}

// ConnectFor gives the consent address for an owner's item.
func (s *Service) ConnectFor(ctx context.Context, owner string, userID, id int64) (string, error) {
	o, ok := s.owners[owner]
	if !ok {
		return "", fault.Invalid("oauth_owner", "Unknown")
	}
	kind, clientID, secret, err := o.OAuthClient(ctx, userID, id)
	if err != nil {
		return "", err
	}
	oc, err := s.clientFor(kind, clientID, secret)
	if err != nil {
		return "", err
	}
	return s.consent(ctx, oc, oauthState{MountID: id, UserID: userID, For: owner})
}

func stateKey(state string) string { return kv.Prefix + "oauth:" + state }

// oauthConfig is the provider's OAuth client for a mount.
func (s *Service) oauthConfig(row store.ExternalMount, sec map[string]string) (*oauth2.Config, error) {
	params := map[string]string{}
	_ = json.Unmarshal(row.Params, &params)
	return s.clientFor(row.Kind, params["client_id"], sec["client_secret"])
}

// Connect gives the provider's consent address for a cloud-drive mount.
func (s *Service) Connect(ctx context.Context, userID int64, owner *int64, id int64) (string, error) {
	row, err := s.get(ctx, id, owner)
	if err != nil {
		return "", err
	}
	sec, err := s.secrets(row.ID, row.SecretEnc)
	if err != nil {
		return "", err
	}
	oc, err := s.oauthConfig(row, sec)
	if err != nil {
		return "", err
	}
	return s.consent(ctx, oc, oauthState{MountID: id, UserID: userID, Admin: owner == nil})
}

// Finish completes the consent: the code is exchanged and the refresh
// token stored. It returns where to send the browser back to.
func (s *Service) Finish(ctx context.Context, userID int64, isAdmin bool, state, code string) (string, error) {
	raw, err := s.kv.Do(ctx, s.kv.B().Getdel().Key(stateKey(state)).Build()).AsBytes()
	if err != nil {
		return "", fault.Invalid("oauth_state", "The connection expired; start again")
	}
	var st oauthState
	if json.Unmarshal(raw, &st) != nil || st.UserID != userID || (st.Admin && !isAdmin) {
		return "", files.ErrForbidden
	}
	if st.For != "" {
		return s.finishFor(ctx, st, code)
	}
	var owner *int64
	back := "/admin/storage"
	if !st.Admin {
		owner, back = &userID, "/settings/storage"
	}
	row, err := s.get(ctx, st.MountID, owner)
	if err != nil {
		return "", err
	}
	sec, err := s.secrets(row.ID, row.SecretEnc)
	if err != nil {
		return "", err
	}
	oc, err := s.oauthConfig(row, sec)
	if err != nil {
		return "", err
	}
	tok, err := oc.Exchange(ctx, code)
	if err != nil {
		return "", fault.New(502, "oauth_exchange", "The provider refused the connection")
	}
	if tok.RefreshToken == "" {
		return "", fault.New(502, "oauth_no_refresh", "The provider gave no lasting access")
	}
	sec["refresh_token"] = tok.RefreshToken
	sealed, err := s.seal(row.ID, sec)
	if err != nil {
		return "", err
	}
	if err := store.New(s.pool).SetExternalSecret(ctx, store.SetExternalSecretParams{ID: row.ID, SecretEnc: sealed}); err != nil {
		return "", err
	}
	s.files.ForgetExternal(row.ID)
	return back + "?connected=" + url.QueryEscape(row.Name), nil
}

// finishFor completes an owner's consent (ConnectFor).
func (s *Service) finishFor(ctx context.Context, st oauthState, code string) (string, error) {
	o, ok := s.owners[st.For]
	if !ok {
		return "", files.ErrForbidden
	}
	kind, clientID, secret, err := o.OAuthClient(ctx, st.UserID, st.MountID)
	if err != nil {
		return "", err
	}
	oc, err := s.clientFor(kind, clientID, secret)
	if err != nil {
		return "", err
	}
	tok, err := oc.Exchange(ctx, code)
	if err != nil {
		return "", fault.New(502, "oauth_exchange", "The provider refused the connection")
	}
	if tok.RefreshToken == "" {
		return "", fault.New(502, "oauth_no_refresh", "The provider gave no lasting access")
	}
	return o.SaveRefreshToken(ctx, st.UserID, st.MountID, tok.RefreshToken)
}

// SealedColumns is the external storage secret sealed with the master key
// (internal/reseal).
var SealedColumns = []secretbox.Column{
	{Table: "external_mounts", Column: "secret_enc", Fields: []string{"id"}, Context: secretbox.ByID(secretContext)},
}
