package mailprov

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hearth/internal/telemetry"
)

// Client is Hearth Mail's management API as Hearth uses it: the JMAP
// registry objects (x:Domain, x:Account) behind POST /jmap/, signed in
// with an API key of an admin account (a Bearer token). The same API
// serves other servers of its family (upstream Inbuxa, which the public
// test runs use, and Stalwart); the admin capability's name is read from
// the session, and the server's own methods carry that name (ownMethod).
type Client struct {
	base  string
	token string
	http  *http.Client

	mu  sync.Mutex
	cap string
	// acct is the key's own account id for the capability (the session's
	// primary account), which the server's own methods (ownMethod) name.
	acct string
	// maxGet and maxSet are the server's own limits on one method call
	// (the session's maxObjectsInGet and maxObjectsInSet): the directory
	// is read and changed in pieces of that size, never guessed.
	maxGet, maxSet int

	// requests counts the HTTP requests made, so a reconcile can say
	// what it cost (Requests).
	requests atomic.Int64
}

// Requests is how many HTTP requests the Client has made so far.
func (c *Client) Requests() int64 { return c.requests.Load() }

// NewClient makes a Client for the server at base (its HTTP origin).
func NewClient(base, token string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second, Transport: telemetry.Transport("mail", nil)}
	}
	return &Client{base: strings.TrimRight(base, "/"), token: token, http: hc}
}

// ErrUnavailable: the mail server could not be reached or failed; the
// work is tried again later, never given up as done.
var ErrUnavailable = errors.New("mailprov: the mail server is not available")

// Account is a mailbox as Hearth makes it.
type Account struct {
	// Name is the address's local part; the address is Name@Domain.
	Name     string
	DomainID string
	Password string
	// QuotaBytes is the disk quota (0: the server's default).
	QuotaBytes int64
	// ExternalID ties it to the Hearth person (MarkOf:
	// "hearth:<instance>:<user id>"), so a run that failed halfway finds
	// it again.
	ExternalID  string
	Description string
}

