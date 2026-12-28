package httpapi

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"hearth/internal/auth"
	"hearth/internal/auth/session"
	"hearth/internal/copilot"
	"hearth/internal/db/store"
	"hearth/internal/deck"
	"hearth/internal/fault"
	"hearth/internal/lookback"
	"hearth/internal/office"
	"hearth/internal/references"
	"hearth/internal/reqctx"
	"hearth/internal/talk"
)

// Access is who may call an operation. Every operation is registered with
// one (register in api.go), and accessMiddleware checks it before any
// handler runs: the one place access is decided, never by hand per
// handler. An operation registered without one is refused outright.
type Access struct {
	// name shows in the OpenAPI document as x-access.
	name string
	// level: public, pending (between password and second factor), user or
	// admin.
	level level
	// browser: only a browser session, not an app password (security
	// settings, admin: a device's password must not change the account).
	browser bool
	// cookieOnly requires the browser's own cookie even on routes that
	// would otherwise accept an app's Bearer session.
	cookieOnly bool
	// deniedLocation is a fixed local destination for a browser returning
	// from a provider after its session ended. Never render an error page
	// at a URL containing a provider's authorisation code.
	deniedLocation string
	// members: not guests.
	members bool
	// guests: only guests.
	guests bool
	// fresh: the password was confirmed recently (CONFIRM_MINUTES).
	fresh bool
	// deck: the right needed on the Deck board the path names (through a
	// board, stack, card, label, comment or attachment id); 0 for every
	// other operation. deckDeleted lets the path name something in the
	// trash (restoring it).
	deck        deck.Need
	deckDeleted bool
	// refs: the right needed in the reference library the path names
	// (through a library, record, collection, note or linked file id); 0
	// for every other operation.
	refs references.Need
	// photo: the {id} in the path is a photo the person may see
	// (photos.Visible; a hidden one also needs fresh), put in the context
	// for the handler (photoNode).
	photo bool
	// syncScope: a sync token may open this operation too (the event
	// stream); every other operation outside the sync API refuses one
	// (syncaccess.go).
	syncScope bool
	// syncDesktopRelease: a sync token may open this operation too, read
	// only, when the path's {platform} is a desktop platform or its
	// {path} lies in a desktop platform's folder (desktopRelease): the
	// desktop app's sync service, which holds no session, updates the
	// app through it.
	syncDesktopRelease bool
	// hello and register refine the sync levels (syncaccess.go).
	hello, register bool
	// talkRoom: the {room} in the path is a Talk room the person is a
	// member of (talk.Authorize); their role is put in the context
	// (talkRole).
	talkRoom bool
	// app: only the native app's own session (a Bearer token from a
	// sign-in marked X-Hearth-Client: app); a browser's cookie and an app
	// password are refused (the web view's ticket).
	app bool
	// ticketDoor: the web view's ticket exchange (nativeapps.go), a
	// top-level form post from the app's web view: its own cross-site
	// rule and no CSRF token, because the ticket is the secret
	// (ticketDoorAccess).
	ticketDoor bool
	// providerPost: a SAML identity provider's message, posted by the
	// person's browser from the provider's own page (the ACS, single
	// logout): cross-site by nature, so the origin rule does not apply,
	// no cookie is read or trusted, and any Authorization is refused. What it carries is checked by
	// its signature alone (internal/saml).
	providerPost bool
	// copilot: the path names something of the Copilot's (copilot.OwnChat
	// {id}, OwnFolder {folder}, OwnAttachment {attachment}) that must be
	// the person's own (copilotAccess); "" for every other operation.
	copilot string
}

type level int

