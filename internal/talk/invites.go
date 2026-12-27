package talk

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/notifications"
	"hearth/internal/ocm"
)

// Invitations between servers, Open Cloud Mesh's invite flow: somebody
// makes an invitation and gives its link to a person of another server,
// however they like. The link opens a page here (/invite/server) that asks
// for that person's own server and sends them on to it, where they accept.
// Their server then tells this one (InviteAccepted), and each has the other
// in their contacts: found in Share with, and chatted with without asking.
// Some servers (OpenCloud, ownCloud Infinite Scale) take shares only from
// people met like this. Such a contact is of the same list as those met by
// a chat (far.go, talk_contacts).

// inviteFor is how long an invitation can be accepted.
const inviteFor = 30 * 24 * time.Hour

var (
	// ErrInviteGone: the invitation is not there, too old, or was accepted
	// by somebody else.
	ErrInviteGone = fault.New(http.StatusGone, "server_invite_gone", "This invitation can no longer be used")
	// ErrInviteUnread: what was typed is no invitation.
	ErrInviteUnread = fault.Invalid("server_invite", "This is not an invitation's link or code")
	// ErrInviteRefused: the other server does not deal with this one.
	ErrInviteRefused = fault.New(http.StatusConflict, "server_invite_refused", "The other server does not accept people of this server")
	// errNoInvites: the other server takes no invitations.
	errNoInvites = fault.New(http.StatusConflict, "server_no_invites", "That server has no page for invitations")
	// errInvite is what another server hears of an invitation that is not
	// good, whatever is wrong with it.
	errInvite = fault.New(http.StatusBadRequest, "ocm", "The invitation is not valid")
)