// capability is the server's admin capability, from its JMAP session.
func (c *Client) capability(ctx context.Context) (string, error) {
	c.mu.Lock()
	cp := c.cap
	c.mu.Unlock()
	if cp != "" {
		return cp, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/jmap/session", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	c.requests.Add(1)
	res, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: session HTTP %d", ErrUnavailable, res.StatusCode)
	}
	var s struct {
		Capabilities    map[string]json.RawMessage `json:"capabilities"`
		PrimaryAccounts map[string]string          `json:"primaryAccounts"`
		Accounts        map[string]struct {
			IsPersonal bool `json:"isPersonal"`
		} `json:"accounts"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&s); err != nil {
		return "", err
	}
	var core struct {
		MaxGet int `json:"maxObjectsInGet"`
		MaxSet int `json:"maxObjectsInSet"`
	}
	_ = json.Unmarshal(s.Capabilities["urn:ietf:params:jmap:core"], &core)
	if core.MaxGet < 1 || core.MaxSet < 1 {
		return "", errors.New("mailprov: the server's session names no maxObjectsInGet and maxObjectsInSet")
	}
	for _, name := range []string{"urn:hearth-mail:jmap", "urn:inbuxa:jmap", "urn:stalwart:jmap"} {
		if _, ok := s.Capabilities[name]; ok {
			c.mu.Lock()
			c.cap = name
			c.maxGet, c.maxSet = core.MaxGet, core.MaxSet
			c.acct = s.PrimaryAccounts[name]
			for _, k := range []string{"urn:ietf:params:jmap:core", "urn:ietf:params:jmap:mail"} {
				if c.acct == "" {
					c.acct = s.PrimaryAccounts[k]
				}
			}
			// A Hearth Mail API key opens no mail, so its session names no
			// primary account, only the account the key is of.
			for id, a := range s.Accounts {
				if c.acct == "" && a.IsPersonal {
					c.acct = id
				}
			}
			c.mu.Unlock()
			return name, nil
		}
	}
	return "", errors.New("mailprov: the server offers no management API to this key")
}

// Invocation is one method call of a Batch: the method, its arguments
// and the id its answer is filed under (a later call of the same batch
// may name it in a back-reference, "#ids" with resultOf).
type Invocation struct {
	Method string
	Args   any
	ID     string
}

// Batch makes several method calls in one request to the server, in
// order, and returns each answer's arguments by call id. A method error
// is an error naming the method; anything not created, updated or
// destroyed is a *SetError. One round trip for what a screen needs
// (the domains with their keys and tasks, a domain's accounts with their
// properties) keeps the admin pages as fast as the server.
func (c *Client) Batch(ctx context.Context, calls ...Invocation) (map[string]json.RawMessage, error) {
	out, err := c.roundTrip(ctx, calls)
	if err != nil {
		return nil, err
	}
	for _, x := range calls {
		var set setResult
		_ = json.Unmarshal(out[x.ID], &set)
		for _, sm := range []map[string]setError{set.NotCreated, set.NotUpdated, set.NotDestroyed} {
			for _, e := range sm {
				return nil, &SetError{Method: x.Method, Type: e.Type, Description: e.Description, Properties: e.Properties}
			}
		}
	}
	return out, nil
}

// setResult is what a /set answer says was refused, by object id.
type setResult struct {
	NotCreated   map[string]setError `json:"notCreated"`
	NotUpdated   map[string]setError `json:"notUpdated"`
	NotDestroyed map[string]setError `json:"notDestroyed"`
}

// roundTrip sends the calls in one request and returns each answer's
// arguments by call id. A method error is an error naming the method;
// what a /set refused per object is left in its answer for the caller
// (Batch makes it an error; Update reports it per object).
//
// The capability's name is read once and kept. When the server refuses it
// (unknownCapability: the server was renamed under a running Hearth, as
// Inbuxa became Hearth Mail on 2026-12-07 and Administration, Mailboxes
// answered 502 until Hearth restarted), the session is read again and the
// calls go once more under the name it offers now, the server's own
// methods renamed with it.
func (c *Client) roundTrip(ctx context.Context, calls []Invocation) (map[string]json.RawMessage, error) {
	cp, err := c.capability(ctx)
	if err != nil {
		return nil, err
	}
	out, err := c.post(ctx, cp, calls)
	if !errors.Is(err, errUnknownCapability) {
		return out, err
	}
	c.mu.Lock()
	if c.cap == cp {
		c.cap = ""
	}
	c.mu.Unlock()
	now, err := c.capability(ctx)
	if err != nil {
		return nil, err
	}
	if now == cp {
		return nil, fmt.Errorf("mailprov: the server refuses %s, which its session still offers", cp)
	}
	return c.post(ctx, now, renamed(calls, cp, now))
}

// errUnknownCapability: the server refused the request's admin capability
// (unknownCapability), the whole request unread.
var errUnknownCapability = errors.New("mailprov: the server does not know the admin capability")

// ErrUnknownMethod: the server has no such method (an older Hearth Mail,
// another server).
var ErrUnknownMethod = errors.New("mailprov: the mail server does not know the method")

// ownPrefix is the prefix of the server's own methods under capability cp
// ("urn:hearth-mail:jmap" gives "hearth-mail:").
func ownPrefix(cp string) string {
	return strings.TrimSuffix(strings.TrimPrefix(cp, "urn:"), ":jmap") + ":"
}

// renamed is calls with the server's own methods named after capability
// now instead of was (ownMethod); registry methods (x:...) and standard
// ones are left as they are.
func renamed(calls []Invocation, was, now string) []Invocation {
	out := make([]Invocation, len(calls))
	for i, x := range calls {
		if rest, ok := strings.CutPrefix(x.Method, ownPrefix(was)); ok {
			x.Method = ownPrefix(now) + rest
		}
		out[i] = x
	}
	return out
}

// post sends the calls under capability cp; see roundTrip.
func (c *Client) post(ctx context.Context, cp string, calls []Invocation) (map[string]json.RawMessage, error) {
	list := make([]any, len(calls))
	for i, x := range calls {
		list[i] = []any{x.Method, x.Args, x.ID}
	}
	body, err := json.Marshal(map[string]any{"using": []string{"urn:ietf:params:jmap:core", cp}, "methodCalls": list})
	if err != nil {
		return nil, err
	}
	names := calls[0].Method
	if len(calls) > 1 {
		names += fmt.Sprintf(" and %d more", len(calls)-1)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/jmap/", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	c.requests.Add(1)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if res.StatusCode >= 500 {
		return nil, fmt.Errorf("%w: %s HTTP %d", ErrUnavailable, names, res.StatusCode)
	}
	if res.StatusCode != http.StatusOK {
		var problem struct {
			Type string `json:"type"`
		}
		if res.StatusCode == http.StatusBadRequest && json.Unmarshal(raw, &problem) == nil &&
			problem.Type == "urn:ietf:params:jmap:error:unknownCapability" {
			return nil, fmt.Errorf("%w (%s)", errUnknownCapability, cp)
		}
		return nil, fmt.Errorf("mailprov: %s answered HTTP %d", names, res.StatusCode)
	}
	var r struct {
		MethodResponses [][]json.RawMessage `json:"methodResponses"`
	}
	if err := json.Unmarshal(raw, &r); err != nil || len(r.MethodResponses) == 0 {
		return nil, fmt.Errorf("mailprov: %s: an answer it could not read", names)
	}
	out := make(map[string]json.RawMessage, len(r.MethodResponses))
	for _, m := range r.MethodResponses {
		if len(m) < 3 {
			return nil, fmt.Errorf("mailprov: %s: an answer it could not read", names)
		}
		var name, id string
		_ = json.Unmarshal(m[0], &name)
		_ = json.Unmarshal(m[2], &id)
		method := name
		for _, x := range calls {
			if x.ID == id {
				method = x.Method
			}
		}
		if name == "error" {
			var e struct {
				Type        string `json:"type"`
				Description string `json:"description"`
			}
			_ = json.Unmarshal(m[1], &e)
			if e.Type == "unknownMethod" {
				return nil, fmt.Errorf("%w: %s", ErrUnknownMethod, method)
			}
			return nil, fmt.Errorf("mailprov: %s: %s %s", method, e.Type, e.Description)
		}
		out[id] = m[1]
	}
	return out, nil
}

// Call makes one method call and decodes its answer's arguments into out
// (nil: not read); errors as Batch's.
func (c *Client) Call(ctx context.Context, method string, args, out any) error {
	r, err := c.Batch(ctx, Invocation{Method: method, Args: args, ID: "0"})
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	a, ok := r["0"]
	if !ok {
		return fmt.Errorf("mailprov: %s: no answer", method)
	}
	return json.Unmarshal(a, out)
}

// call is Call, as the provisioning's own calls name it.
func (c *Client) call(ctx context.Context, method string, args, out any) error {
	return c.Call(ctx, method, args, out)
}

// CallOwn is Call for one of the server's own methods (ownMethod),
// name without its prefix ("DeliverabilityReport/get").
func (c *Client) CallOwn(ctx context.Context, name string, args, out any) error {
	if _, err := c.account(ctx); err != nil {
		return err
	}
	return c.Call(ctx, c.ownMethod(name), args, out)
}

// NotReady is why the server says it cannot take mail now, "" when it
// can: a port it should answer on and does not, or its store away. The
// server's own readiness page, which needs no key.
func (c *Client) NotReady(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/healthz/ready", nil)
	if err != nil {
		return "", err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable {
		// Another answer than ready or not is none about readiness.
		return "", nil
	}
	var why struct {
		Unbound []string `json:"unboundListeners"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&why)
	if len(why.Unbound) > 0 {
		return "It does not listen on " + strings.Join(why.Unbound, ", "), nil
	}
	return "Its database does not answer", nil
}

