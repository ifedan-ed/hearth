package passwords

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"time"

	"hearth/internal/auth/tries"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/kv"
	"hearth/internal/vaultwarden"
)

// route is one Vaultwarden call the browser may make through Hearth.
// Everything else is refused: Vaultwarden's sign-in, its account
// settings (API keys, e-mail, deleting the account), two-factor methods
// other than an authenticator app and security keys, Sends and its admin
// page are never reachable through Hearth.
type route struct {
	method string
	path   *regexp.Regexp
	// upload: the body is an attachment's encrypted bytes (multipart), not
	// JSON, and may be large.
	upload bool
	// download: the answer is an attachment's encrypted bytes.
	download bool
	// checksPassword: Vaultwarden checks the vault password's hash here,
	// so a wrong one is counted as sign-in counts (internal/auth/tries).
	checksPassword bool
}

// Vaultwarden's ids are UUIDs; attachment ids are its own short random
// strings.
const (
	id    = `[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`
	attID = `[A-Za-z0-9_-]{1,64}`
)

func r(method, pattern string) route {
	return route{method: method, path: regexp.MustCompile("^" + pattern + "$")}
}

// routes is the allowed list, by what the Passwords screen does.
var routes = func() []route {
	rs := []route{
		// Everything at once: profile, keys, folders, collections, items.
		r("GET", `/api/sync`),
		r("GET", `/api/accounts/revision-date`),
		// Items: add (personal, or into an organisation's collections),
		// change, move to the trash and back, delete for good, favourite
		// and folder, move into an organisation, change collections, and
		// the importer's one call.
		r("POST", `/api/ciphers`),
		r("POST", `/api/ciphers/create`),
		r("PUT", `/api/ciphers/`+id),
		r("PUT", `/api/ciphers/`+id+`/partial`),
		r("PUT", `/api/ciphers/`+id+`/delete`),
		r("PUT", `/api/ciphers/`+id+`/restore`),
		r("DELETE", `/api/ciphers/`+id),
		r("PUT", `/api/ciphers/`+id+`/share`),
		r("PUT", `/api/ciphers/`+id+`/collections`),
		r("POST", `/api/ciphers/import`),
		r("POST", `/api/ciphers/import-organization`),
		// Attachments: describe one, then send its bytes; ask where one is,
		// then fetch it; delete one.
		r("POST", `/api/ciphers/`+id+`/attachment/v2`),
		r("GET", `/api/ciphers/`+id+`/attachment/`+attID),
		r("DELETE", `/api/ciphers/`+id+`/attachment/`+attID),
		// Folders.
		r("POST", `/api/folders`),
		r("PUT", `/api/folders/`+id),
		r("DELETE", `/api/folders/`+id),
		// Organisations, their collections and members; the public key of
		// someone to add (their organisation key is wrapped for it).
		r("POST", `/api/organizations`),
		r("PUT", `/api/organizations/`+id),
		r("POST", `/api/organizations/`+id+`/leave`),
		r("GET", `/api/organizations/`+id+`/collections/details`),
		r("POST", `/api/organizations/`+id+`/collections`),
		r("PUT", `/api/organizations/`+id+`/collections/`+id),
		r("DELETE", `/api/organizations/`+id+`/collections/`+id),
		r("GET", `/api/organizations/`+id+`/users`),
		r("POST", `/api/organizations/`+id+`/users/invite`),
		r("POST", `/api/organizations/`+id+`/users/`+id+`/confirm`),
		r("PUT", `/api/organizations/`+id+`/users/`+id),
		r("DELETE", `/api/organizations/`+id+`/users/`+id),
		r("GET", `/api/users/`+id+`/public-key`),
	}
	up := r("POST", `/api/ciphers/`+id+`/attachment/`+attID)
	up.upload = true
	down := r("GET", `/attachments/`+id+`/`+attID)
	down.download = true
	pw := r("POST", `/api/accounts/password`)
	pw.checksPassword = true
	orgDel := r("POST", `/api/organizations/`+id+`/delete`)
	orgDel.checksPassword = true
	rs = append(rs, up, down, pw, orgDel)
	// Two-step login for Bitwarden's own apps (an authenticator app;
	// web/src/screens/passwords/bw/twostep.ts): which methods are on; the
	// secret and a token bound to it, and the recovery code, each for the
	// vault password's hash; on and off, each with that token.
	// Vaultwarden's own web vault, where this is normally done, is off.
	secret := r("POST", `/api/two-factor/get-authenticator`)
	secret.checksPassword = true
	recovery := r("POST", `/api/two-factor/get-recover`)
	recovery.checksPassword = true
	rs = append(rs, r("GET", `/api/two-factor`), secret, recovery,
		r("PUT", `/api/two-factor/authenticator`), r("DELETE", `/api/two-factor/authenticator`))
	// Security keys (WebAuthn; docs/decisions.md, "Passwords: security
	// keys"): the account's keys and a token bound to them, for the vault
	// password's hash; the creation options for one more key, with that
	// token; the browser's answer from Hearth's key page on the vault's
	// address, with the token; every key removed, with the token. Not
	// relayed: removing a single key, and Vaultwarden's email, YubiKey OTP
	// and Duo methods, which Passwords does not offer.
	keys := r("POST", `/api/two-factor/get-webauthn`)
	keys.checksPassword = true
	rs = append(rs, keys, r("POST", `/api/two-factor/get-webauthn-challenge`),
		r("PUT", `/api/two-factor/webauthn`), r("DELETE", `/api/two-factor/webauthn/all`))
	return rs
}()