// Invitation is one a person made that nobody has accepted yet.
type Invitation struct {
	ID        int64     `json:"id"`
	Link      string    `json:"link" doc:"To send to the person invited"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// ServerContact is somebody of another server a person is in touch with.
type ServerContact struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
	Chat    bool   `json:"chat" doc:"They chat, so the contact stays with the chat"`
}

func (s *Service) invitation(r store.ServerInvite) Invitation {
	return Invitation{ID: r.ID, Link: s.d.Origin + "/invite/server?token=" + r.Token, ExpiresAt: r.ExpiresAt}
}

// Invite makes an invitation.
func (s *Service) Invite(ctx context.Context, user int64) (Invitation, error) {
	if err := s.canFar(ctx, user); err != nil {
		return Invitation{}, err
	}
	q := store.New(s.d.Pool)
	if err := q.DropOldServerInvites(ctx); err != nil {
		return Invitation{}, err
	}
	r, err := q.AddServerInvite(ctx, store.AddServerInviteParams{Token: rand.Text(), UserID: user, ExpiresAt: time.Now().Add(inviteFor)})
	return s.invitation(r), err
}

// Invitations are the person's that nobody has accepted yet.
func (s *Service) Invitations(ctx context.Context, user int64) ([]Invitation, error) {
	if err := s.canFar(ctx, user); err != nil {
		return nil, err
	}
	rows, err := store.New(s.d.Pool).OpenServerInvites(ctx, user)
	out := make([]Invitation, len(rows))
	for i, r := range rows {
		out[i] = s.invitation(r)
	}
	return out, err
}

// DropInvitation takes one back.
func (s *Service) DropInvitation(ctx context.Context, user, id int64) error {
	n, err := store.New(s.d.Pool).DeleteServerInvite(ctx, store.DeleteServerInviteParams{ID: id, UserID: user})
	if err == nil && n == 0 {
		return fault.NotFound
	}
	return err
}

// ServerContacts are the people of other servers the person is in touch
// with, by name or address, and how many there are.
func (s *Service) ServerContacts(ctx context.Context, user int64, words string, limit, offset int32) ([]ServerContact, int64, error) {
	if err := s.canFar(ctx, user); err != nil {
		return nil, 0, err
	}
	rows, err := store.New(s.d.Pool).ServerContacts(ctx, store.ServerContactsParams{UserID: user, Q: strings.TrimSpace(words), Lim: limit, Off: offset})
	out, total := make([]ServerContact, len(rows)), int64(0)
	for i, r := range rows {
		address := addressIn(r.Username)
		out[i], total = ServerContact{ID: r.ID, Name: displayName(r.DisplayName, address), Address: address, Chat: r.State == "accepted"}, r.Total
	}
	return out, total, err
}

// DropServerContact takes somebody the person has no chat with out of
// their contacts.
func (s *Service) DropServerContact(ctx context.Context, user, far int64) error {
	n, err := store.New(s.d.Pool).DropKnownContact(ctx, store.DropKnownContactParams{UserID: user, FarID: far})
	if err == nil && n == 0 {
		return fault.NotFound
	}
	return err
}

// OpenInvitation is what an invitation's link shows to whoever opens it.
type OpenInvitation struct {
	Name string `json:"name" doc:"Who invites"`
	Code string `json:"code" doc:"The invitation as text, for a server without a page for them"`
}

// goodInvite is an invitation that is still good, by its token.
func (s *Service) goodInvite(ctx context.Context, token string) (store.ServerInviteRow, error) {
	r, err := store.New(s.d.Pool).ServerInvite(ctx, token)
	if db.NotFound(err) || err == nil && s.canFar(ctx, r.UserID) != nil {
		return r, ErrInviteGone
	}
	return r, err
}

// OpenInvite reads an invitation for its page.
func (s *Service) OpenInvite(ctx context.Context, token string) (OpenInvitation, error) {
	r, err := s.goodInvite(ctx, token)
	if err == nil && r.AcceptedBy != nil {
		err = ErrInviteGone
	}
	if err != nil {
		return OpenInvitation{}, err
	}
	return OpenInvitation{Name: displayName(r.DisplayName, r.Username),
		Code: base64.RawURLEncoding.EncodeToString([]byte(token + "@" + s.d.Servers.Host()))}, nil
}

// InviteDialog is the page on the invited person's own server where they
// accept the invitation. They name that server, or their address on it.
func (s *Service) InviteDialog(ctx context.Context, token, server string) (string, error) {
	if _, err := s.OpenInvite(ctx, token); err != nil {
		return "", err
	}
	server = strings.TrimSpace(server)
	id, err := ocm.ParseCloudID("x@" + server[strings.LastIndexByte(server, '@')+1:])
	if err != nil {
		return "", fault.Invalid("address", "Write the server's address: cloud.example.org")
	}
	doc, err := s.d.Servers.Discover(ctx, id.BaseURL())
	if err != nil {
		return "", ErrAway
	}
	base, err := url.Parse(id.BaseURL())
	if err != nil {
		return "", err
	}
	page, err := base.Parse(doc.InviteAcceptDialog)
	if err != nil || doc.InviteAcceptDialog == "" || !s.d.Servers.Reachable(page.String()) {
		return "", errNoInvites
	}
	v := page.Query()
	v.Set("token", token)
	v.Set("providerDomain", s.d.Servers.Host())
	page.RawQuery = v.Encode()
	return page.String(), nil
}

// inviteAccepted is what the server of the person invited says to the
// inviting one, at /invite-accepted, and inviteAnswer what it answers. The
// userID with the server's name behind it is the person's address.
type inviteAccepted struct {
	RecipientProvider string `json:"recipientProvider"`
	Token             string `json:"token"`
	inviteAnswer
}

type inviteAnswer struct {
	UserID string `json:"userID"`
	Email  string `json:"email"`
	Name   string `json:"name"`
}

// InviteAccepted hears that somebody of another server accepted an
// invitation made here, and answers with who made it.
func (s *Service) InviteAccepted(ctx context.Context, from ocm.Request) (any, error) {
	if s.d.Servers == nil || !s.d.Servers.Enabled() {
		return nil, ErrFarOff
	}
	var in inviteAccepted
	if err := json.Unmarshal(from.Body, &in); err != nil || in.UserID == "" {
		return nil, errInvite
	}
	id, err := ocm.ParseCloudID(in.UserID + "@" + in.RecipientProvider)
	if err != nil || ocm.SameServer(id.Server, s.d.Servers.Host()) {
		return nil, errInvite
	}
	r, err := s.goodInvite(ctx, in.Token)
	if errors.Is(err, ErrInviteGone) {
		return nil, errInvite
	}
	if err != nil {
		return nil, err
	}
	if _, err := s.d.Servers.Proven(ctx, from, id.BaseURL()); err != nil {
		return nil, err
	}
	far, err := s.farPerson(ctx, id, "", "")
	if err != nil {
		return nil, err
	}
	q := store.New(s.d.Pool)
	n, err := q.TakeServerInvite(ctx, store.TakeServerInviteParams{FarID: &far.ID, ID: r.ID})
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, fault.New(http.StatusConflict, "ocm", "The invitation was accepted already")
	}
	if err := s.meet(ctx, r.UserID, far.ID, in.Name); err != nil {
		return nil, err
	}
	if s.d.Notify != nil && r.AcceptedBy == nil {
		announce, err := s.d.Notify.Notify(ctx, nil, r.UserID, notifications.KindShare,
			displayName(in.Name, in.UserID)+" of "+serverName(id.Server)+" accepted your invitation", "/settings/servers")
		if err != nil {
			return nil, err
		}
		announce()
	}
	return inviteAnswer{UserID: r.Username, Email: r.Email, Name: displayName(r.DisplayName, r.Username)}, nil
}

// AcceptInvite accepts for somebody here the invitation of a person of
// another server: its link, or its code. It gives that person.
func (s *Service) AcceptInvite(ctx context.Context, user int64, invitation string) (ServerContact, error) {
	var none ServerContact
	if err := s.canFar(ctx, user); err != nil {
		return none, err
	}
	token, provider, err := readInvitation(invitation)
	if err != nil {
		return none, err
	}
	if ocm.SameServer(provider.Server, s.d.Servers.Host()) {
		return none, ErrHere
	}
	u, err := store.New(s.d.Pool).GetUser(ctx, user)
	if err != nil {
		return none, err
	}
	in := inviteAccepted{RecipientProvider: s.d.Servers.Host(), Token: token}
	in.UserID, in.Name = u.Username, displayName(u.DisplayName, u.Username)
	if u.Email != nil {
		in.Email = *u.Email
	}
	status, data, err := s.d.Servers.Post(ctx, provider.BaseURL(), "/invite-accepted", in)
	if err != nil {
		return none, ErrAway
	}
	switch {
	case status == http.StatusBadRequest, status == http.StatusNotFound, status == http.StatusConflict, status == http.StatusGone:
		return none, ErrInviteGone
	case status >= 500:
		return none, ErrAway
	case status >= 300:
		s.d.Log.WarnContext(ctx, "an invitation accepted was refused", "status", status)
		return none, ErrInviteRefused
	}
	var a inviteAnswer
	if err := json.Unmarshal(data, &a); err != nil || a.UserID == "" {
		return none, ErrAway
	}
	id, err := ocm.ParseCloudID(a.UserID + "@" + provider.Server)
	if err != nil {
		return none, ErrAway
	}
	far, err := s.farPerson(ctx, id, "", "")
	if err != nil {
		return none, err
	}
	if err := s.meet(ctx, user, far.ID, a.Name); err != nil {
		return none, err
	}
	address := addressIn(farName(id))
	return ServerContact{ID: far.ID, Name: displayName(a.Name, address), Address: address}, nil
}

// readInvitation takes an invitation apart: a link (its token, and the
// server it is of), or the code, which is token@server, plain or in base64.
func readInvitation(text string) (token string, provider ocm.CloudID, err error) {
	text = strings.TrimSpace(text)
	if u, uerr := url.Parse(text); uerr == nil && u.Host != "" {
		text = u.Query().Get("token") + "@" + u.Scheme + "://" + u.Host
	} else if !strings.Contains(text, "@") {
		text = strings.NewReplacer("+", "-", "/", "_").Replace(strings.TrimRight(text, "="))
		raw, derr := base64.RawURLEncoding.DecodeString(text)
		if derr != nil {
			return "", provider, ErrInviteUnread
		}
		text = string(raw)
	}
	id, perr := ocm.ParseCloudID(text)
	if perr != nil {
		return "", provider, ErrInviteUnread
	}
	return id.User, ocm.CloudID{Server: serverName(id.Server)}, nil
}

// meet puts somebody of another server in a person's contacts, after an
// invitation. A chat that waits for the person's answer, or was declined,
// is accepted with it, where Talk is on (Hub).
func (s *Service) meet(ctx context.Context, user, far int64, name string) error {
	q := store.New(s.d.Pool)
	if name != "" {
		if err := q.TalkNameFarPerson(ctx, store.TalkNameFarPersonParams{ID: far, DisplayName: name}); err != nil {
			return err
		}
	}
	if _, err := q.TalkAddContact(ctx, store.TalkAddContactParams{UserID: user, FarID: far, State: "known"}); err != nil {
		return err
	}
	c, err := q.TalkContact(ctx, store.TalkContactParams{UserID: user, FarID: far})
	if err == nil && s.d.Hub != nil && (c.State == "waiting" || c.State == "declined") {
		_, err = s.joinFar(ctx, user, far)
	}
	return err
}
