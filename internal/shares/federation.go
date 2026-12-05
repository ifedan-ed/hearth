package shares

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/netguard"
	"hearth/internal/notifications"
	"hearth/internal/secretbox"
	"hearth/internal/storage"
	"hearth/internal/storage/webdav"
)

// Federated sharing through Open Cloud Mesh, in the shape the servers
// that federate with Hearth speak it (checked against their
// cloud_federation_api and federatedfilesharing):
//
//   - discovery at /ocm-provider/ and /.well-known/ocm names our endpoint
//     (<origin>/ocm) and where shares are read (/public.php/webdav/);
//   - a share is a POST to the other side's <endPoint>/shares carrying a
//     shared secret, which is the share's token: the receiving server reads
//     the files at /public.php/webdav/ signing in with the token as the
//     user name and an empty password;
//   - acceptance, refusal and withdrawal travel as POSTs to
//     <endPoint>/notifications (SHARE_ACCEPTED, SHARE_DECLINED,
//     SHARE_UNSHARED), each carrying the shared secret, which is checked.
//
// Requests are not signed (the other servers accept unsigned
// requests from servers that publish no key, unless their admin
// enforces signing).

// OCMVersion is the protocol version Hearth answers with.
const OCMVersion = "1.1.0"

// CloudID is a person on a server: user@server (server may carry a scheme
// and a port).
type CloudID struct {
	User   string
	Server string // host[:port][/path], or with http:// for an http server
}

func (c CloudID) String() string { return c.User + "@" + c.Server }

// BaseURL is the server's address.
func (c CloudID) BaseURL() string {
	if strings.HasPrefix(c.Server, "http://") || strings.HasPrefix(c.Server, "https://") {
		return strings.TrimRight(c.Server, "/")
	}
	return "https://" + strings.TrimRight(c.Server, "/")
}

// ParseCloudID reads user@server; the user part may itself hold an @.
func ParseCloudID(s string) (CloudID, error) {
	s = strings.TrimSpace(s)
	i := strings.LastIndexByte(s, '@')
	bad := fault.Invalid("cloud_id", "Write it as name@server")
	if i <= 0 || i == len(s)-1 || len(s) > 400 || strings.ContainsAny(s, " \t\r\n") {
		return CloudID{}, bad
	}
	id := CloudID{User: s[:i], Server: strings.TrimRight(s[i+1:], "/")}
	u, err := url.Parse(id.BaseURL())
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return CloudID{}, bad
	}
	return id, nil
}

// ownHost is this server as it appears in cloud ids (with http:// when it
// is served over http, which only tests do).
func (s *Service) ownHost() string {
	if strings.HasPrefix(s.origin, "https://") {
		return strings.TrimPrefix(s.origin, "https://")
	}
	return s.origin
}

// CloudIDOf is a local person's federated id.
func (s *Service) CloudIDOf(username string) string { return username + "@" + s.ownHost() }

// Discovery is the OCM discovery document.
type Discovery struct {
	Enabled       bool           `json:"enabled"`
	APIVersion    string         `json:"apiVersion"`
	Version       string         `json:"version"`
	EndPoint      string         `json:"endPoint"`
	Provider      string         `json:"provider"`
	ResourceTypes []ResourceType `json:"resourceTypes"`
	Capabilities  []string       `json:"capabilities"`
}

// ResourceType is one kind of thing that can be shared.
type ResourceType struct {
	Name       string            `json:"name"`
	ShareTypes []string          `json:"shareTypes"`
	Protocols  map[string]string `json:"protocols"`
}

// WebDAVPath is where federated servers read our shares.
const WebDAVPath = "/public.php/webdav/"

// Discover is our own discovery document.
func (s *Service) Discover() Discovery {
	return Discovery{Enabled: s.fed.Enabled, APIVersion: "1.0-proposal1", Version: OCMVersion, EndPoint: s.origin + "/ocm",
		Provider: "Hearth", Capabilities: []string{"/notifications"},
		ResourceTypes: []ResourceType{{Name: "file", ShareTypes: []string{"user"}, Protocols: map[string]string{"webdav": WebDAVPath}}}}
}

// --------------------------------------------------------------- client --

