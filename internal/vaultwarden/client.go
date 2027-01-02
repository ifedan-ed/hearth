// Package vaultwarden speaks to Hearth's Vaultwarden, the Bitwarden-compatible
// server behind Passwords (docs/decisions.md, "Passwords"). It knows
// Vaultwarden's HTTP API and nothing of Hearth's rules: internal/passwords
// decides who gets an account and when; this package only makes the calls.
//
// Three kinds of call, each with its own credentials:
//   - admin calls (invite, disable, delete a user; hand an organisation to
//     another owner), signed in with the admin token Hearth alone holds;
//   - account calls made once when an account is created (the verification
//     token, registration, the password sign-in that fetches the API key);
//   - the person's own calls, with a short-lived token Hearth gets from the
//     account's API key (TokenByAPIKey), passed through by Do.
//
// Nothing here decrypts anything: every value of a vault crosses as the
// cipher strings the browser made.
package vaultwarden

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"hearth/internal/telemetry"
)

// Client is one Vaultwarden server.
type Client struct {
	base       string
	adminToken string
	http       *http.Client
	// The admin page's session, kept until shortly before Vaultwarden's
	// own 20 minutes run out: its sign-in is rate limited (a few a
	// minute), and deleting one account takes several admin calls.
	adminMu   sync.Mutex
	adminSess adminSession
	adminTill time.Time
}