type setError struct {
	Type        string   `json:"type"`
	Description string   `json:"description"`
	Properties  []string `json:"properties"`
}

// SetError is a change the server refused (an address taken, a quota out
// of range): not tried again as it stands.
type SetError struct {
	Method, Type, Description string
	// Properties names the properties refused, when the server says.
	Properties []string
}

func (e *SetError) Error() string {
	return fmt.Sprintf("mailprov: %s refused: %s %s %v", e.Method, e.Type, e.Description, e.Properties)
}

// DomainID is the id of a domain the server hosts; "" when it has none
// of that name.
func (c *Client) DomainID(ctx context.Context, name string) (string, error) {
	var q struct {
		IDs []string `json:"ids"`
	}
	if err := c.call(ctx, "x:Domain/query", map[string]any{"filter": map[string]any{"name": strings.ToLower(name)}}, &q); err != nil {
		return "", err
	}
	if len(q.IDs) == 0 {
		return "", nil
	}
	return q.IDs[0], nil
}

// HearthAuthOnly says whether the server checks a domain's mail sign-ins
// with Hearth only (x:Domain hearthAuthOnly, Hearth Mail's "Hearth App
// Passwords Only"). The domain is read whole, not by naming the property:
// a server older than the switch refuses an unknown property by name,
// and for such a server the answer is no, which is what its domain
// lacking the property says. No such domain: no.
func (c *Client) HearthAuthOnly(ctx context.Context, domain string) (bool, error) {
	id, err := c.DomainID(ctx, domain)
	if err != nil || id == "" {
		return false, err
	}
	var r struct {
		List []struct {
			HearthAuthOnly bool `json:"hearthAuthOnly"`
		} `json:"list"`
	}
	if err := c.call(ctx, "x:Domain/get", map[string]any{"ids": []string{id}}, &r); err != nil {
		return false, err
	}
	return len(r.List) == 1 && r.List[0].HearthAuthOnly, nil
}