// federationClient makes the client for other servers. Unless insecure is
// set (tests on one machine), it reaches addresses on the open internet
// only (netguard.Internet), judged after resolving: a share to
// user@10.0.0.5, or to a name on the private network, must not make this server
// call into its own network.
func federationClient(insecure bool) *http.Client {
	d := netguard.InternetDialer(10*time.Second, insecure)
	tr := &http.Transport{DialContext: d.DialContext, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 20 * time.Second,
		MaxIdleConnsPerHost: 4}
	return &http.Client{Transport: tr, Timeout: 30 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 || (!insecure && req.URL.Scheme != "https") {
			return errors.New("federation: redirect refused")
		}
		return nil
	}}
}

// discovered caches other servers' discovery documents for a while.
var (
	discMu    sync.Mutex
	discCache = map[string]cachedDiscovery{}
)

type cachedDiscovery struct {
	at  time.Time
	doc Discovery
}

// discover reads another server's OCM discovery.
func (s *Service) discover(ctx context.Context, base string) (Discovery, error) {
	discMu.Lock()
	c, ok := discCache[base]
	discMu.Unlock()
	if ok && time.Since(c.at) < 10*time.Minute {
		return c.doc, nil
	}
	if !s.fed.AllowInsecure && !strings.HasPrefix(base, "https://") {
		return Discovery{}, fault.Invalid("remote_insecure", "The other server must use https")
	}
	var doc Discovery
	var lastErr error
	for _, p := range []string{"/.well-known/ocm", "/ocm-provider/"} {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+p, nil)
		req.Header.Set("Accept", "application/json")
		resp, err := s.fed.HTTP.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc)
		resp.Body.Close()
		if err == nil && resp.StatusCode == http.StatusOK && doc.EndPoint != "" {
			discMu.Lock()
			discCache[base] = cachedDiscovery{at: time.Now(), doc: doc}
			discMu.Unlock()
			return doc, nil
		}
		lastErr = fmt.Errorf("discovery at %s: %d", p, resp.StatusCode)
	}
	s.log.WarnContext(ctx, "OCM discovery failed", "server", base, "err", lastErr)
	return Discovery{}, fault.New(502, "remote_unreachable", "The other server could not be reached")
}

// post sends JSON to another server's OCM endpoint.
func (s *Service) post(ctx context.Context, endPoint, path string, body any) (*http.Response, []byte, error) {
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endPoint, "/")+path, bytes.NewReader(raw))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := s.fed.HTTP.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp, data, nil
}

// --------------------------------------------------------------- sending --

// FlexString reads a JSON string or number as text: servers differ in how
// they send ids (some send a share's id as a number in some places).
type FlexString string

func (f *FlexString) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*f = FlexString(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*f = FlexString(n.String())
	return nil
}

// ocmShare is a share as OCM carries it.
type ocmShare struct {
	ShareWith           string      `json:"shareWith"`
	Name                string      `json:"name"`
	Description         string      `json:"description"`
	ProviderID          FlexString  `json:"providerId"`
	Owner               string      `json:"owner"`
	OwnerDisplayName    string      `json:"ownerDisplayName"`
	SharedBy            string      `json:"sharedBy"`
	SharedByDisplayName string      `json:"sharedByDisplayName"`
	Sender              string      `json:"sender,omitempty"`
	SenderDisplayName   string      `json:"senderDisplayName,omitempty"`
	ShareType           string      `json:"shareType"`
	ResourceType        string      `json:"resourceType"`
	Protocol            OCMProtocol `json:"protocol"`
}

// OCMProtocol says how a share is read: webdav with a shared secret,
// either in options (OCM 1.0, the common default) or in webdav (1.1).
type OCMProtocol struct {
	Name    string      `json:"name"`
	Options *OCMOptions `json:"options,omitempty"`
	WebDAV  *OCMWebDAV  `json:"webdav,omitempty"`
}

// OCMOptions is the 1.0 form of the protocol's details.
type OCMOptions struct {
	SharedSecret string `json:"sharedSecret"`
	Permissions  string `json:"permissions,omitempty"`
}

// OCMWebDAV is the 1.1 form.
type OCMWebDAV struct {
	SharedSecret string `json:"sharedSecret"`
	URI          string `json:"uri,omitempty"`
}