// match finds the route of a call, or nil.
func match(method, path string) *route {
	for i := range routes {
		if routes[i].method == method && routes[i].path.MatchString(path) {
			return &routes[i]
		}
	}
	return nil
}

// Limits on what passes through: a vault's JSON (a sync of thousands of
// items is a few MB) and an attachment's bytes.
const (
	jsonLimit       = 32 << 20
	attachmentLimit = 100 << 20
)

// IsUpload reports whether a call sends an attachment's bytes (the API
// layer reads such bodies without its JSON limit).
func IsUpload(method, path string) bool {
	rt := match(method, path)
	return rt != nil && rt.upload
}

// Call is one of the browser's calls to pass on.
type Call struct {
	Method      string
	Path        string
	RawQuery    string
	ContentType string
	Body        io.Reader
	// IP is the browser's address, for counting wrong tries.
	IP netip.Addr
}

var errRefused = fault.New(404, "not_relayed", "Not available")

// ErrVaultServer is Vaultwarden refusing Hearth's own token (or not
// answering): never passed on as a 401, which the web app would read as
// its Hearth session ending.
var ErrVaultServer = fault.New(502, "vault_server", "The password server did not answer. Try again")

// Pass sends one allowed call to Vaultwarden as the person and returns its
// answer. A token Vaultwarden no longer takes (its security stamp changed
// with a new vault password) is replaced once.
func (s *Service) Pass(ctx context.Context, p Person, c Call) (*vaultwarden.Response, error) {
	rt := match(c.Method, c.Path)
	if rt == nil {
		return nil, errRefused
	}
	a, err := s.account(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, ErrNoVault
	}
	// A call that checks the vault password is a counted try, ended by
	// Vaultwarden's answer (wrong: 400; right: 2xx); one it never judged
	// (Vaultwarden failed, the request broke) is given back.
	var try *tries.Try
	judged := false
	if rt.checksPassword {
		if try, err = s.d.Tries.Begin(ctx, tries.VaultPassword, tries.Account(p.ID), "", c.IP); err != nil {
			return nil, err
		}
		defer func() {
			if !judged {
				try.Void(ctx)
			}
		}()
	}
	limit := int64(jsonLimit)
	if rt.upload || rt.download {
		limit = attachmentLimit
	}
	// The body is read here, so it can be sent again with a new token.
	var body []byte
	if c.Body != nil {
		if body, err = io.ReadAll(io.LimitReader(c.Body, limit+1)); err != nil {
			return nil, err
		}
		if int64(len(body)) > limit {
			return nil, fault.New(413, "too_large", "Too large")
		}
	}
	target := c.Path
	if c.RawQuery != "" {
		target += "?" + c.RawQuery
	}
	ct := c.ContentType
	if !rt.upload {
		ct = "application/json"
	}
	for attempt := 0; ; attempt++ {
		tok, err := s.token(ctx, a, attempt > 0, c.IP)
		if err != nil {
			return nil, err
		}
		var rd io.Reader
		if len(body) > 0 {
			rd = bytes.NewReader(body)
		}
		res, err := s.d.VW.Do(ctx, tok, c.Method, target, ct, rd, limit)
		if err != nil {
			s.d.Log.Warn("passwords: relay failed", "user", p.ID, "path", c.Path, "err", err)
			return nil, ErrVaultServer
		}
		if res.Status == http.StatusUnauthorized {
			if attempt == 0 {
				continue
			}
			return nil, ErrVaultServer
		}
		if try != nil {
			switch {
			case res.Status == http.StatusBadRequest:
				// Vaultwarden's own answer while the wrong try earns no
				// wait; the wait itself once it does.
				judged = true
				if err := try.Wrong(ctx, nil); err != nil {
					return nil, err
				}
			case res.Status < 300:
				judged = true
				try.Right(ctx)
			}
		}
		return res, nil
	}
}