// New makes a Client for the server at base (Hearth's private address for
// it, e.g. http://hearth-vaultwarden) with the admin token in plain (the
// server keeps only its Argon2 hash).
func New(base, adminToken string) *Client {
	return &Client{
		base:       strings.TrimRight(base, "/"),
		adminToken: adminToken,
		// No redirects: Vaultwarden answers its admin sign-in with one, and
		// following it would only fetch a page Hearth does not want.
		http: &http.Client{Timeout: 60 * time.Second, Transport: telemetry.Transport("vaultwarden", nil), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

// Error is a refusal from Vaultwarden: its status and its message.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("vaultwarden: %d %s", e.Status, e.Message) }

// IsStatus reports whether err is a refusal with this status.
func IsStatus(err error, status int) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == status
}

// refusal reads Vaultwarden's error body ({"message": ...} or Bitwarden's
// {"errorModel": {"message": ...}}) into an Error.
func refusal(status int, body []byte) *Error {
	var b struct {
		Message    string `json:"message"`
		ErrorModel struct {
			Message string `json:"message"`
		} `json:"errorModel"`
		ErrorDescription string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &b)
	msg := b.Message
	if msg == "" {
		msg = b.ErrorModel.Message
	}
	if msg == "" {
		msg = b.ErrorDescription
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	return &Error{Status: status, Message: msg}
}

// call sends one request and decodes a JSON answer into out (when not nil).
func (c *Client) call(ctx context.Context, method, path string, header http.Header, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("vaultwarden: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return fmt.Errorf("vaultwarden: %w", err)
	}
	if res.StatusCode >= 300 {
		return refusal(res.StatusCode, raw)
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("vaultwarden: %s %s: %w", method, path, err)
	}
	return nil
}

func jsonBody(v any) (io.Reader, http.Header, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, nil, err
	}
	return bytes.NewReader(b), http.Header{"Content-Type": {"application/json"}, "Accept": {"application/json"}}, nil
}

// Alive reports whether the server answers (its /alive), for readiness.
func (c *Client) Alive(ctx context.Context) error {
	return c.call(ctx, http.MethodGet, "/alive", nil, nil, nil)
}

// ---------------------------------------------------------------- tokens --

// Device is how Hearth names itself to Vaultwarden when it signs in for a
// person: one fixed identifier per account, so Vaultwarden keeps one
// device row for Hearth rather than one per sign-in.
type Device struct {
	ID   string
	Name string
	// ClientIP is the address of the person Hearth signs in or registers
	// for, sent as X-Forwarded-For (Vaultwarden's IP_HEADER), so
	// Vaultwarden's limits count per person rather than for Hearth as a
	// whole. Empty for Hearth's own calls (deleting an account).
	ClientIP string
}

// deviceUnknownBrowser is Bitwarden's device type 14 ("unknown browser"):
// Hearth is a browser client of its own.
const deviceUnknownBrowser = "14"

// clientVersion is Bitwarden's client version Hearth signs in as:
// Vaultwarden 1.38 refuses a sign-in that names none, and one to an account
// on Bitwarden's second encryption from a version before 2026.10.1, which
// could not read it. Hearth reads and writes both; this is the version of
// Bitwarden's own client it is proven against (scripts/test-passwords.sh).
// It goes with a person's own calls too: a sync leaves out SSH keys for a
// client that names none.
const clientVersion = "2026.11.2"

// forwardFor names the person's address on a call Vaultwarden limits per
// address (sign-ins, registration).
func forwardFor(h http.Header, d Device) {
	if d.ClientIP != "" {
		h.Set("X-Forwarded-For", d.ClientIP)
	}
}

// Token is an access token for one person's calls.
type Token struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
}

func (c *Client) token(ctx context.Context, form url.Values, d Device) (Token, error) {
	var t Token
	h := http.Header{"Content-Type": {"application/x-www-form-urlencoded"}, "Accept": {"application/json"}, "Bitwarden-Client-Version": {clientVersion}}
	forwardFor(h, d)
	err := c.call(ctx, http.MethodPost, "/identity/connect/token", h, strings.NewReader(form.Encode()), &t)
	if err == nil && t.AccessToken == "" {
		err = errors.New("vaultwarden: no access token in the answer")
	}
	return t, err
}

// TokenByAPIKey signs in with an account's API key (its client id is
// "user.<account id>").
func (c *Client) TokenByAPIKey(ctx context.Context, accountID, secret string, d Device) (Token, error) {
	return c.token(ctx, url.Values{
		"grant_type": {"client_credentials"}, "scope": {"api"},
		"client_id": {"user." + accountID}, "client_secret": {secret},
		"device_identifier": {d.ID}, "device_name": {d.Name}, "device_type": {deviceUnknownBrowser},
	}, d)
}

// tokenByPassword signs in with the authentication hash the browser made
// from the vault password (never the password itself). Used once, when
// the account is made, to fetch its API key.
func (c *Client) tokenByPassword(ctx context.Context, email, hash string, d Device) (Token, error) {
	return c.token(ctx, url.Values{
		"grant_type": {"password"}, "scope": {"api offline_access"}, "client_id": {"web"},
		"username": {email}, "password": {hash},
		"device_identifier": {d.ID}, "device_name": {d.Name}, "device_type": {deviceUnknownBrowser},
	}, d)
}

// ------------------------------------------------------------ accounts --

// KDF is an account's key derivation settings, as Bitwarden names them:
// type 0 PBKDF2-SHA256 (iterations), type 1 Argon2id (iterations, memory
// in MiB, parallelism).
type KDF struct {
	Type        int  `json:"kdf"`
	Iterations  int  `json:"kdfIterations"`
	Memory      *int `json:"kdfMemory,omitempty"`
	Parallelism *int `json:"kdfParallelism,omitempty"`
}

// Registration is what the browser made for a new account: the
// authentication hash, the user key wrapped by the vault password, and
// the RSA key pair (the private half wrapped by the user key).
type Registration struct {
	Email string
	// Name is the account's name (organisation member lists show it).
	Name              string
	AuthHash          string
	WrappedUserKey    string
	PublicKey         string
	WrappedPrivateKey string
	KDF               KDF
}

// Account is a made account: Vaultwarden's id for it and its API key.
type Account struct {
	ID     string
	APIKey string
}

// Register makes an account with sign-ups closed, the way Vaultwarden
// allows it: the admin invites the address (with mail off, that leaves
// an invitation), the invitation is exchanged for a verification token,
// and the registration is finished with it. Then a password sign-in with
// the hash fetches the account's API key, which is what Hearth keeps.
func (c *Client) Register(ctx context.Context, r Registration, d Device) (Account, error) {
	var invited struct {
		ID string `json:"id"`
	}
	if err := c.adminCall(ctx, http.MethodPost, "/admin/invite", map[string]string{"email": r.Email}, &invited); err != nil {
		return Account{}, fmt.Errorf("invite %s: %w", r.Email, err)
	}

	name := r.Name
	if name == "" {
		name = r.Email
	}
	body, h, _ := jsonBody(map[string]string{"email": r.Email, "name": name})
	forwardFor(h, d)
	var verify string
	if err := c.call(ctx, http.MethodPost, "/identity/accounts/register/send-verification-email", h, body, &verify); err != nil {
		return Account{}, fmt.Errorf("verification token: %w", err)
	}

	reg := map[string]any{
		"email": r.Email, "emailVerificationToken": verify,
		"masterPasswordHash": r.AuthHash, "userSymmetricKey": r.WrappedUserKey,
		"kdf": r.KDF.Type, "kdfIterations": r.KDF.Iterations, "kdfMemory": r.KDF.Memory, "kdfParallelism": r.KDF.Parallelism,
		"userAsymmetricKeys": map[string]string{"publicKey": r.PublicKey, "encryptedPrivateKey": r.WrappedPrivateKey},
	}
	body, h, err := jsonBody(reg)
	if err != nil {
		return Account{}, err
	}
	forwardFor(h, d)
	if err := c.call(ctx, http.MethodPost, "/identity/accounts/register/finish", h, body, nil); err != nil {
		return Account{}, fmt.Errorf("register: %w", err)
	}

	tok, err := c.tokenByPassword(ctx, r.Email, r.AuthHash, d)
	if err != nil {
		return Account{}, fmt.Errorf("first sign-in: %w", err)
	}
	body, h, _ = jsonBody(map[string]string{"masterPasswordHash": r.AuthHash})
	var key struct {
		APIKey string `json:"apiKey"`
	}
	if err := c.call(ctx, http.MethodPost, "/api/accounts/api-key", bearer(h, tok.AccessToken), body, &key); err != nil {
		return Account{}, fmt.Errorf("api key: %w", err)
	}
	if key.APIKey == "" {
		return Account{}, errors.New("vaultwarden: no API key in the answer")
	}
	return Account{ID: invited.ID, APIKey: key.APIKey}, nil
}

func bearer(h http.Header, token string) http.Header {
	out := h.Clone()
	if out == nil {
		out = http.Header{}
	}
	out.Set("Authorization", "Bearer "+token)
	return out
}

// ------------------------------------------------------------- admin --

// adminSession is a signed-in admin page: Vaultwarden's VW_ADMIN cookie,
// sent by hand (it is marked Secure when the public address is https,
// and Hearth reaches the server over the private network's http).
type adminSession struct{ cookie string }

func (a adminSession) with(h http.Header) http.Header {
	out := h.Clone()
	if out == nil {
		out = http.Header{}
	}
	out.Set("Cookie", a.cookie)
	return out
}

// adminLifetime is how long a kept admin session is used: Vaultwarden's
// ADMIN_SESSION_LIFETIME is 20 minutes by default.
const adminLifetime = 15 * time.Minute

// admin is a signed-in admin page session, kept or new.
func (c *Client) admin(ctx context.Context) (adminSession, error) {
	c.adminMu.Lock()
	defer c.adminMu.Unlock()
	if c.adminSess.cookie != "" && time.Now().Before(c.adminTill) {
		return c.adminSess, nil
	}
	s, err := c.adminSignin(ctx)
	if err != nil {
		return adminSession{}, err
	}
	c.adminSess, c.adminTill = s, time.Now().Add(adminLifetime)
	return s, nil
}

// dropAdmin forgets the kept session (Vaultwarden refused it: restarted,
// or its secret changed).
func (c *Client) dropAdmin() {
	c.adminMu.Lock()
	c.adminSess, c.adminTill = adminSession{}, time.Time{}
	c.adminMu.Unlock()
}

// adminSignin signs in to the admin page with the token.
func (c *Client) adminSignin(ctx context.Context) (adminSession, error) {
	if c.adminToken == "" {
		return adminSession{}, errors.New("vaultwarden: no admin token")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/admin", strings.NewReader(url.Values{"token": {c.adminToken}}.Encode()))
	if err != nil {
		return adminSession{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.http.Do(req)
	if err != nil {
		return adminSession{}, fmt.Errorf("vaultwarden admin: %w", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	res.Body.Close()
	for _, ck := range res.Cookies() {
		if ck.Name == "VW_ADMIN" && ck.Value != "" {
			return adminSession{cookie: "VW_ADMIN=" + ck.Value}, nil
		}
	}
	return adminSession{}, &Error{Status: res.StatusCode, Message: "admin sign-in refused"}
}

// adminCall runs one admin call (a JSON body for a POST; an empty object
// when body is nil, as Vaultwarden's admin page sends). A kept session
// Vaultwarden no longer takes is replaced once.
func (c *Client) adminCall(ctx context.Context, method, path string, body, out any) error {
	if body == nil && method == http.MethodPost {
		body = map[string]any{}
	}
	for attempt := 0; ; attempt++ {
		adm, err := c.admin(ctx)
		if err != nil {
			return err
		}
		var rd io.Reader
		h := http.Header{"Accept": {"application/json"}}
		if body != nil {
			if rd, h, err = jsonBody(body); err != nil {
				return err
			}
		}
		err = c.call(ctx, method, path, adm.with(h), rd, out)
		if IsStatus(err, http.StatusUnauthorized) && attempt == 0 {
			c.dropAdmin()
			continue
		}
		return err
	}
}

// adminPost is an admin call that answers nothing Hearth reads.
func (c *Client) adminPost(ctx context.Context, path string, body any) error {
	return c.adminCall(ctx, http.MethodPost, path, body, nil)
}

// UserByEmail is an account's id, or a 404 Error when there is none.
func (c *Client) UserByEmail(ctx context.Context, email string) (string, error) {
	var u struct {
		ID string `json:"id"`
	}
	err := c.adminCall(ctx, http.MethodGet, "/admin/users/by-mail/"+url.PathEscape(email), nil, &u)
	return u.ID, err
}

// IsNoUser reports whether err is Vaultwarden itself saying that the
// account is not there, not another server's or a proxy's 404.
func IsNoUser(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound && e.Message == "User doesn't exist"
}

// HasUser says whether the account is still there: its person can delete
// it in a Bitwarden app. Anything but a plain answer is an error.
func (c *Client) HasUser(ctx context.Context, id string) (bool, error) {
	err := c.adminCall(ctx, http.MethodGet, "/admin/users/"+url.PathEscape(id), nil, nil)
	if IsNoUser(err) {
		return false, nil
	}
	return err == nil, err
}

// DeleteUser deletes an account and everything it owns alone (its
// items, folders, devices). Vaultwarden refuses while it is the last
// owner of an organisation: HandOver first.
func (c *Client) DeleteUser(ctx context.Context, id string) error {
	return c.adminPost(ctx, "/admin/users/"+url.PathEscape(id)+"/delete", nil)
}

// SetDisabled disables or enables an account: a disabled one cannot sign
// in from Bitwarden's apps or through Hearth.
func (c *Client) SetDisabled(ctx context.Context, id string, disabled bool) error {
	verb := "enable"
	if disabled {
		verb = "disable"
	}
	return c.adminPost(ctx, "/admin/users/"+url.PathEscape(id)+"/"+verb, nil)
}

// MakeOwner makes a member an owner of an organisation (the admin page's
// own "change type").
func (c *Client) MakeOwner(ctx context.Context, userID, orgID string) error {
	return c.adminPost(ctx, "/admin/users/org_type", map[string]string{"user_uuid": userID, "org_uuid": orgID, "user_type": "0"})
}

// DeleteOrganization deletes an organisation with its collections and
// items.
func (c *Client) DeleteOrganization(ctx context.Context, id string) error {
	return c.adminPost(ctx, "/admin/organizations/"+url.PathEscape(id)+"/delete", nil)
}

// ------------------------------------------------- the person's calls --

// Response is Vaultwarden's answer to a passed-through call.
type Response struct {
	Status      int
	ContentType string
	Body        []byte
}

// Do sends one of the person's calls with their token and returns the
// answer as it came, refusals included (the browser reads Vaultwarden's
// own messages). limit caps the answer's size.
func (c *Client) Do(ctx context.Context, token, method, pathAndQuery, contentType string, body io.Reader, limit int64) (*Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+pathAndQuery, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Bitwarden-Client-Version", clientVersion)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("vaultwarden: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("vaultwarden: %w", err)
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("vaultwarden: answer over %d bytes", limit)
	}
	return &Response{Status: res.StatusCode, ContentType: res.Header.Get("Content-Type"), Body: raw}, nil
}

// Get is one of the person's calls whose JSON answer Hearth itself reads
// (the organisations an account owns, when it is deleted).
func (c *Client) Get(ctx context.Context, token, path string, out any) error {
	return c.call(ctx, http.MethodGet, path, http.Header{"Authorization": {"Bearer " + token}, "Accept": {"application/json"}}, nil, out)
}