const (
	levelPublic level = iota + 1
	levelPending
	// levelSetup: a sign-in held at a two-factor policy's setup step
	// (session.Setup; docs/plans/organisations.md, O2).
	levelSetup
	levelUser
	levelAdmin
	// levelWOPI: an office engine's server, acting for one person on one
	// file with the access token Hearth issued (internal/office).
	levelWOPI
	// levelEngine: an office engine's server presenting the engine key
	// (the assistant's gateway).
	levelEngine
	// levelSignLink: whoever holds a signer's link (internal/signing),
	// signed in or not.
	levelSignLink
	// levelSyncOpen and levelSync: the sync API's own rules
	// (syncaccess.go): no cookies, a version header, the device.
	levelSyncOpen
	levelSync
	// levelMailConsoleGate: the mail console's gate cookie, for the
	// reverse proxy's forward_auth (mailconsole.go).
	levelMailConsoleGate
	// levelPlugNmeet: only the provider's signed raw request, never a
	// browser's session. Its body digest is verified in Notify.
	levelPlugNmeet
)

// The access levels operations use.
var (
	// Public: anyone, signed in or not (sign-in itself, the error relay).
	Public = Access{name: "public", level: levelPublic}
	// Pending: a browser between password and second factor.
	Pending = Access{name: "pending", level: levelPending}
	// Setup: a browser or the app held at the two-factor setup step; it
	// opens setting up a way and nothing else.
	Setup = Access{name: "setup", level: levelSetup}
	// Device: signed in by any means, a browser or an app password.
	Device = Access{name: "device", level: levelUser}
	// Browser: a signed-in browser, guests included.
	Browser = Access{name: "browser", level: levelUser, browser: true}
	// BrowserOrSync: Browser, or a sync device's token (the event stream,
	// which then carries only the files events and pings).
	BrowserOrSync = Access{name: "browser-or-sync", level: levelUser, browser: true, syncScope: true}
	// DeviceOrDesktopSync: Device, or a sync device's token for the
	// desktop platforms' release manifest and files only (the in-app
	// updater of the desktop app; syncDesktopRelease).
	DeviceOrDesktopSync = Access{name: "device-or-desktop-sync", level: levelUser, syncDesktopRelease: true}
	// Member: a signed-in browser, not a guest.
	Member = Access{name: "member", level: levelUser, browser: true, members: true}
	// Guest: a signed-in guest's browser (or the app), and no member's: a
	// guest becoming a member.
	Guest = Access{name: "guest", level: levelUser, browser: true, guests: true}
	// Fresh: a signed-in browser whose password was confirmed recently.
	Fresh = Access{name: "fresh", level: levelUser, browser: true, fresh: true}
	// Admin: an admin's browser (reading admin screens).
	Admin = Access{name: "admin", level: levelAdmin, browser: true, members: true}
	// AdminFresh: an admin's browser with a recent confirmation (changes).
	AdminFresh = Access{name: "admin-fresh", level: levelAdmin, browser: true, members: true, fresh: true}
	// WOPI: an office engine with a valid access token for the file in the
	// path, from an allowed address, with a good proof signature, for a
	// person who may still open the file (office.Authorize).
	WOPI = Access{name: "wopi", level: levelWOPI}
	// Engine: an office engine's server with the engine key.
	Engine = Access{name: "engine", level: levelEngine}
	// MemberDevice: signed in by any means (the phone app too), not a
	// guest.
	MemberDevice = Access{name: "member-device", level: levelUser, members: true}
	// PhotoID: MemberDevice, and the {id} is a photo in the person's
	// timeline that Files still lets them see (photos.go).
	PhotoID = Access{name: "photo", level: levelUser, members: true, photo: true}
	// MemberFresh: a member's browser with a recent confirmation
	// (connecting a sync device; hidden photos: PhotoFresh).
	MemberFresh = Access{name: "member-fresh", level: levelUser, browser: true, members: true, fresh: true}
	PhotoFresh  = MemberFresh
	// AppSession: the native app signed in with its Bearer session, not a
	// browser and not an app password.
	AppSession = Access{name: "app-session", level: levelUser, app: true}
	// WebTicketDoor: whoever holds a web view's ticket (the exchange).
	WebTicketDoor = Access{name: "web-ticket", level: levelPublic, ticketDoor: true}
	// ProviderPost: a SAML provider's signed message posted from its page
	// (providerPost).
	ProviderPost = Access{name: "provider-post", level: levelPublic, providerPost: true}
	// SignLink: the holder of a signer's link (the {token} in the path),
	// checked by signing.SignerByLink; an unknown link is not found.
	SignLink = Access{name: "sign-link", level: levelSignLink}
)