// ByExternalID is the id of the account Hearth made for externalID, ""
// for none.
func (c *Client) ByExternalID(ctx context.Context, externalID string) (string, error) {
	var q struct {
		IDs []string `json:"ids"`
	}
	if err := c.call(ctx, "x:Account/query", map[string]any{"filter": map[string]any{"externalId": externalID}}, &q); err != nil {
		return "", err
	}
	if len(q.IDs) == 0 {
		return "", nil
	}
	return q.IDs[0], nil
}

// MarkedAccounts are the ids of every account carrying the mark
// externalID: a person's own mailbox and the ones assigned to them all
// carry that person's mark.
func (c *Client) MarkedAccounts(ctx context.Context, externalID string) ([]string, error) {
	var q struct {
		IDs []string `json:"ids"`
	}
	if err := c.call(ctx, "x:Account/query", map[string]any{"filter": map[string]any{"externalId": externalID}}, &q); err != nil {
		return nil, err
	}
	return q.IDs, nil
}

// Account reads one account by id as the directory lists it; ok false
// when the server has none with that id.
func (c *Client) Account(ctx context.Context, id string) (a DirAccount, ok bool, err error) {
	var r struct {
		List []DirAccount `json:"list"`
	}
	if err := c.call(ctx, "x:Account/get", map[string]any{"ids": []string{id}, "properties": dirProps}, &r); err != nil {
		return DirAccount{}, false, err
	}
	if len(r.List) != 1 {
		return DirAccount{}, false, nil
	}
	return r.List[0], true, nil
}

// quotas is an account's quota map: the disk quota only.
func quotas(bytes int64) map[string]any {
	if bytes <= 0 {
		return map[string]any{}
	}
	return map[string]any{"maxDiskQuota": bytes}
}

// Create makes a user account and returns its id.
func (c *Client) Create(ctx context.Context, a Account) (string, error) {
	var r struct {
		Created map[string]struct {
			ID string `json:"id"`
		} `json:"created"`
	}
	acc := map[string]any{"@type": "User", "name": a.Name, "domainId": a.DomainID, "description": a.Description,
		"credentials": map[string]any{"0": map[string]any{"@type": "Password", "secret": a.Password}},
		"roles":       map[string]any{"@type": "User"}, "permissions": map[string]any{"@type": "Inherit"}, "quotas": quotas(a.QuotaBytes),
		"aliases": map[string]any{}, "memberGroupIds": map[string]any{}, "encryptionAtRest": map[string]any{"@type": "Disabled"},
		"externalId": a.ExternalID}
	if err := c.call(ctx, "x:Account/set", map[string]any{"create": map[string]any{"a": acc}}, &r); err != nil {
		return "", err
	}
	id := r.Created["a"].ID
	if id == "" {
		return "", errors.New("mailprov: the account was made without an id")
	}
	return id, nil
}

// SetPassword replaces an account's sign-in credentials with one new
// password: every other password, app password and key of it stops
// working (a member who left cannot read the mail kept for retention).
func (c *Client) SetPassword(ctx context.Context, id, password string) error {
	return c.call(ctx, "x:Account/set", map[string]any{"update": map[string]any{id: map[string]any{
		"credentials": map[string]any{"0": map[string]any{"@type": "Password", "secret": password}}}}}, nil)
}