// sendRemote offers a share to a person on another server.
func (s *Service) sendRemote(ctx context.Context, actor files.User, item files.Node, row store.Share) error {
	id, _ := ParseCloudID(row.WithText)
	doc, err := s.discover(ctx, id.BaseURL())
	if err != nil {
		return err
	}
	if !doc.Enabled {
		return fault.New(502, "remote_federation_off", "The other server does not accept shares")
	}
	u, err := store.New(s.pool).GetUser(ctx, actor.ID)
	if err != nil {
		return err
	}
	display := u.DisplayName
	if display == "" {
		display = u.Username
	}
	me := s.CloudIDOf(u.Username)
	body := ocmShare{ShareWith: id.String(), Name: item.Name, ProviderID: FlexString(strconv.FormatInt(row.ID, 10)), Owner: me,
		OwnerDisplayName: display, SharedBy: me, SharedByDisplayName: display, Sender: me, SenderDisplayName: display,
		ShareType: "user", ResourceType: "file",
		Protocol: OCMProtocol{Name: "webdav", Options: &OCMOptions{SharedSecret: *row.Token, Permissions: "{http://open-cloud-mesh.org/ns}share-permissions"}}}
	resp, data, err := s.post(ctx, doc.EndPoint, "/shares", body)
	if err != nil {
		s.log.WarnContext(ctx, "OCM share not delivered", "err", err)
		return fault.New(502, "remote_unreachable", "The other server could not be reached")
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		var msg struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &msg)
		s.log.WarnContext(ctx, "OCM share refused", "status", resp.StatusCode, "message", msg.Message)
		return fault.New(502, "remote_refused", "The other server refused the share")
	}
	return nil
}

// notifyRemoteUnshare tells the other server a share we made is gone.
func (s *Service) notifyRemoteUnshare(ctx context.Context, row store.Share) {
	id, err := ParseCloudID(row.WithText)
	if err != nil || row.Token == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		doc, err := s.discover(ctx, id.BaseURL())
		if err != nil {
			return
		}
		_, _, err = s.post(ctx, doc.EndPoint, "/notifications", ocmNotification{NotificationType: "SHARE_UNSHARED", ResourceType: "file",
			ProviderID: FlexString(strconv.FormatInt(row.ID, 10)), Notification: map[string]any{"sharedSecret": *row.Token, "message": "File was unshared"}})
		if err != nil {
			s.log.WarnContext(ctx, "OCM unshare not delivered", "err", err)
		}
	}()
}

// ------------------------------------------------------------- receiving --

// IncomingShare is a share offered to someone here, as the API receives
// it (the JSON of POST /ocm/shares).
type IncomingShare = ocmShare

// ocmError is how OCM answers a refused request.
func ocmError(status int, msg string) error {
	return fault.New(status, "ocm", msg)
}

// errTooManyOffers is the limiter's refusal, the same for every name.
var errTooManyOffers = ocmError(http.StatusTooManyRequests, "Too many shares offered; try again later")

// offerAllowed counts one offer for a recipient name against the one
// control on the route (Federation.Offers). Every name is counted, an
// account's or not, so the refusal says nothing about who exists; a
// limiter that cannot answer lets the offer through.
func (s *Service) offerAllowed(ctx context.Context, name string) bool {
	if s.fed.Offers == nil {
		return true
	}
	// Hashed: the name is whatever the caller sent, of any length.
	sum := sha256.Sum256([]byte(strings.ToLower(name)))
	ok, err := s.fed.Offers.Allow(ctx, hex.EncodeToString(sum[:16]))
	if err != nil {
		s.log.WarnContext(ctx, "federated offers' limit not checked", "err", err)
		return true
	}
	return ok
}