// The Copilot's levels: a member's browser, and the chat, folder or
// attachment the path names is their own (copilotAccess). A chat shared
// by link is read through its token (copilot-shared), never by id.
var (
	CopilotChat       = Access{name: "copilot-chat", level: levelUser, browser: true, members: true, copilot: copilot.OwnChat}
	CopilotFolder     = Access{name: "copilot-folder", level: levelUser, browser: true, members: true, copilot: copilot.OwnFolder}
	CopilotAttachment = Access{name: "copilot-attachment", level: levelUser, browser: true, members: true, copilot: copilot.OwnAttachment}
)

// Deck's levels: a signed-in browser, guests included (a board can be
// shared with a guest), with a right on the board the path names, checked
// by deck.Authorize before the handler runs (deckAccess below).
var (
	DeckRead    = Access{name: "deck-read", level: levelUser, browser: true, deck: deck.NeedRead}
	DeckEdit    = Access{name: "deck-edit", level: levelUser, browser: true, deck: deck.NeedEdit}
	DeckShare   = Access{name: "deck-share", level: levelUser, browser: true, deck: deck.NeedShare}
	DeckManage  = Access{name: "deck-manage", level: levelUser, browser: true, deck: deck.NeedManage}
	DeckRestore = Access{name: "deck-restore", level: levelUser, browser: true, deck: deck.NeedManage, deckDeleted: true}
	// DeckRestoreCard: putting a card back needs edit, as deleting it did.
	DeckRestoreCard = Access{name: "deck-restore-card", level: levelUser, browser: true, deck: deck.NeedEdit, deckDeleted: true}
	// DeckCopy: reading the board, and a member (guests make no boards).
	DeckCopy = Access{name: "deck-copy", level: levelUser, browser: true, members: true, deck: deck.NeedRead}
)

// References' levels: a signed-in browser, guests included (a team's
// library is read by its guests), with a right in the library the path
// names, decided by references.Authorize before the handler runs
// (refAccess below).
var (
	RefRead   = Access{name: "references-read", level: levelUser, browser: true, refs: references.NeedRead}
	RefEdit   = Access{name: "references-edit", level: levelUser, browser: true, refs: references.NeedEdit}
	RefDelete = Access{name: "references-delete", level: levelUser, browser: true, refs: references.NeedDelete}
)

// TalkRoom: a signed-in browser or the phone app (guests included: they
// can be in rooms), and a member of the Talk room the path's {room} names
// (talkAccess); a non-member learns nothing (not found).
var TalkRoom = Access{name: "talk-room", level: levelUser, browser: true, talkRoom: true}

// TalkRoomMember: TalkRoom, and not a guest (adding people to a group).
var TalkRoomMember = Access{name: "talk-room-member", level: levelUser, browser: true, members: true, talkRoom: true}

// Principal is who a request acts as, once access is granted.
type Principal struct {
	User store.User
	// Session is the browser session; nil for an app password.
	Session *session.Session
	// AppPasswordID is the app password used; 0 for a browser.
	AppPasswordID int64
	// SyncDevice is the sync device the request speaks for: on the sync
	// API always, elsewhere only with a sync token (then Session is nil).
	SyncDevice *auth.SyncDevice
}

type principalKey struct{}

// withPrincipal is ctx acting as p; the request's log line names p's
// account by its id (reqctx).
func withPrincipal(ctx context.Context, p *Principal) context.Context {
	reqctx.SetUser(ctx, p.User.ID)
	return context.WithValue(ctx, principalKey{}, p)
}

// principal is the request's Principal; every operation above Public has
// one, set by accessMiddleware.
func principal(ctx context.Context) *Principal {
	p, _ := ctx.Value(principalKey{}).(*Principal)
	return p
}