// SetSignIn says whether anybody may sign in to an account at all: with
// its password, an app password or a key. Its mail still arrives, and
// every password stays as it is, so they open it again once it is
// allowed. It is the account's "authenticate" permission, the way Stalwart
// and Inbuxa switch an account off themselves (Inbuxa for a directory's
// inactive person). The rest of the account's permissions are left alone.
// ErrUnknownMethod: the server tells no permissions. An account that is
// gone is nothing to change.
func (c *Client) SetSignIn(ctx context.Context, id string, allowed bool) error {
	const signIn = "authenticate"
	var r struct {
		List []struct {
			Permissions map[string]any `json:"permissions"`
		} `json:"list"`
	}
	if err := c.call(ctx, "x:Account/get", map[string]any{"ids": []string{id}, "properties": []string{"permissions"}}, &r); err != nil {
		return err
	}
	if len(r.List) == 0 {
		return nil
	}
	p := r.List[0].Permissions
	off, _ := p["disabledPermissions"].(map[string]any)
	if _, shut := off[signIn]; shut != allowed {
		return nil // as asked already
	}
	on, _ := p["enabledPermissions"].(map[string]any)
	switch {
	case p["@type"] == nil:
		return fmt.Errorf("%w: account permissions", ErrUnknownMethod)
	case allowed:
		delete(off, signIn)
		if p["@type"] == "Merge" && len(off) == 0 && len(on) == 0 {
			p = map[string]any{"@type": "Inherit"}
		}
	case p["@type"] == "Inherit":
		p = map[string]any{"@type": "Merge", "enabledPermissions": map[string]any{}, "disabledPermissions": map[string]any{signIn: true}}
	default:
		if off == nil {
			off = map[string]any{}
			p["disabledPermissions"] = off
		}
		off[signIn] = true
	}
	return c.call(ctx, "x:Account/set", map[string]any{"update": map[string]any{id: map[string]any{"permissions": p}}}, nil)
}

// AppPassword is a password of its own on an account for one device's
// mail app (a phone's IMAP and SMTP sign-in): the server makes the
// secret, answers it once, and it is revoked alone, leaving the person's
// password and every other device as they are.
type AppPassword struct {
	// ID is the credential's id on the account (to revoke it).
	ID string
	// Secret is the password, answered this once.
	Secret string
}

// CreateAppPassword makes an app password on the account (the key acts
// for that account: the registry's AppPassword objects are the
// account's own).
func (c *Client) CreateAppPassword(ctx context.Context, accountID, description string) (AppPassword, error) {
	var r struct {
		Created map[string]struct {
			ID     json.RawMessage `json:"id"`
			Secret string          `json:"secret"`
		} `json:"created"`
	}
	args := map[string]any{"accountId": accountID, "create": map[string]any{"p": map[string]any{"description": description,
		"permissions": map[string]any{"@type": "Inherit"}}}}
	if err := c.call(ctx, "x:AppPassword/set", args, &r); err != nil {
		return AppPassword{}, err
	}
	got := r.Created["p"]
	id := strings.Trim(string(got.ID), `"`)
	if id == "" || got.Secret == "" {
		return AppPassword{}, errors.New("mailprov: the app password was made without an id or a secret")
	}
	return AppPassword{ID: id, Secret: got.Secret}, nil
}

// RevokeAppPassword removes one app password of the account; one already
// gone is fine, and so is a server that keeps none (Hearth Mail, where
// every sign-in is Hearth's): nothing made before opens anything there.
func (c *Client) RevokeAppPassword(ctx context.Context, accountID, id string) error {
	err := c.call(ctx, "x:AppPassword/set", map[string]any{"accountId": accountID, "destroy": []string{id}}, nil)
	var se *SetError
	if (errors.As(err, &se) && se.Type == "notFound") || errors.Is(err, ErrUnknownMethod) {
		return nil
	}
	return err
}

// AccountByAddress is the id of the user account whose address is
// local@domain on the mail server, "" when there is none. Accounts are
// found by name (the local part) and then by their domain, as the server
// queries no address.
func (c *Client) AccountByAddress(ctx context.Context, local, domain string) (string, error) {
	domainID, err := c.DomainID(ctx, domain)
	if err != nil || domainID == "" {
		return "", err
	}
	var q struct {
		IDs []string `json:"ids"`
	}
	if err := c.call(ctx, "x:Account/query", map[string]any{"filter": map[string]any{"name": strings.ToLower(local)}}, &q); err != nil {
		return "", err
	}
	if len(q.IDs) == 0 {
		return "", nil
	}
	var r struct {
		List []struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			DomainID string `json:"domainId"`
		} `json:"list"`
	}
	if err := c.call(ctx, "x:Account/get", map[string]any{"ids": q.IDs, "properties": []string{"name", "domainId"}}, &r); err != nil {
		return "", err
	}
	for _, a := range r.List {
		if a.DomainID == domainID && strings.EqualFold(a.Name, local) {
			return a.ID, nil
		}
	}
	return "", nil
}