// Receive records a share another server offers to someone here; they
// see it once they accept. It returns the name to answer with.
//
// Whoever posts an offer is not signed in and, in this version of the
// protocol, not proven to be the server it names. So:
//   - The recipient is found by username only (never by e-mail
//     address), and the answer is the same whether the offer was kept
//     or not: the name as it was sent, never the account's display
//     name. An unknown, switched-off or guest account, or one whose
//     policy refuses shares from other servers, is answered like a
//     real one and nothing is stored. The route tells nobody which
//     accounts exist.
//   - An offer that is already there (same server, share id and
//     recipient) is left as it is, and nobody is told again: a second
//     post cannot replace the secret of a share someone accepted, nor
//     fill their notifications.
//   - Offers are limited per recipient name (offerAllowed).
func (s *Service) Receive(ctx context.Context, in IncomingShare) (string, error) {
	if !s.fed.Enabled {
		return "", ocmError(503, "Server does not support federated cloud sharing")
	}
	if in.ShareWith == "" || in.Name == "" || in.ProviderID == "" || in.Owner == "" {
		return "", ocmError(400, "Missing arguments")
	}
	if in.ResourceType != "file" {
		return "", ocmError(501, "Resource type not supported")
	}
	if in.ShareType != "user" {
		return "", ocmError(501, "Share type not supported")
	}
	secret := ""
	switch {
	case in.Protocol.Options != nil && in.Protocol.Options.SharedSecret != "":
		secret = in.Protocol.Options.SharedSecret
	case in.Protocol.WebDAV != nil && in.Protocol.WebDAV.SharedSecret != "":
		secret = in.Protocol.WebDAV.SharedSecret
	}
	if in.Protocol.Name != "webdav" && in.Protocol.Name != "multi" || secret == "" {
		return "", ocmError(501, "Unsupported protocol for data exchange.")
	}
	to, err := ParseCloudID(in.ShareWith)
	if err != nil || !sameServer(to.Server, s.ownHost()) {
		return "", ocmError(400, "Share is not for this server")
	}
	owner, err := ParseCloudID(in.Owner)
	if err != nil {
		return "", ocmError(400, "Bad owner")
	}
	// Everything the offer itself can get wrong is judged before the
	// recipient is looked up, so no refusal depends on who exists.
	name := strings.Trim(storage.Name(strings.Trim(in.Name, "/")), " ")
	if name == "" || name == "." {
		return "", ocmError(400, "Bad name")
	}
	if !s.offerAllowed(ctx, to.User) {
		return "", errTooManyOffers
	}
	q := store.New(s.pool)
	u, err := q.GetUserByUsername(ctx, to.User)
	if err != nil && !db.NotFound(err) {
		return "", err
	}
	// Nobody to offer it to, or the recipient's sharing policy (O5)
	// takes no shares from other servers: answered like a kept offer.
	if err != nil || u.DisabledAt != nil || u.Kind == "guest" || s.policedFederation(ctx, u.ID) != nil {
		s.log.InfoContext(ctx, "federated offer dropped: no such recipient, or their policy refuses it", "owner", in.Owner)
		return to.User, nil
	}
	sealed, err := s.box.Seal([]byte(secret), remoteSecretContext(u.ID))
	if err != nil {
		return "", err
	}
	sender := in.SharedByDisplayName
	if sender == "" {
		sender = in.OwnerDisplayName
	}
	if sender == "" {
		sender = in.Owner
	}
	if _, err := q.CreateRemoteShare(ctx, store.CreateRemoteShareParams{UserID: u.ID, RemoteUrl: owner.BaseURL(), RemoteShareID: string(in.ProviderID),
		Owner: in.Owner, Sender: sender, Name: name, ResourceType: in.ResourceType, SecretEnc: sealed,
		Permissions: int32(files.PermRead | files.PermUpdate | files.PermCreate | files.PermDelete)}); db.NotFound(err) {
		// Already offered: the row stays as it is (CreateRemoteShare).
		return to.User, nil
	} else if err != nil {
		return "", err
	}
	if s.notes != nil {
		if announce, err := s.notes.Notify(ctx, nil, u.ID, notifications.KindShare, sender+" shared "+name+" with you from another server", "/files/shared"); err == nil {
			announce()
		}
	}
	return to.User, nil
}

// sameServer compares server parts of cloud ids, ignoring the scheme.
func sameServer(a, b string) bool {
	strip := func(s string) string {
		s = strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(s), "https://"), "http://")
		return strings.TrimRight(s, "/")
	}
	return strip(a) == strip(b)
}

func remoteSecretContext(uid int64) string { return "ocm-secret:" + strconv.FormatInt(uid, 10) }