// pendingKey holds the pending session for Pending operations.
type pendingKey struct{}

func pendingSession(ctx context.Context) *session.Session {
	s, _ := ctx.Value(pendingKey{}).(*session.Session)
	return s
}

// sessionKey holds whatever session the cookie named (any state), for
// operations that touch it (sign-out works from either state).
type sessionKey struct{}

func cookieSession(ctx context.Context) *session.Session {
	s, _ := ctx.Value(sessionKey{}).(*session.Session)
	return s
}

func unsafeMethod(m string) bool {
	return m != http.MethodGet && m != http.MethodHead && m != http.MethodOptions
}

// accessMiddleware resolves who is calling, refuses cross-site requests
// that change things, checks the operation's Access, and puts the result
// in the context. Its order matters: CSRF before access, so a forged
// request learns nothing.
func (s *Server) accessMiddleware(ctx huma.Context, next func(huma.Context)) {
	a, ok := ctx.Operation().Metadata["access"].(Access)
	if !ok {
		s.writeErr(ctx, fault.New(500, "no_access_rule", "This operation has no access rule"))
		return
	}
	if s.lookBack != nil {
		if err := lookBackAccess(ctx, a); err != nil {
			s.writeErr(ctx, err)
			return
		}
	}
	if a.ticketDoor {
		s.ticketDoorAccess(ctx, next)
		return
	}
	if a.providerPost {
		// A provider's page posts with no credentials of its own: a sync
		// token, an app's Bearer token or an app password here is a
		// client that took a wrong turn, refused as at every door it does
		// not open (TestSyncAccessMatrix). No session goes in the
		// context either: nothing here acts as whoever the browser's
		// cookie names; the SAML message's signature is the only proof.
		if ctx.Header("Authorization") != "" {
			s.writeErr(ctx, errSyncToken)
			return
		}
		next(ctx)
		return
	}
	// A changing request must come from Hearth's own pages. Browsers send
	// Origin on every such request; a request from another site is
	// refused whatever it carries. No Origin at all is a non-browser
	// client, which has no ambient cookie to abuse... unless it sends one,
	// and then the CSRF token below is still required.
	if unsafeMethod(ctx.Method()) {
		if o := ctx.Header("Origin"); o != "" && o != s.cfg.Origin() {
			s.writeErr(ctx, errCrossSite)
			return
		}
		if ctx.Header("Sec-Fetch-Site") == "cross-site" {
			s.writeErr(ctx, errCrossSite)
			return
		}
	}

	// The office engines carry no session: their requests are checked by
	// what they present alone.
	switch a.level {
	case levelWOPI:
		s.wopiAccess(ctx, next)
		return
	case levelSignLink:
		s.signLinkAccess(ctx, next)
		return
	case levelSyncOpen, levelSync:
		s.syncAccess(ctx, a, next)
		return
	case levelMailConsoleGate:
		s.mailConsoleGateAccess(ctx, next)
		return
	case levelEngine:
		presented, _ := strings.CutPrefix(ctx.Header("Authorization"), "Bearer ")
		if s.office == nil || !s.office.EngineKeyOK(presented) {
			s.writeErr(ctx, fault.Unauthorized)
			return
		}
		next(ctx)
		return
	}

	if token, ok := strings.CutPrefix(ctx.Header("Authorization"), "Bearer "); ok && auth.IsSyncToken(token) {
		// A sync device's token: only the sync API and what syncScope
		// or syncDesktopRelease allows; it never has a session or a CSRF
		// token.
		if !a.syncScope && !(a.syncDesktopRelease && !unsafeMethod(ctx.Method()) && desktopRelease(ctx)) {
			s.writeErr(ctx, errSyncToken)
			return
		}
		p, err := s.syncTokenPrincipal(ctx, token)
		if err != nil {
			s.writeErr(ctx, err)
			return
		}
		next(huma.WithContext(ctx, withPrincipal(ctx.Context(), p)))
		return
	}
	if a.level == levelPlugNmeet {
		// Keep the universal sync-token refusal above. A disabled
		// connector accepts no signature and reads no request body.
		if s.plugnmeet == nil || (ctx.Header("Authorization") == "" && ctx.Header("Hash-Token") == "") {
			s.writeErr(ctx, fault.Unauthorized)
			return
		}
		next(ctx)
		return
	}
	if a.cookieOnly && ctx.Header("Authorization") != "" {
		s.writeErr(ctx, fault.Forbidden)
		return
	}
	sess, bearer, err := s.requestSession(ctx)
	if err != nil {
		s.writeErr(ctx, err)
		return
	}
	// The CSRF token guards the cookie, which a browser sends by itself; a
	// Bearer token is only ever sent by the app's own code, so a page on
	// another site cannot make a request carry it.
	if sess != nil && !bearer && unsafeMethod(ctx.Method()) {
		// The session's own token, which a page on another site cannot read.
		if subtle.ConstantTimeCompare([]byte(ctx.Header("X-CSRF-Token")), []byte(sess.CSRF)) != 1 {
			s.writeErr(ctx, errCSRF)
			return
		}
	}
	reqCtx := context.WithValue(ctx.Context(), sessionKey{}, sess)

	switch a.level {
	case levelPublic:
		next(huma.WithContext(ctx, reqCtx))
		return
	case levelPending:
		if sess == nil || sess.State != session.Pending {
			s.writeErr(ctx, fault.New(401, "no_pending_signin", "Sign in again"))
			return
		}
		next(huma.WithContext(ctx, context.WithValue(reqCtx, pendingKey{}, sess)))
		return
	case levelSetup:
		if sess == nil || sess.State != session.Setup {
			s.writeErr(ctx, fault.New(401, "no_pending_signin", "Sign in again"))
			return
		}
		// The setup session stands where a pending one would
		// (pendingSession).
		next(huma.WithContext(ctx, context.WithValue(reqCtx, pendingKey{}, sess)))
		return
	}

	p, err := s.resolve(ctx, sess, a)
	if err != nil {
		s.writeErr(ctx, err)
		return
	}
	switch {
	case s.lookBack != nil && !p.User.IsAdmin:
		s.writeErr(ctx, lookback.ErrRefused)
		return
	case a.level == levelAdmin && !p.User.IsAdmin:
		s.writeErr(ctx, fault.Forbidden)
		return
	case a.members && p.User.Kind == "guest":
		s.writeErr(ctx, fault.Forbidden)
		return
	case a.guests && p.User.Kind != "guest":
		s.writeErr(ctx, fault.Forbidden)
		return
	case a.app && (p.Session == nil || !p.Session.App):
		s.writeErr(ctx, auth.ErrAppOnly)
		return
	case a.fresh && !s.auth.Confirmed(p.Session):
		s.writeErr(ctx, errConfirm)
		return
	}
	reqCtx = withPrincipal(reqCtx, p)
	if a.deck != 0 {
		g, err := s.deckAccess(ctx, p, a)
		if err != nil {
			s.writeErr(ctx, err)
			return
		}
		reqCtx = context.WithValue(reqCtx, deckKey{}, g)
	}
	if a.refs != 0 {
		g, err := s.refAccess(ctx, p, a)
		if err != nil {
			s.writeErr(ctx, err)
			return
		}
		reqCtx = context.WithValue(reqCtx, refKey{}, g)
	}
	if a.talkRoom {
		in, err := s.talkAccess(ctx, p)
		if err != nil {
			s.writeErr(ctx, err)
			return
		}
		reqCtx = context.WithValue(reqCtx, talkKey{}, in)
	}
	if a.photo {
		pctx, err := s.photoAccess(huma.WithContext(ctx, reqCtx), p)
		if err != nil {
			s.writeErr(ctx, err)
			return
		}
		reqCtx = pctx
	}
	if a.copilot != "" {
		if err := s.copilotAccess(ctx, p, a.copilot); err != nil {
			s.writeErr(ctx, err)
			return
		}
	}
	next(huma.WithContext(ctx, reqCtx))
}