// Name is an account's name (its address's local part).
func (c *Client) Name(ctx context.Context, id string) (string, error) {
	var r struct {
		List []struct {
			Name string `json:"name"`
		} `json:"list"`
	}
	if err := c.call(ctx, "x:Account/get", map[string]any{"ids": []string{id}, "properties": []string{"name"}}, &r); err != nil {
		return "", err
	}
	if len(r.List) != 1 || r.List[0].Name == "" {
		return "", errors.New("mailprov: the account has no name")
	}
	return r.List[0].Name, nil
}

// Destroy deletes an account and its mail.
func (c *Client) Destroy(ctx context.Context, id string) error {
	return c.call(ctx, "x:Account/set", map[string]any{"destroy": []string{id}}, nil)
}

// KeyAccount is the id of the account the API key belongs to (an admin
// of the mail server): Hearth's own way in, which mail administration
// never deletes or signs out (its password replaced would end the key).
func (c *Client) KeyAccount(ctx context.Context) (string, error) { return c.account(ctx) }

// account is the key's own account id (after the session is read).
func (c *Client) account(ctx context.Context) (string, error) {
	if _, err := c.capability(ctx); err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.acct, nil
}

// ownMethod names one of the server's own JMAP methods (its objects
// outside the registry) after its admin capability: the capability
// urn:hearth-mail:jmap makes LegalHold/set "hearth-mail:LegalHold/set".
// Called after account, which has read the session.
func (c *Client) ownMethod(name string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return ownPrefix(c.cap) + name
}

// Hold places a legal hold of the mail server's own on these accounts
// (hearth-mail:LegalHold: while it is on, the server destroys nothing of the
// accounts, whichever client asks, and keeps what is deleted in its
// archive). reference ties it to the Hearth hold ("hearth:hold:<user
// id>"); reason is recorded by the server's own audit. It returns the
// hold's id.
func (c *Client) Hold(ctx context.Context, accountIDs []string, name, reference, reason string) (string, error) {
	var r struct {
		Created map[string]struct {
			ID string `json:"id"`
		} `json:"created"`
	}
	acct, err := c.account(ctx)
	if err != nil {
		return "", err
	}
	hold := map[string]any{"name": name, "reference": reference, "scope": map[string]any{"accounts": accountIDs}}
	if err := c.call(ctx, c.ownMethod("LegalHold/set"), map[string]any{"accountId": acct, "create": map[string]any{"h": hold}, "reason": reason}, &r); err != nil {
		return "", err
	}
	id := r.Created["h"].ID
	if id == "" {
		return "", errors.New("mailprov: the hold was placed without an id")
	}
	return id, nil
}

// WidenHold makes an active hold cover these accounts: all it covers
// already and the new ones (the server refuses to leave one out).
func (c *Client) WidenHold(ctx context.Context, holdID string, accountIDs []string, reason string) error {
	acct, err := c.account(ctx)
	if err != nil {
		return err
	}
	return c.call(ctx, c.ownMethod("LegalHold/set"), map[string]any{"accountId": acct, "update": map[string]any{holdID: map[string]any{
		"scope": map[string]any{"accounts": accountIDs}}}, "reason": reason}, nil)
}

// HoldByReference is the id of the active hold with that reference and
// the accounts it covers, "" when there is none (a run that placed one and
// failed before recording it finds it again).
func (c *Client) HoldByReference(ctx context.Context, reference string) (string, []string, error) {
	var r struct {
		List []struct {
			ID        string `json:"id"`
			Reference string `json:"reference"`
			Released  bool   `json:"released"`
			Scope     struct {
				Accounts []string `json:"accounts"`
			} `json:"scope"`
		} `json:"list"`
	}
	acct, err := c.account(ctx)
	if err != nil {
		return "", nil, err
	}
	if err := c.call(ctx, c.ownMethod("LegalHold/get"), map[string]any{"accountId": acct, "ids": nil, "properties": []string{"id", "reference", "released", "scope"}}, &r); err != nil {
		return "", nil, err
	}
	for _, h := range r.List {
		if h.Reference == reference && !h.Released {
			return h.ID, h.Scope.Accounts, nil
		}
	}
	return "", nil, nil
}

// Release releases a hold (the server keeps it, read-only, for its
// audit, with reason as the release's reason); the account's deleted
// items follow the server's retention again.
func (c *Client) Release(ctx context.Context, holdID, reason string) error {
	acct, err := c.account(ctx)
	if err != nil {
		return err
	}
	return c.call(ctx, c.ownMethod("LegalHold/set"), map[string]any{"accountId": acct, "update": map[string]any{holdID: map[string]any{
		"released": true}}, "reason": reason}, nil)
}
