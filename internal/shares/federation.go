package shares

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/notifications"
	"hearth/internal/ocm"
	"hearth/internal/secretbox"
	"hearth/internal/storage"
	"hearth/internal/storage/webdav"
)

// Federated sharing through Open Cloud Mesh (internal/ocm says which
// version, and how servers find each other and prove their requests):
//
//   - a share is a POST to the other side's <endPoint>/shares carrying a
//     shared secret, which is the share's token: the receiving server reads
//     the files over WebDAV with it, as a bearer token at the address the
//     share names. Servers of the first version (Discovery.Old) get that
//     version's form, and read at /public.php/webdav/ with the token as
//     the user name and an empty password;
//   - acceptance, refusal and withdrawal travel as POSTs to
//     <endPoint>/notifications (SHARE_ACCEPTED, SHARE_DECLINED,
//     SHARE_UNSHARED).

// CloudIDOf is a local person's federated id.
func (s *Service) CloudIDOf(username string) string { return username + "@" + s.ocm.Host() }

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

// ocmShare is a share as OCM carries it. SharedBy is Sender's name in the
// protocol's first version.
type ocmShare struct {
	ShareWith           string      `json:"shareWith"`
	Name                string      `json:"name"`
	Description         string      `json:"description"`
	ProviderID          FlexString  `json:"providerId"`
	Owner               string      `json:"owner"`
	OwnerDisplayName    string      `json:"ownerDisplayName"`
	SharedBy            string      `json:"sharedBy,omitempty"`
	SharedByDisplayName string      `json:"sharedByDisplayName,omitempty"`
	Sender              string      `json:"sender,omitempty"`
	SenderDisplayName   string      `json:"senderDisplayName,omitempty"`
	ShareType           string      `json:"shareType"`
	ResourceType        string      `json:"resourceType"`
	Expiration          int64       `json:"expiration,omitempty"`
	Protocol            OCMProtocol `json:"protocol"`
}

// OCMProtocol says how a share is read: over WebDAV, with a shared
// secret, in webdav or, in the first version, in options.
type OCMProtocol struct {
	Name    string      `json:"name"`
	Options *OCMOptions `json:"options,omitempty"`
	WebDAV  *OCMWebDAV  `json:"webdav,omitempty"`
}

// OCMOptions is the first version's form of the protocol's details.
type OCMOptions struct {
	SharedSecret string   `json:"sharedSecret"`
	Permissions  string   `json:"permissions,omitempty"`
	Requirements []string `json:"requirements,omitempty"`
}

// OCMWebDAV is today's form.
type OCMWebDAV struct {
	URI          string   `json:"uri"`
	SharedSecret string   `json:"sharedSecret"`
	Permissions  []string `json:"permissions,omitempty"`
	// Requirements are what a reader must be able to do besides (a token
	// exchange, a second factor).
	Requirements []string `json:"requirements,omitempty"`
}

// resourceType is what a file or folder is called to a server.
func resourceType(to ocm.Discovery, isDir bool) string {
	// The first version has files only.
	if isDir && !to.Old() {
		return "folder"
	}
	return "file"
}

// sendRemote offers a share to a person on another server.
func (s *Service) sendRemote(ctx context.Context, actor files.User, item files.Node, row store.Share) error {
	id, _ := ocm.ParseCloudID(row.WithText)
	doc, err := s.ocm.Discover(ctx, id.BaseURL())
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
	display := displayOr(u.DisplayName, u.Username)
	me := s.CloudIDOf(u.Username)
	body := ocmShare{ShareWith: id.String(), Name: item.Name, ProviderID: FlexString(strconv.FormatInt(row.ID, 10)), Owner: me,
		OwnerDisplayName: display, SharedBy: me, SharedByDisplayName: display, Sender: me, SenderDisplayName: display,
		ShareType: "user", ResourceType: resourceType(doc, item.IsDir)}
	if row.ExpiresAt != nil {
		body.Expiration = row.ExpiresAt.Unix()
	}
	if doc.Old() {
		body.Protocol = OCMProtocol{Name: "webdav", Options: &OCMOptions{SharedSecret: *row.Token, Permissions: "{http://open-cloud-mesh.org/ns}share-permissions"}}
	} else {
		perm, may := files.Perm(row.Permissions), []string{"read"}
		if perm&(files.PermCreate|files.PermUpdate|files.PermDelete) != 0 {
			may = append(may, "write")
		}
		if perm&files.PermShare != 0 {
			may = append(may, "share")
		}
		body.Protocol = OCMProtocol{Name: "webdav", WebDAV: &OCMWebDAV{URI: s.origin + ocm.WebDAVPath, SharedSecret: *row.Token, Permissions: may}}
	}
	status, data, err := s.ocm.Post(ctx, id.BaseURL(), "/shares", body)
	if err != nil {
		s.log.WarnContext(ctx, "OCM share not delivered", "err", err)
		return fault.New(502, "remote_unreachable", "The other server could not be reached")
	}
	if status != http.StatusCreated && status != http.StatusOK {
		var msg struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &msg)
		s.log.WarnContext(ctx, "OCM share refused", "status", status, "message", msg.Message)
		return fault.New(502, "remote_refused", "The other server refused the share")
	}
	return nil
}