// copilotParams are the path parameters that name the Copilot's things.
var copilotParams = map[string]string{copilot.OwnChat: "id", copilot.OwnFolder: "folder", copilot.OwnAttachment: "attachment"}

// copilotAccess decides a Copilot operation whose path names a chat, a
// folder or an attachment: it must be the person's own. Anything else
// (someone else's, or nothing) is not found, so nobody learns what
// exists.
func (s *Server) copilotAccess(ctx huma.Context, p *Principal, kind string) error {
	param, ok := copilotParams[kind]
	if !ok || s.copilot == nil {
		return fault.New(500, "no_copilot_target", "This operation names nothing of the Copilot's")
	}
	id, err := strconv.ParseInt(ctx.Param(param), 10, 64)
	if err != nil || id <= 0 {
		return fault.NotFound
	}
	own, err := s.copilot.Owns(ctx.Context(), p.User.ID, kind, id)
	if err != nil {
		return err
	}
	if !own {
		return fault.NotFound
	}
	return nil
}

// deckKey holds a Deck operation's deck.Grant.
type deckKey struct{}

// deckParams are the path parameters that name something on a board,
// the most specific first: an operation's path names one of them (and
// perhaps its board too, which the specific one must then belong to;
// the services check that a named sharing entry is the board's).
var deckParams = []struct {
	name string
	kind deck.Kind
}{
	{"attachment", deck.OnAttachment}, {"comment", deck.OnComment}, {"label", deck.OnLabel},
	{"card", deck.OnCard}, {"stack", deck.OnStack}, {"board", deck.OnBoard},
}