// ocmNotification is the body of POST /ocm/notifications.
type ocmNotification struct {
	NotificationType string         `json:"notificationType"`
	ResourceType     string         `json:"resourceType"`
	ProviderID       FlexString     `json:"providerId"`
	Notification     map[string]any `json:"notification"`
}

// IncomingNotification is the JSON of POST /ocm/notifications.
type IncomingNotification = ocmNotification

// Notified handles a notification from another server: about a share we
// made (accepted, declined) or one we received (withdrawn). The shared
// secret must match, so nobody else can drop a share.
func (s *Service) Notified(ctx context.Context, n IncomingNotification) error {
	if !s.fed.Enabled {
		return ocmError(503, "Server does not support federated cloud sharing")
	}
	secret, _ := n.Notification["sharedSecret"].(string)
	if n.ProviderID == "" || secret == "" {
		return ocmError(400, "Missing arguments")
	}
	q := store.New(s.pool)
	switch n.NotificationType {
	case "SHARE_ACCEPTED", "SHARE_DECLINED", "RESHARE_UNDO":
		id, err := strconv.ParseInt(string(n.ProviderID), 10, 64)
		if err != nil {
			return ocmError(403, "RESOURCE_NOT_FOUND")
		}
		row, err := q.GetShare(ctx, id)
		if err != nil || row.ShareType != TypeRemote || row.Token == nil || !sameSecret(*row.Token, secret) {
			return ocmError(403, "RESOURCE_NOT_FOUND")
		}
		if n.NotificationType != "SHARE_ACCEPTED" {
			return q.DeleteShare(ctx, row.ID)
		}
		return q.SetShareRemoteID(ctx, store.SetShareRemoteIDParams{ID: row.ID, RemoteID: "accepted"})
	case "SHARE_UNSHARED", "RESHARE_CHANGE_PERMISSION":
		rows, err := q.RemoteSharesByProvider(ctx, string(n.ProviderID))
		if err != nil {
			return err
		}
		found := false
		for _, r := range rows {
			plain, err := s.box.Open(r.SecretEnc, remoteSecretContext(r.UserID))
			if err != nil || !sameSecret(string(plain), secret) {
				continue
			}
			found = true
			if n.NotificationType == "SHARE_UNSHARED" {
				if err := q.DeleteRemoteShare(ctx, r.ID); err != nil {
					return err
				}
				s.files.Invalidate(r.UserID)
				s.files.Narrowed(ctx, files.Narrowing{Users: []int64{r.UserID}})
			}
		}
		if !found {
			return ocmError(403, "RESOURCE_NOT_FOUND")
		}
		return nil
	}
	return ocmError(501, "Notification type not supported")
}