// token is the person's Vaultwarden token: kept sealed in Valkey while
// it is good, otherwise a new one from the sealed API key. fresh skips the
// kept one (Vaultwarden refused it).
// ip is the person's address (Device.ClientIP); invalid for Hearth's own
// calls.
func (s *Service) token(ctx context.Context, a *store.PasswordAccount, fresh bool, ip netip.Addr) (string, error) {
	key := kv.Prefix + "pw:tok:" + strconv.FormatInt(a.UserID, 10)
	ctxName := "passwords:token:" + strconv.FormatInt(a.UserID, 10)
	if !fresh {
		raw, err := s.d.KV.Do(ctx, s.d.KV.B().Get().Key(key).Build()).AsBytes()
		if err == nil {
			if t, err := s.d.Box.Open(raw, ctxName); err == nil {
				return string(t), nil
			}
		}
	}
	secret, err := s.d.Box.Open(a.ApiKeySealed, apiKeyContext(a.UserID))
	if err != nil {
		return "", fmt.Errorf("passwords: open the API key of %d: %w", a.UserID, err)
	}
	t, err := s.d.VW.TokenByAPIKey(ctx, a.VwID, string(secret), vaultwarden.Device{ID: uuidText(a.DeviceID), Name: "Hearth", ClientIP: ipText(ip)})
	if err != nil {
		var vw *vaultwarden.Error
		if errors.As(err, &vw) {
			s.d.Log.Warn("passwords: Vaultwarden refused the API key", "user", a.UserID, "status", vw.Status, "err", vw.Message)
		}
		return "", ErrVaultServer
	}
	// Kept until two minutes before Vaultwarden's own expiry, so a call
	// never starts with a token about to lapse.
	ttl := time.Duration(t.ExpiresIn)*time.Second - 2*time.Minute
	if ttl > time.Minute {
		if sealed, err := s.d.Box.Seal([]byte(t.AccessToken), ctxName); err == nil {
			_ = s.d.KV.Do(ctx, s.d.KV.B().Set().Key(key).Value(string(sealed)).Px(ttl).Build()).Error()
		}
	}
	return t.AccessToken, nil
}

// forgetToken drops the kept token (the account is going).
func (s *Service) forgetToken(ctx context.Context, userID int64) {
	_ = s.d.KV.Do(ctx, s.d.KV.B().Del().Key(kv.Prefix+"pw:tok:"+strconv.FormatInt(userID, 10)).Build()).Error()
}

func ipText(ip netip.Addr) string {
	if !ip.IsValid() {
		return ""
	}
	return ip.String()
}