// notifyRemoteUnshare tells the other server a share we made is gone.
func (s *Service) notifyRemoteUnshare(ctx context.Context, row store.Share) {
	id, err := ocm.ParseCloudID(row.WithText)
	if err != nil || row.Token == nil {
		return
	}
	item, _ := store.New(s.pool).GetEntryByID(ctx, row.FileID)
	s.tellServer(ctx, id.BaseURL(), "SHARE_UNSHARED", strconv.FormatInt(row.ID, 10), *row.Token, id.User,
		func(to ocm.Discovery) string { return resourceType(to, item.IsDir) })
}

// tellServer sends another server a notification about a share, in the
// background: nobody waits for a server that is away.
func (s *Service) tellServer(ctx context.Context, server, kind, id, secret, grantee string, resource func(ocm.Discovery) string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		doc, err := s.ocm.Discover(ctx, server)
		if err != nil {
			return
		}
		// The secret, and the id beside the notification, are the first
		// version's; today's names the share in "file".
		status, _, err := s.ocm.Post(ctx, server, "/notifications", ocmNotification{NotificationType: kind, SenderDomain: s.ocm.Host(),
			ResourceType: resource(doc), ProviderID: FlexString(id),
			Notification: NotificationDetails{Message: kind, SharedSecret: secret, Grantee: grantee, File: NotificationFile{ProviderID: FlexString(id)}}})
		if err != nil {
			s.log.WarnContext(ctx, "OCM notification not delivered", "kind", kind, "err", err)
		} else if status >= 300 {
			s.log.WarnContext(ctx, "OCM notification refused", "kind", kind, "status", status)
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
	if s.offers == nil {
		return true
	}
	// Hashed: the name is whatever the caller sent, of any length.
	sum := sha256.Sum256([]byte(strings.ToLower(name)))
	ok, err := s.offers.Allow(ctx, hex.EncodeToString(sum[:16]))
	if err != nil {
		s.log.WarnContext(ctx, "federated offers' limit not checked", "err", err)
		return true
	}
	return ok
}

// OfferAllowed counts a chat offered to somebody here with the shares.
func (s *Service) OfferAllowed(ctx context.Context, name string) error {
	if !s.offerAllowed(ctx, name) {
		return errTooManyOffers
	}
	return nil
}

// Receive records a share another server offers to someone here; they
// see it once they accept. It returns the name to answer with.
//
// An offer must come from the server of the owner it names
// (ocm.Service.Proven), which is where the share is read afterwards; one
// from a server that does not sign its requests is taken as it is. Anybody
// can have a server, so:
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
func (s *Service) Receive(ctx context.Context, from ocm.Request, in IncomingShare) (string, error) {
	if !s.ocm.Enabled() {
		return "", ocmError(503, "Server does not support federated cloud sharing")
	}
	if in.ShareWith == "" || in.Name == "" || in.ProviderID == "" || in.Owner == "" {
		return "", ocmError(400, "Missing arguments")
	}
	if in.ResourceType != "file" && in.ResourceType != "folder" {
		return "", ocmError(501, "Resource type not supported")
	}
	if in.ShareType != "user" {
		return "", ocmError(501, "Share type not supported")
	}
	var secret, uri string
	var requires []string
	if o := in.Protocol.Options; o != nil {
		secret, requires = o.SharedSecret, o.Requirements
	}
	if d := in.Protocol.WebDAV; d != nil && d.SharedSecret != "" {
		secret, uri, requires = d.SharedSecret, d.URI, d.Requirements
	}
	if in.Protocol.Name != "webdav" && in.Protocol.Name != "multi" || secret == "" {
		return "", ocmError(501, "Unsupported protocol for data exchange.")
	}
	if len(requires) > 0 {
		return "", ocmError(501, "Requirements not supported")
	}
	if strings.Contains(uri, "://") && !s.ocm.Reachable(uri) {
		return "", ocmError(400, "Bad uri")
	}
	to, err := ocm.ParseCloudID(in.ShareWith)
	if err != nil || !ocm.SameServer(to.Server, s.ocm.Host()) {
		return "", ocmError(400, "Share is not for this server")
	}
	owner, err := ocm.ParseCloudID(in.Owner)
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
	if _, err := s.ocm.Proven(ctx, from, owner.BaseURL()); err != nil {
		return "", err
	}
	q := store.New(s.pool)
	u, err := q.GetUserByUsername(ctx, to.User)
	// ownCloud Infinite Scale names the server twice: ana@here@here.
	if again, bad := ocm.ParseCloudID(to.User); db.NotFound(err) && bad == nil && ocm.SameServer(again.Server, s.ocm.Host()) {
		u, err = q.GetUserByUsername(ctx, again.User)
	}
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
	sender := cmp.Or(in.SenderDisplayName, in.SharedByDisplayName, in.OwnerDisplayName, in.Owner)
	if _, err := q.CreateRemoteShare(ctx, store.CreateRemoteShareParams{UserID: u.ID, RemoteUrl: owner.BaseURL(), RemoteShareID: string(in.ProviderID),
		Owner: in.Owner, Sender: sender, Name: name, ResourceType: in.ResourceType, SecretEnc: sealed, Uri: uri,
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

func remoteSecretContext(uid int64) string { return "ocm-secret:" + strconv.FormatInt(uid, 10) }

// ocmNotification is the body of POST /ocm/notifications.
type ocmNotification struct {
	NotificationType string              `json:"notificationType"`
	SenderDomain     string              `json:"senderDomain,omitempty"`
	ResourceType     string              `json:"resourceType"`
	ProviderID       FlexString          `json:"providerId,omitempty"`
	Notification     NotificationDetails `json:"notification"`
}

// NotificationDetails says which share: in File, and before that by its
// secret.
type NotificationDetails struct {
	Message      string `json:"message,omitempty"`
	SharedSecret string `json:"sharedSecret,omitempty"`
	// Grantee is whom the share was made with, as their server names them:
	// OpenCloud and ownCloud Infinite Scale find the share by it.
	Grantee string           `json:"grantee,omitempty"`
	File    NotificationFile `json:"file"`
}

// NotificationFile names a share by the id its server gave it.
type NotificationFile struct {
	ProviderID FlexString `json:"providerId"`
}

// IncomingNotification is the JSON of POST /ocm/notifications.
type IncomingNotification = ocmNotification

// errNoSuchShare is the one refusal of a notification about a share that
// is not there, or not the sender's.
var errNoSuchShare = ocmError(http.StatusForbidden, "RESOURCE_NOT_FOUND")

// Notified handles a notification from another server: about a share we
// made (accepted, declined) or one we received (withdrawn). Only the
// server on the other side of the share is heard: it signs the
// notification or, where it signs nothing, sends the share's secret.
func (s *Service) Notified(ctx context.Context, from ocm.Request, n IncomingNotification) error {
	if !s.ocm.Enabled() {
		return ocmError(503, "Server does not support federated cloud sharing")
	}
	providerID, secret := string(cmp.Or(n.Notification.File.ProviderID, n.ProviderID)), n.Notification.SharedSecret
	// server is the share's other side, want its secret.
	theirs := func(server, want string) bool {
		if secret != "" && !sameSecret(want, secret) {
			return false
		}
		signed, err := s.ocm.Proven(ctx, from, server)
		return err == nil && (signed || secret != "")
	}
	q := store.New(s.pool)
	switch n.NotificationType {
	case "":
		return ocmError(400, "Missing arguments")
	case "SHARE_ACCEPTED", "SHARE_DECLINED", "RESHARE_UNDO":
		id, err := strconv.ParseInt(providerID, 10, 64)
		if err != nil {
			return errNoSuchShare
		}
		row, err := q.GetShare(ctx, id)
		if err != nil || row.ShareType != TypeRemote || row.Token == nil {
			return errNoSuchShare
		}
		if to, err := ocm.ParseCloudID(row.WithText); err != nil || !theirs(to.BaseURL(), *row.Token) {
			return errNoSuchShare
		}
		if n.NotificationType != "SHARE_ACCEPTED" {
			return q.DeleteShare(ctx, row.ID)
		}
		return q.SetShareRemoteID(ctx, store.SetShareRemoteIDParams{ID: row.ID, RemoteID: "accepted"})
	case "SHARE_UNSHARED", "SHARE_CHANGE_PERMISSION", "RESHARE_CHANGE_PERMISSION":
		// OpenCloud and ownCloud Infinite Scale say it with no signature and
		// no secret. Such a withdrawal is only a hint: the share's own server
		// is asked for the share.
		hint := secret == "" && n.SenderDomain == ""
		if hint && n.NotificationType != "SHARE_UNSHARED" {
			return ocmError(400, "Missing arguments")
		}
		rows, err := q.RemoteSharesByProvider(ctx, providerID)
		if err != nil {
			return err
		}
		found := false
		for _, r := range rows {
			if n.SenderDomain != "" && !ocm.SameServer(n.SenderDomain, r.RemoteUrl) {
				continue
			}
			plain, err := s.box.Open(r.SecretEnc, remoteSecretContext(r.UserID))
			if err != nil || hint && !s.withdrawn(ctx, r, string(plain)) || !hint && !theirs(r.RemoteUrl, string(plain)) {
				continue
			}
			found = true
			// What a share allows is asked of its server each time, so a
			// change of it needs nothing here.
			if n.NotificationType == "SHARE_UNSHARED" {
				if err := q.DeleteRemoteShare(ctx, r.ID); err != nil {
					return err
				}
				s.files.Invalidate(r.UserID)
			}
		}
		if !found {
			return errNoSuchShare
		}
		return nil
	case "REQUEST_RESHARE", "REQUEST_SHARE", "USER_REMOVED", "GROUP_REMOVED", "CONTACT_REMOVED":
		return ocmError(501, "Notification type not supported")
	}
	// Any other is taken and left at that, as the specification says.
	return nil
}

// RemoteShare is a share offered to someone here from another server.
type RemoteShare struct {
	ID        int64     `json:"id"`
	RemoteID  string    `json:"remoteId" doc:"The share's number on the server it comes from"`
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
		out[i] = RemoteShare{ID: r.ID, RemoteID: r.RemoteShareID, Name: r.Name, Owner: r.Owner, Sender: r.Sender, Server: r.RemoteUrl, Accepted: r.Accepted, CreatedAt: r.CreatedAt}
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

// AcceptFrom accepts for somebody the share that owner, of another server,
// made with them in a chat (internal/talk farfiles.go). One that is not
// there, or accepted already, is left at that.
func (s *Service) AcceptFrom(ctx context.Context, userID int64, owner, remoteID string) error {
	q := store.New(s.pool)
	rows, err := q.RemoteSharesByProvider(ctx, remoteID)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.UserID != userID || r.Accepted || !strings.EqualFold(r.Owner, owner) {
			continue
		}
		u, err := q.GetUser(ctx, userID)
		if err != nil {
			return err
		}
		return s.AnswerRemote(ctx, files.User{ID: u.ID, Username: u.Username, Guest: u.Kind == "guest"}, r.ID, true)
	}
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
	s.tellRemote(ctx, r, "SHARE_DECLINED")
	return nil
}

// tellRemote sends a notification about a share we received.
func (s *Service) tellRemote(ctx context.Context, r store.RemoteShare, kind string) {
	secret, err := s.box.Open(r.SecretEnc, remoteSecretContext(r.UserID))
	if err != nil {
		return
	}
	s.tellServer(ctx, r.RemoteUrl, kind, r.RemoteShareID, string(secret), "", func(ocm.Discovery) string { return r.ResourceType })
}

// remoteRoot is where a share of another server is read, and the
// Authorization to read it with.
func (s *Service) remoteRoot(ctx context.Context, r store.RemoteShare, secret string) (root, auth string) {
	root, auth = r.Uri, "Bearer "+secret
	if !strings.Contains(root, "://") {
		// Under the path the server names for such shares; it describes
		// nothing while it is away, and then the usual one is tried.
		doc, _ := s.ocm.Discover(ctx, r.RemoteUrl)
		root = strings.TrimRight(r.RemoteUrl, "/") + "/" + strings.Trim(doc.WebDAV(r.ResourceType), "/") + "/" + strings.TrimLeft(r.Uri, "/")
	}
	if r.Uri == "" { // the protocol's first version
		auth = "Basic " + base64.StdEncoding.EncodeToString([]byte(secret+":"))
	}
	return root, auth
}

// withdrawn says whether a share's own server no longer gives it. It
// answers 404 or 401 for one it does not know; OpenCloud answers 500.
func (s *Service) withdrawn(ctx context.Context, r store.RemoteShare, secret string) bool {
	root, auth := s.remoteRoot(ctx, r, secret)
	_, _, err := probeRoot(ctx, s.ocm.HTTP(), root, auth)
	return errors.Is(err, storage.ErrNotFound) || errors.Is(err, errNotGiven)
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
	root, auth := s.remoteRoot(ctx, r, string(secret))
	// A shared file is itself the WebDAV root: then a one-file backend.
	if _, isFile, err := probeRoot(ctx, s.ocm.HTTP(), root, auth); err != nil {
		return nil, err
	} else if isFile {
		return &remoteFile{url: root, auth: auth, client: s.ocm.HTTP()}, nil
	}
	return webdav.New(webdav.Config{URL: root, Authorization: auth,
		// The same guard as every federation request: no private addresses.
		Transport: s.ocm.HTTP().Transport})
}

// SealedColumns is the secret of shares received from other servers,
// sealed with the master key (internal/reseal).
var SealedColumns = []secretbox.Column{
	{Table: "remote_shares", Column: "secret_enc", Fields: []string{"user_id"}, Context: secretbox.ByID(remoteSecretContext)},
}