// RemoteShare is a share offered to someone here from another server.
type RemoteShare struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Owner     string    `json:"owner"`
	Sender    string    `json:"sender"`
	Server    string    `json:"server"`
	Accepted  bool      `json:"accepted"`
	Path      string    `json:"path,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// RemoteShares lists the shares other servers offered one.
func (s *Service) RemoteShares(ctx context.Context, actor files.User) ([]RemoteShare, error) {
	rows, err := store.New(s.pool).RemoteSharesOfUser(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	out := make([]RemoteShare, len(rows))
	for i, r := range rows {
		out[i] = RemoteShare{ID: r.ID, Name: r.Name, Owner: r.Owner, Sender: r.Sender, Server: r.RemoteUrl, Accepted: r.Accepted, CreatedAt: r.CreatedAt}
		if r.Accepted {
			out[i].Path = "/" + strings.Trim(r.MountPath, "/")
		}
	}
	return out, nil
}

// ownRemote loads one of the actor's remote shares.
func (s *Service) ownRemote(ctx context.Context, actor files.User, id int64) (store.RemoteShare, error) {
	r, err := store.New(s.pool).GetRemoteShare(ctx, id)
	if db.NotFound(err) || (err == nil && r.UserID != actor.ID) {
		return store.RemoteShare{}, ErrNotFound
	}
	return r, err
}

// AnswerRemote accepts or declines a share from another server, and tells
// that server.
func (s *Service) AnswerRemote(ctx context.Context, actor files.User, id int64, accept bool) error {
	r, err := s.ownRemote(ctx, actor, id)
	if err != nil {
		return err
	}
	q := store.New(s.pool)
	kind := "SHARE_DECLINED"
	if accept {
		if err := s.policedFederation(ctx, actor.ID); err != nil {
			return err
		}
		kind = "SHARE_ACCEPTED"
		// Accepted with no place yet: the files core places it under its
		// own name, or " (2)" when a mount or one's own entry at the top
		// has that (docs/sync-api.md section 4, changelog (o)).
		if err := q.AcceptRemoteShare(ctx, store.AcceptRemoteShareParams{ID: r.ID, MountPath: ""}); err != nil {
			return err
		}
		if err := s.files.PlaceArrivals(ctx, actor); err != nil {
			return err
		}
	} else if err := q.DeleteRemoteShare(ctx, r.ID); err != nil {
		return err
	}
	s.tellRemote(ctx, r, kind)
	return nil
}

// LeaveRemote drops an accepted share from another server (as declining
// it, which is what other servers send too).
func (s *Service) LeaveRemote(ctx context.Context, actor files.User, id int64) error {
	r, err := s.ownRemote(ctx, actor, id)
	if err != nil {
		return err
	}
	if err := store.New(s.pool).DeleteRemoteShare(ctx, r.ID); err != nil {
		return err
	}
	s.files.Invalidate(actor.ID)
	s.files.Narrowed(ctx, files.Narrowing{Users: []int64{actor.ID}})
	s.tellRemote(ctx, r, "SHARE_DECLINED")
	return nil
}

// tellRemote sends a notification about a share we received.
func (s *Service) tellRemote(ctx context.Context, r store.RemoteShare, kind string) {
	secret, err := s.box.Open(r.SecretEnc, remoteSecretContext(r.UserID))
	if err != nil {
		return
	}
	doc, err := s.discover(ctx, r.RemoteUrl)
	if err != nil {
		return
	}
	resp, _, err := s.post(ctx, doc.EndPoint, "/notifications", ocmNotification{NotificationType: kind, ResourceType: "file",
		ProviderID: FlexString(r.RemoteShareID), Notification: map[string]any{"sharedSecret": string(secret), "message": kind}})
	if err != nil {
		s.log.WarnContext(ctx, "OCM notification not delivered", "kind", kind, "err", err)
	} else if resp.StatusCode >= 300 {
		s.log.WarnContext(ctx, "OCM notification refused", "kind", kind, "status", resp.StatusCode)
	}
}

// OpenRemote is the files core's RemoteOpener: an accepted remote share as
// a WebDAV backend on the other server, signed in with the shared secret.
func (s *Service) OpenRemote(ctx context.Context, id int64) (storage.Backend, error) {
	r, err := store.New(s.pool).GetRemoteShare(ctx, id)
	if err != nil || !r.Accepted {
		return nil, files.ErrNotFound
	}
	// Its holder's sharing policy now (O5): none from other servers.
	if err := s.policedFederation(ctx, r.UserID); err != nil {
		return nil, err
	}
	secret, err := s.box.Open(r.SecretEnc, remoteSecretContext(r.UserID))
	if err != nil {
		return nil, err
	}
	path := WebDAVPath
	if doc, err := s.discover(ctx, r.RemoteUrl); err == nil {
		for _, rt := range doc.ResourceTypes {
			if rt.Name == "file" && rt.Protocols["webdav"] != "" {
				path = rt.Protocols["webdav"]
			}
		}
	}
	root := strings.TrimRight(r.RemoteUrl, "/") + "/" + strings.TrimLeft(path, "/")
	// A shared file is itself the WebDAV root: then a one-file backend.
	if _, isFile, err := probeRoot(ctx, s.fed.HTTP, root, string(secret)); err != nil {
		return nil, err
	} else if isFile {
		return &remoteFile{url: root, user: string(secret), client: s.fed.HTTP}, nil
	}
	return webdav.New(webdav.Config{URL: root, Username: string(secret),
		// The same guard as every federation request: no private addresses.
		Transport: s.fed.HTTP.Transport})
}

// SealedColumns is the secret of shares received from other servers,
// sealed with the master key (internal/reseal).
var SealedColumns = []secretbox.Column{
	{Table: "remote_shares", Column: "secret_enc", Fields: []string{"user_id"}, Context: secretbox.ByID(remoteSecretContext)},
}