// deckAccess decides a Deck operation: the board its path names and the
// person's right there (deck.Authorize). Someone who may not read the
// board learns nothing (not found).
func (s *Server) deckAccess(ctx huma.Context, p *Principal, a Access) (deck.Grant, error) {
	if s.deck == nil {
		return deck.Grant{}, fault.NotFound
	}
	for _, dp := range deckParams {
		v := ctx.Param(dp.name)
		if v == "" {
			continue
		}
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			return deck.Grant{}, fault.NotFound
		}
		return s.deck.Authorize(ctx.Context(), p.User.ID, deck.Target{Kind: dp.kind, ID: id}, a.deck, a.deckDeleted)
	}
	return deck.Grant{}, fault.New(500, "no_deck_target", "This operation names no board")
}

// deckGrant is a Deck operation's grant; every operation registered with
// a Deck access level has one, set by deckAccess.
func deckGrant(ctx context.Context) deck.Grant {
	g, _ := ctx.Value(deckKey{}).(deck.Grant)
	return g
}

// talkKey holds a Talk room operation's talk.Membership.
type talkKey struct{}

// talkAccess decides a Talk room operation: the person is a member of the
// {room} in the path, and the operation is one for a room with people of
// other servers, if this is one.
func (s *Server) talkAccess(ctx huma.Context, p *Principal) (talk.Membership, error) {
	if s.talk == nil {
		return talk.Membership{}, fault.NotFound
	}
	id, err := strconv.ParseInt(ctx.Param("room"), 10, 64)
	if err != nil || id <= 0 {
		return talk.Membership{}, fault.NotFound
	}
	in, err := s.talk.Authorize(ctx.Context(), p.User.ID, id)
	if op := ctx.Operation().OperationID; err == nil && in.Far && !talkFar[op] && (in.Elsewhere || !talkFarOwn[op]) {
		err = talk.ErrOnlyHere
	}
	return in, err
}

// talkFar are the operations on a room that work when people of other
// servers are in it. All others are refused there (talk.ErrOnlyHere).
var talkFar = map[string]bool{
	"talk-room": true, "talk-messages": true, "talk-send": true, "talk-read": true, "talk-typing": true, "talk-unread": true,
	"talk-mute": true, "talk-expiry": true, "talk-favourite": true, "talk-hide": true, "talk-delete-chat": true, "talk-remove-messages": true, "talk-removed-messages": true,
	"talk-thread": true, "talk-thread-read": true, "talk-media-page": true, "talk-pins": true, "talk-calls": true, "talk-link-preview": true,
	"talk-schedule": true, "talk-scheduled": true, "talk-schedule-edit": true, "talk-schedule-now": true, "talk-schedule-delete": true,
	"talk-copilot-draft": true, "talk-copilot-ask": true, "talk-put-attachment": true, "talk-attachment": true, "talk-remove-member": true,
	"talk-call-start": true, "talk-call-join": true, "talk-call-key": true, "talk-call-decline": true, "talk-call-leave": true, "talk-call-end": true,
}

// talkFarOwn are those that work besides on the server the chat was
// started on: who is in a group and what it is called, taking away what was
// there before people of other servers were, banning, and moderating its
// calls, which that server carries.
var talkFarOwn = map[string]bool{
	"talk-about": true, "talk-put-picture": true, "talk-delete-picture": true, "talk-add-members": true, "talk-access": true, "talk-remove-guest": true,
	"talk-room-bots": true, "talk-room-delete-hook": true, "talk-room-remove-bot": true, "talk-unpin": true,
	"talk-call-moderation": true, "talk-call-moderate": true, "talk-bans": true, "talk-ban": true, "talk-unban": true,
}

// talkRole is the member's role in the room a TalkRoom operation names.
func talkRole(ctx context.Context) string {
	return talkIn(ctx).Role
}

// talkIn is what the person is in the room a TalkRoom operation names.
func talkIn(ctx context.Context) talk.Membership {
	a, _ := ctx.Value(talkKey{}).(talk.Membership)
	return a
}

// refKey holds a References operation's references.Grant.
type refKey struct{}

// refParams are the path parameters that name something in a library,
// the most specific first.
var refParams = []struct {
	name string
	kind references.Kind
}{
	{"note", references.OnNote}, {"file", references.OnFile}, {"item", references.OnItem},
	{"collection", references.OnCollection}, {"library", references.OnLibrary},
}

// refAccess decides a References operation: the library its path names
// and the person's right there. Someone with no standing learns nothing
// (not found).
func (s *Server) refAccess(ctx huma.Context, p *Principal, a Access) (references.Grant, error) {
	if s.refs == nil {
		return references.Grant{}, fault.NotFound
	}
	for _, rp := range refParams {
		v := ctx.Param(rp.name)
		if v == "" {
			continue
		}
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			return references.Grant{}, fault.NotFound
		}
		return s.refs.Authorize(ctx.Context(), refActor(p), references.Target{Kind: rp.kind, ID: id}, a.refs)
	}
	return references.Grant{}, fault.New(500, "no_references_target", "This operation names no library")
}

// refGrant is a References operation's grant, set by refAccess.
func refGrant(ctx context.Context) references.Grant {
	g, _ := ctx.Value(refKey{}).(references.Grant)
	return g
}

// requestSession finds the request's session: a browser's from its cookie,
// or the phone app's from "Authorization: Bearer <token>" (bearer is then
// true). Each kind is accepted only its own way (session.GetApp,
// GetBrowser). nil with no error: signed out.
func (s *Server) requestSession(ctx huma.Context) (*session.Session, bool, error) {
	if token, ok := strings.CutPrefix(ctx.Header("Authorization"), "Bearer "); ok {
		sess, err := s.auth.Sessions().GetApp(ctx.Context(), token)
		if sess == nil && err == nil {
			// A wiped device (O9) is told so, to delete its data.
			if wiped, werr := s.auth.Sessions().Wiped(ctx.Context(), token); werr == nil && wiped {
				return nil, true, auth.ErrDeviceWiped
			}
		}
		return sess, true, err
	}
	c, err := huma.ReadCookie(ctx, s.cookieName)
	if err != nil {
		return nil, false, nil
	}
	sess, err := s.auth.Sessions().GetBrowser(ctx.Context(), c.Value)
	return sess, false, err
}

var (
	errCrossSite = fault.New(403, "cross_site", "Request refused")
	errCSRF      = fault.New(403, "csrf", "Reload the page and try again")
	errConfirm   = fault.New(403, "confirm_required", "Confirm your password")
)

// resolve finds the signed-in account: a full browser session, or (where
// the operation allows devices) an app password sent as HTTP Basic.
func (s *Server) resolve(ctx huma.Context, sess *session.Session, a Access) (*Principal, error) {
	if sess != nil && sess.State == session.Full {
		// The account from memory (internal/users, cache.go), changes to
		// it heard by every instance within a notification's time; an
		// admin's operation reads it fresh, so admin rights taken away
		// stop the very next one on every instance.
		rowOf := s.users.Row
		if a.level == levelAdmin {
			rowOf = s.users.FreshRow
		}
		row, err := rowOf(ctx.Context(), sess.UserID)
		if err != nil {
			return nil, err
		}
		if row == nil || row.DisabledAt != nil {
			_ = s.auth.Sessions().Delete(ctx.Context(), sess)
			return nil, fault.Unauthorized
		}
		return &Principal{User: *row, Session: sess}, nil
	}
	if authz := ctx.Header("Authorization"); strings.HasPrefix(authz, "Basic ") {
		if a.browser {
			return nil, fault.New(403, "browser_only", "Not with an app password")
		}
		r, _ := humago.Unwrap(ctx)
		user, secret, ok := r.BasicAuth()
		if !ok {
			return nil, fault.Unauthorized
		}
		row, apID, err := s.auth.AppPasswordUser(ctx.Context(), clientOf(ctx.Context()), user, secret, auth.UseFiles)
		if err != nil {
			return nil, err
		}
		return &Principal{User: row, AppPasswordID: apID}, nil
	}
	return nil, fault.Unauthorized
}

// clientOf is the caller's address and browser, as middleware.go found
// them.
func clientOf(ctx context.Context) auth.Client {
	c, _ := ctx.Value(clientKey{}).(auth.Client)
	return c
}

type clientKey struct{}

// wopiKey holds a WOPI request's office.Access.
type wopiKey struct{}

// wopiAccess runs office.Authorize for a WOPI request and passes the
// result on in the context.
func (s *Server) wopiAccess(ctx huma.Context, next func(huma.Context)) {
	if s.office == nil {
		s.writeErr(ctx, office.ErrOff)
		return
	}
	id, err := strconv.ParseInt(ctx.Param("id"), 10, 64)
	if err != nil {
		s.writeErr(ctx, fault.Unauthorized)
		return
	}
	r, _ := humago.Unwrap(ctx)
	acc, err := s.office.Authorize(ctx.Context(), office.Request{
		FileID: id, Token: ctx.Query("access_token"), IP: clientOf(ctx.Context()).IP, RequestURI: r.RequestURI,
		Saving: savesOpen(ctx),
		Proof:  ctx.Header("X-WOPI-Proof"), ProofOld: ctx.Header("X-WOPI-ProofOld"), Stamp: ctx.Header("X-WOPI-TimeStamp"),
	})
	if err != nil {
		s.writeErr(ctx, err)
		return
	}
	next(huma.WithContext(ctx, context.WithValue(ctx.Context(), wopiKey{}, acc)))
}

// savesOpen: a WOPI request for a document already open (office.Request,
// Saving): PutFile, REFRESH_LOCK or UNLOCK.
func savesOpen(ctx huma.Context) bool {
	switch ctx.Operation().OperationID {
	case "wopi-put-file":
		return true
	case "wopi-file-op":
		op := ctx.Header("X-WOPI-Override")
		return op == "REFRESH_LOCK" || op == "UNLOCK"
	}
	return false
}

// wopiAccessOf is the request's office access; every WOPI operation has
// one, set by wopiAccess.
func wopiAccessOf(ctx context.Context) *office.Access {
	a, _ := ctx.Value(wopiKey{}).(*office.Access)
	return a
}
