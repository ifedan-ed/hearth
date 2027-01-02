package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-webauthn/webauthn/protocol"

	"hearth/internal/auth"
	"hearth/internal/auth/session"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/interviews"
	"hearth/internal/lookback"
	"hearth/internal/mailapp"
	"hearth/internal/office"
	"hearth/internal/orgpolicy"
	"hearth/internal/pim"
	"hearth/internal/tables"
	"hearth/internal/talk"
	"hearth/internal/theming"
	"hearth/internal/users"
)

// App is one entry of the top bar's app navigation.
type App struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
}

// Boot is the first screen's data: embedded in the page itself (no request
// before the first paint) and returned by every sign-in step, so the web
// app goes straight on without asking again.
type Boot struct {
	SignedIn bool `json:"signedIn"`
	// Pending lists the second factors to offer, between password and
	// second factor.
	Pending []string `json:"pending,omitempty"`
	// Setup: the sign-in is held at a two-factor policy's setup step
	// (docs/plans/organisations.md, O2): the ways to choose from.
	Setup *auth.SetupInfo `json:"setup,omitempty"`
	// TwoFactorDue: signed in inside a two-factor policy's grace period,
	// without a way set up yet; the web asks once to set one up.
	TwoFactorDue *session.Due `json:"twoFactorDue,omitempty"`
	// BackupCodes are shown once, in the answer to the setup step that
	// made them.
	BackupCodes []string `json:"backupCodes,omitempty"`
	// IdleMinutes: a browser's policy limit on time unused (O3): the page
	// warns a minute before and signs out at it. 0 or absent: none.
	IdleMinutes int `json:"idleMinutes,omitempty"`
	// AppLock: the same limit for the native app's session, which is not
	// signed out but locks and asks for the device's own unlock.
	AppLock int `json:"appLock,omitempty"`
	// E2EE: the person's encryption policy for the folders they make at
	// the top of their files (O4): "default" or "required"; absent for
	// none. The server refuses a plain one under "required" by itself.
	E2EE string `json:"e2ee,omitempty"`
	// Sharing: the person's sharing policy (O5), for what the share
	// dialog offers; the server judges every share and link by itself.
	Sharing *orgpolicy.Sharing `json:"sharing,omitempty"`
	// MayJoin: a guest who may turn their account into a member's, in
	// Settings, Account (internal/users member.go).
	MayJoin bool `json:"mayJoin,omitempty"`
	// CSRF goes back in X-CSRF-Token on every changing request.
	CSRF string      `json:"csrf,omitempty"`
	User *users.User `json:"user,omitempty"`
	Apps []App       `json:"apps"`
	// Off are the web modules of the apps switched off on this server
	// (internal/appswitch), the parts that are no app of their own too;
	// absent when every app is on. Signed in only.
	Off    []string `json:"off,omitempty"`
	Unread int64    `json:"unread"`
	// MailUnread is unread inbox mail over every mailbox, as last counted
	// (no mail server is asked for it); Mail is the mail screen's own
	// starting data, on /mail pages only.
	MailUnread int64             `json:"mailUnread"`
	Mail       *mailapp.MailBoot `json:"mail,omitempty"`
	// Confirmed: the password was confirmed recently enough for security
	// changes without asking again.
	Confirmed bool `json:"confirmed"`
	// Quota is how much of their space a signed-in person uses.
	Quota *files.Quota `json:"quota,omitempty"`
	// Public is set on a public link's page (/s/<token>): what the link
	// shows, whoever opens it.
	Public *PublicBoot `json:"public,omitempty"`
	// ELink is an end-to-end link's page (/e/<token>): its facts only;
	// the key is in the address's fragment (elinks.go).
	ELink *ELinkBoot `json:"elink,omitempty"`
	// Theming is what the page looks like: the instance's theming with the
	// person's own on top (internal/theming). Always set.
	Theming *theming.Effective `json:"theming,omitempty"`
	// Office is what opens in Office for this person (internal/office).
	Office *office.Capabilities `json:"office,omitempty"`
	// PDF is what the PDF engine offers (internal/pdfengine); absent when
	// it is not set up, and PDFs then open in the plain viewer.
	PDF *PDFBoot `json:"pdf,omitempty"`
	// Copilot: the Copilot is available to this person (set up, on, and
	// not a guest). It is the header's panel, not an app in Apps.
	Copilot      bool `json:"copilot"`
	TalkMeetings bool `json:"talkMeetings,omitempty"`
	// TalkRecording: Talk's calls can be recorded (CALLS_RECORDINGS_DIR).
	TalkRecording bool `json:"talkRecording,omitempty"`
	// CallServers: where the calls of the person's chats with other servers
	// are carried. This page's policy lets it reach them (allowCalls); one
	// that came since is reached once the page is loaded again.
	CallServers []string `json:"callServers,omitempty"`
	PlugNmeet   bool     `json:"plugNmeet,omitempty"`
	// Immich offers the picker. Sending also needs asset.upload on the key.
	Immich     bool `json:"immich,omitempty"`
	ImmichSend bool `json:"immichSend,omitempty"`
	// SavedPages: the person connected their page archive (Settings, Saved
	// pages): Files then has it.
	SavedPages bool `json:"savedPages,omitempty"`
	// Pictures says the picture engine is set up (internal/pictures):
	// thumbnails of every picture kind, the editor, batch actions and
	// the SVG tools. Without it pictures show as the browser can.
	Pictures bool `json:"pictures,omitempty"`
	// Timeline: Files offers a folder's Timeline view (the photo index is
	// on, and the person is not a guest).
	Timeline bool `json:"timeline,omitempty"`
	// Documents: .typ and Markdown files export to PDF on the server
	// (Typst is set up). The browser's preview of .typ files needs none.
	Documents bool `json:"documents,omitempty"`
	// Home is Home's first screen, on its page (/) only: the person's
	// Customize choice and their layout's data, so the page draws without
	// asking for either. It is never in an API answer: the page carries
	// it apart, after its head (HomeFor), and the web app puts it here.
	Home *HomeBoot `json:"home,omitempty"`
	// Token is the phone app's session token, in the answer to a sign-in
	// step the app made (X-Hearth-Client: app) and nowhere else. The app
	// sends it back as "Authorization: Bearer <token>"; browsers get a
	// cookie instead and never see their token.
	Token string `json:"token,omitempty"`
	// SSO is the organisation's identity provider (internal/sso): signed
	// out, its button on the sign-in page; signed in through it, the
	// name to confirm with before security changes.
	SSO *SSOBoot `json:"sso,omitempty"`
	// Ways is what the signed-out page offers beside the password
	// (selfservice.go); on that page only.
	Ways *WaysBoot `json:"ways,omitempty"`
	// Kerberos: signed in with a Kerberos ticket, so the confirmation
	// before security changes offers a fresh ticket (kerberos.go).
	Kerberos bool `json:"kerberos,omitempty"`
	// Known is the phone app's known-device token, in the same answers
	// only (internal/auth known.go): the app keeps it and sends it in
	// X-Hearth-Known when it signs in again. Browsers get a cookie.
	Known string `json:"known,omitempty"`
	// LookBack, when set, says this Hearth is a copy of an earlier night
	// (docs/look-back.md): the banner on every page, and nothing changes.
	LookBack *lookback.Copy `json:"lookBack,omitempty"`
}

// SSOBoot names the organisation's identity provider.
type SSOBoot struct {
	Name string `json:"name"`
}

// PDFBoot is what the PDF tools can do on this server: OCR needs the
// models, timestamps (and with them long-term validation) an authority.
type PDFBoot struct {
	OCR        bool `json:"ocr"`
	Timestamps bool `json:"timestamps"`
	// Convert: office files can be turned into PDFs now (through the
	// office engine the admins chose, internal/office convert.go).
	Convert bool `json:"convert"`
	// Codes: signers can be sent email codes (mail is set up).
	Codes bool `json:"codes"`
}

// apps are the apps a person has: the ones the header's row and the app
// menu may show. Their order and grouping are the web app's (its module
// registry and the person's own order, theming.Apps); this list says only
// which. What lives inside another app is not listed: Signing and the
// Library open inside PDF and Files, and Office from Files. The Copilot
// is both: the header's panel beside every app (Boot.Copilot) and an app
// of its own whose screen holds the chats (Maintainer, 2026-11-26), listed
// when it is available to the person.
//
// Spaces is a team feature, not a default app (docs/spaces.md): it is listed
// only for people in a team with a space, or given a space.
//
// An app that is switched off on this server (Administration, Apps) is
// nobody's.
func (s *Server) apps(ctx context.Context, u *users.User) []App {
	off := s.switches.All(ctx)
	return slices.DeleteFunc(s.appsOf(ctx, u), func(a App) bool { return slices.Contains(off, a.ID) })
}

func (s *Server) appsOf(ctx context.Context, u *users.User) []App {
	out := []App{{ID: "home", Name: "Dashboard", Path: "/"}}
	if u.Kind != users.KindGuest {
		// Guests have no mailboxes here.
		out = append(out, App{ID: "mail", Name: "Mail", Path: "/mail"})
	}
	// Talk, when TALK is on: guests too (they can be in rooms).
	if s.talk != nil {
		out = append(out, App{ID: "talk", Name: "Talk", Path: "/talk"})
	}
	out = append(out,
		App{ID: "calendar", Name: "Calendar", Path: "/calendar"},
		App{ID: "contacts", Name: "Contacts", Path: "/contacts"},
		App{ID: "tasks", Name: "Tasks", Path: "/tasks"},
		App{ID: "files", Name: "Files", Path: "/files"},
	)
	// The Copilot after Files, where the web's registrations place it, so
	// the native apps' launcher, which shows this list as it comes, has it
	// among the first too.
	if s.copilotOn(ctx, u) {
		out = append(out, App{ID: "copilot", Name: "Copilot", Path: "/copilot"})
	}
	out = append(out,
		App{ID: "notes", Name: "Notes", Path: "/notes"},
		App{ID: "deck", Name: "Deck", Path: "/deck"},
		App{ID: "teams", Name: "Teams", Path: "/teams"},
	)
	// Appointments: members (a guest has no booking pages of their own).
	if s.appts != nil && u.Kind != users.KindGuest {
		out = append(out, App{ID: "appointments", Name: "Appointments", Path: "/appointments"})
	}
	// Meetings where the web's registrations place it: earlier, it pushed
	// the Copilot out of the launcher's first eight.
	out = append(out, App{ID: "meetings", Name: "Meetings", Path: "/meetings"})
	if s.spaces != nil {
		has, err := s.spaces.HasApp(ctx, u.ID)
		if err != nil {
			// The menu without Spaces, rather than no page; the space is
			// still reached from its team.
			s.log.ErrorContext(ctx, "spaces: app menu check failed", "err", err)
		}
		if has {
			out = append(out, App{ID: "spaces", Name: "Spaces", Path: "/spaces"})
		}
	}
	// Tables: members; a guest only once a table is shared with them.
	if s.tables != nil {
		on := u.Kind != users.KindGuest
		if !on {
			mine, err := s.tables.Mine(ctx, tables.Actor{ID: u.ID, Guest: true})
			if err != nil {
				s.log.ErrorContext(ctx, "tables: app menu check failed", "err", err)
			}
			on = len(mine) > 0
		}
		if on {
			out = append(out, App{ID: "tables", Name: "Tables", Path: "/tables"})
		}
	}
	// Forms: members (a guest answers forms, through their links, but
	// makes none).
	if s.forms != nil && u.Kind != users.KindGuest {
		out = append(out, App{ID: "forms", Name: "Forms", Path: "/forms"})
	}
	// The PDF tools, with Signing inside them, need the PDF engine.
	if s.pdf.Enabled() {
		out = append(out, App{ID: "pdf", Name: "PDF", Path: "/pdf"})
	}
	// References: members (a guest cites from a team's library inside the
	// editor, without an app of their own).
	if s.refs != nil && u.Kind != users.KindGuest {
		out = append(out, App{ID: "references", Name: "References", Path: "/references"})
	}
	// Passwords, when Vaultwarden is set up: members only, as its routes.
	if s.passwords != nil && u.Kind != users.KindGuest {
		out = append(out, App{ID: "passwords", Name: "Passwords", Path: "/passwords"})
	}
	// Photos: members (its index has none of a guest's files).
	if s.photos != nil && u.Kind != users.KindGuest {
		out = append(out, App{ID: "photos", Name: "Photos", Path: "/photos"})
	}
	return out
}

// copilotOn says whether the Copilot is available to a person: set up
// and on, and never for guests. A failed check is "not available" (and
// logged), rather than no page.
func (s *Server) copilotOn(ctx context.Context, u *users.User) bool {
	if s.copilot == nil || u.Kind == users.KindGuest {
		return false
	}
	on, err := s.copilot.Available(ctx)
	if err != nil {
		s.log.ErrorContext(ctx, "copilot: availability check failed", "err", err)
	}
	return err == nil && on
}

// BootFor is the first screen's data for a request (internal/web calls it
// for every page). Any trouble reading the session is a signed-out page,
// never an error page.
func (s *Server) BootFor(r *http.Request) Boot {
	b := s.bootFor(r)
	allowCalls(r.Context(), b.CallServers)
	b.LookBack = s.lookBack
	if !b.SignedIn && b.Public == nil && b.ELink == nil && s.sso != nil {
		// The provider's button, from the settings each process keeps
		// for a few seconds: no statement on a signed-out page.
		if n := s.sso.Name(r.Context()); n != "" {
			b.SSO = &SSOBoot{Name: n}
		}
	}
	if !b.SignedIn && b.Public == nil && b.ELink == nil {
		b.Ways = s.waysBoot(r.Context())
	}
	if b.Theming == nil {
		// Signed out, or a link's page: the instance's theming.
		b.Theming = s.themingFor(r.Context(), 0)
	}
	return b
}

// themingFor is a person's theming (0: the instance's alone). A failure
// to read it draws the default theme rather than no page.
func (s *Server) themingFor(ctx context.Context, userID int64) *theming.Effective {
	if s.theming == nil {
		return nil
	}
	e, err := s.theming.Effective(ctx, userID)
	if err != nil {
		s.log.ErrorContext(ctx, "theming failed", "err", err)
		return nil
	}
	return &e
}

// linkBoot is the first screen's data of a link's page (an end-to-end
// link's, a Talk meeting's, an interview day's, a public link's); ok is
// false for every other page.
func (s *Server) linkBoot(r *http.Request) (Boot, bool) {
	if token, ok := strings.CutPrefix(r.URL.Path, ELinkPagePrefix); ok && s.elinks != nil {
		// An end-to-end link's page: its facts, nobody's session.
		return Boot{Apps: []App{}, ELink: s.ELinkBootFor(r, strings.Trim(token, "/"))}, true
	}
	if token, ok := pim.MeetingPageToken(r.URL.Path); ok && s.talk != nil {
		// A Talk meeting's page (talk_meetings.go): the public pages' own
		// small app, for everyone with the link, signed in here or not;
		// a signed-in visitor's CSRF token so they join as themselves.
		b := Boot{Apps: []App{}, Public: &PublicBoot{Token: strings.Trim(token, "/"), Meeting: true}}
		if c, err := r.Cookie(s.cookieName); err == nil {
			if sess, err := s.auth.Sessions().GetBrowser(r.Context(), c.Value); err == nil && sess != nil {
				b.CSRF = sess.CSRF
				b.Public.Meetings = sess.State == session.Full && !slices.Contains(s.switches.All(r.Context()), "meetings")
			}
		}
		return b, true
	}
	if r.URL.Path == talk.RecorderPage && s.talk != nil && s.talk.RecorderOn() {
		// The recorder's page of a call: it brings a token of its own.
		return Boot{Apps: []App{}, Public: &PublicBoot{Recorder: true}}, true
	}
	if token, ok := interviews.PageToken(r.URL.Path); ok && s.interviews != nil {
		// An interview day's page: whoever holds the link, never as the
		// account this browser is signed in with, whose CSRF token its
		// requests carry all the same, as the browser sends the cookie.
		b := Boot{Apps: []App{}, Public: &PublicBoot{Token: token, Interview: true}}
		if c, err := r.Cookie(s.cookieName); err == nil {
			if sess, err := s.auth.Sessions().GetBrowser(r.Context(), c.Value); err == nil && sess != nil {
				b.CSRF = sess.CSRF
			}
		}
		return b, true
	}
	if token, ok := strings.CutPrefix(r.URL.Path, "/s/"); ok && s.shares != nil {
		// A link's page: the link's data, and a signed-in visitor's CSRF
		// token so their changing requests (an upload) pass.
		token = strings.Trim(token, "/")
		b := Boot{Apps: []App{}, Public: s.publicBoot(r, token)}
		if c, err := r.Cookie(s.cookieName); err == nil {
			if sess, err := s.auth.Sessions().GetBrowser(r.Context(), c.Value); err == nil && sess != nil {
				b.CSRF = sess.CSRF
				b.Public.Notes = s.notesReach(r.Context(), sess, token)
			}
		}
		return b, true
	}
	return Boot{}, false
}

func (s *Server) bootFor(r *http.Request) Boot {
	// A copy for looking back opens no links: every page is the app or its
	// sign-in.
	if s.lookBack == nil {
		if b, ok := s.linkBoot(r); ok {
			return b
		}
	}
	c, err := r.Cookie(s.cookieName)
	if err != nil {
		return Boot{Apps: []App{}}
	}
	sess, err := s.auth.Sessions().GetBrowser(r.Context(), c.Value)
	if err != nil || sess == nil {
		return Boot{Apps: []App{}}
	}
	b, err := s.boot(r.Context(), sess)
	if err != nil {
		s.log.ErrorContext(r.Context(), "first screen data failed", "err", err)
		return Boot{Apps: []App{}}
	}
	// The mail screen's own data rides along on its pages only: on any
	// other page it would cost a mail server round trip for nothing.
	if b.SignedIn && s.mail != nil && !slices.Contains(b.Off, "mail") && b.User.Kind != users.KindGuest && (r.URL.Path == "/mail" || strings.HasPrefix(r.URL.Path, "/mail/")) {
		if mb, err := s.mail.Boot(r.Context(), mailUser(b.User.ID, b.User.Username, b.User.Email, b.User.DisplayName, b.User.Kind)); err == nil {
			b.Mail = &mb
		} else {
			s.log.WarnContext(r.Context(), "mail first screen failed", "err", err)
		}
	}
	return b
}

// boot builds Boot for a session.
func (s *Server) boot(ctx context.Context, sess *session.Session) (Boot, error) {
	b, err := s.bootOf(ctx, sess)
	b.LookBack = s.lookBack
	return b, err
}

func (s *Server) bootOf(ctx context.Context, sess *session.Session) (Boot, error) {
	if sess.State == session.Pending {
		methods, err := s.auth.PendingMethods(ctx, sess)
		if err != nil {
			return Boot{Apps: []App{}}, nil
		}
		return Boot{Pending: methods, CSRF: sess.CSRF, Apps: []App{}}, nil
	}
	if sess.State == session.Setup {
		info, err := s.auth.Setup(ctx, sess)
		if err != nil {
			return Boot{Apps: []App{}}, nil
		}
		return Boot{Setup: &info, CSRF: sess.CSRF, Apps: []App{}}, nil
	}
	u, err := s.users.Get(ctx, sess.UserID)
	if err != nil {
		if _, ok := fault.As(err); ok {
			return Boot{Apps: []App{}}, nil
		}
		return Boot{}, err
	}
	if u.Disabled {
		return Boot{Apps: []App{}}, nil
	}
	unread, err := s.notes.Unread(ctx, u.ID, s.hiddenKinds(ctx, sess)...)
	if err != nil {
		return Boot{}, err
	}
	apps := s.apps(ctx, &u)
	if sess.Limits.CopilotOff {
		// The organisation's AI policy (O8): no Copilot in the launcher
		// or beside the screens; its routes refuse it by themselves.
		apps = slices.DeleteFunc(apps, func(a App) bool { return a.ID == "copilot" })
	}
	// The Copilot's panel is there exactly when its app is: one check.
	b := Boot{SignedIn: true, CSRF: sess.CSRF, User: &u, Apps: apps, Unread: unread, Confirmed: s.auth.Confirmed(sess),
		Theming: s.themingFor(ctx, u.ID), Copilot: appListed(apps, "copilot")}
	b.Off = s.switches.Modules(ctx)
	off := func(id string) bool { return slices.Contains(b.Off, id) }
	s.meetingOptions(ctx, &b, &u)
	if sess.Due != nil && !u.TwoFactor {
		b.TwoFactorDue = sess.Due
	}
	if s.sso != nil && sess.ViaSSO() {
		if n := s.sso.Name(ctx); n != "" {
			b.SSO = &SSOBoot{Name: n}
		}
	}
	// Signed in with a ticket: security changes may be confirmed with a
	// fresh one (kerberos.go), while Kerberos is still on.
	b.Kerberos = s.kerberos != nil && !sess.App && sess.ViaKerberos() && s.kerberos.Offered(ctx).On
	b.E2EE, b.Sharing = sess.Limits.E2EE, sess.Limits.Sharing
	switch {
	case sess.App:
		b.AppLock = sess.IdleMinutes
	case sess.Parent == "":
		// A web view's session follows its app's, which locks instead.
		b.IdleMinutes = sess.IdleMinutes
	}
	if s.mail != nil && u.Kind != users.KindGuest && !off("mail") {
		_, b.MailUnread = s.mail.Unread(ctx, u.ID)
	}
	// What opens in Office, so Files and the app menu offer it with no
	// request of their own (also in the sign-in answer, which is a Boot).
	if b.Office = s.officeBoot(ctx, u.ID); b.Office != nil && off("office") {
		b.Office = &office.Capabilities{Extensions: []string{}, Edit: []string{}, Format: b.Office.Format}
	}
	if s.pdf.Enabled() && !off("pdf") {
		b.PDF = &PDFBoot{OCR: s.pdftools.OCRReady(), Timestamps: s.pdf.TSA() != "", Convert: s.pdftools.Converts(ctx) && !off("office"), Codes: s.signing != nil && s.signing.CodesOn()}
	}
	if b.MayJoin, err = s.users.MayJoin(ctx, u); err != nil {
		return Boot{}, err
	}
	b.Pictures = s.pictures.Enabled()
	b.Timeline = s.photos != nil && u.Kind != users.KindGuest && !off("photos")
	if s.immich != nil && u.Kind != users.KindGuest {
		b.Immich, b.ImmichSend = s.immich.Capabilities(ctx, u.ID)
	}
	b.SavedPages = s.savedPages != nil && u.Kind != users.KindGuest && s.savedPages.Connected(ctx, u.ID)
	b.Documents = s.documents.Enabled()
	if s.files != nil {
		if q, err := s.files.QuotaOf(ctx, files.User{ID: u.ID, Username: u.Username, Guest: u.Kind == "guest"}); err == nil {
			b.Quota = &q
		}
	}
	return b, nil
}

// signinOutput is every sign-in step's answer: the new cookies and Boot.
// Strings, not http.Cookies, so the app's answer can carry none (Huma
// sends each element as its own header and none for an empty list).
type signinOutput struct {
	SetCookie []string `header:"Set-Cookie"`
	Body      Boot
}

// signedIn answers a sign-in step: a browser gets its session as a cookie
// (and, once fully signed in, its known-device cookie), the app gets both
// tokens in the body and no cookie, so its HTTP stack never keeps a second
// credential that would then need CSRF protection.
func (s *Server) signedIn(ctx context.Context, res auth.Result) (*signinOutput, error) {
	b, err := s.boot(ctx, res.Session)
	if err != nil {
		return nil, err
	}
	if res.Session.App {
		b.Token, b.Known = res.Token, res.Known
		return &signinOutput{Body: b}, nil
	}
	c := s.sessionCookie(res.Token)
	out := &signinOutput{SetCookie: []string{c.String()}, Body: b}
	if res.Known != "" {
		k := s.knownCookie(res.Known)
		out.SetCookie = append(out.SetCookie, k.String())
	}
	return out, nil
}

type signinInput struct {
	Body struct {
		Login    string `json:"login" maxLength:"254" doc:"Username or email"`
		Password string `json:"password" maxLength:"1024"`
	}
}

// guestCodeInput asks for a guest's code; guestVerifyInput sends it.
type guestCodeInput struct {
	Body struct {
		Address string `json:"address" maxLength:"254" doc:"The guest's email address"`
	}
}

type guestVerifyInput struct {
	Body struct {
		Address string `json:"address" maxLength:"254"`
		Code    string `json:"code" maxLength:"16"`
		State   string `json:"state,omitempty" maxLength:"64" doc:"The start's state, when completing from the mailed link on the device that asked"`
	}
}

type guestCodeOutput struct {
	Body struct {
		State string `json:"state" doc:"This sign-in's state: the mailed link carries it, so the device that asked knows the link is its own"`
	}
}

type codeInput struct {
	Body struct {
		Code string `json:"code" maxLength:"32"`
	}
}

// rawInput takes a WebAuthn answer as the browser sent it, a JSON object
// whose checking is the WebAuthn library's (raw gives it the bytes).
type rawInput struct {
	Body map[string]any
}

type passkeySigninFinish struct {
	ID   string `query:"id" maxLength:"64"`
	Body map[string]any
}

// raw is a WebAuthn answer as bytes again for the library's parser.
func raw(body map[string]any) []byte {
	b, _ := json.Marshal(body)
	return b
}

type optionsOutput struct {
	Body any
}

type passkeySigninBegin struct {
	Body struct {
		ID      string                        `json:"id"`
		Options *protocol.CredentialAssertion `json:"options"`
	}
}

// passkeyConfirmBegin is the prompt for confirming with a passkey;
// Options is absent when the person has none (the password is asked).
type passkeyConfirmBegin struct {
	Body struct {
		Options *protocol.CredentialAssertion `json:"options,omitempty"`
	}
}

type passkeyConfirmFinish struct {
	Body map[string]any
}

type passwordInput struct {
	Body struct {
		Password string `json:"password" maxLength:"1024"`
	}
}

type empty struct{}

type bootOutput struct {
	Body Boot
}

// signoutOutput clears the cookie and may send the browser on to sign
// out at the organisation's provider too.
type signoutOutput struct {
	// Status is 204, or 200 with next.
	Status    int
	SetCookie http.Cookie `header:"Set-Cookie"`
	Body      *signoutNext
}

type signoutNext struct {
	Next string `json:"next"`
}

func (s *Server) registerAuth() {
	tags := []string{"Sign-in"}
	register(s, huma.Operation{OperationID: "signin", Method: http.MethodPost, Path: "/auth/signin", Tags: tags,
		Summary: "Sign in with username or email and password"}, Public,
		func(ctx context.Context, in *signinInput) (*signinOutput, error) {
			res, err := s.auth.Password(ctx, clientOf(ctx), in.Body.Login, in.Body.Password)
			countSignin("password", err)
			if err != nil {
				return nil, err
			}
			return s.signedIn(ctx, res)
		})

	register(s, huma.Operation{OperationID: "signin-guest-code", Method: http.MethodPost, Path: "/auth/signin/guest-code", Tags: tags,
		Summary: "A guest asks for a sign-in code by mail", Description: "Answers the same whether or not the address is a guest's. " +
			"The mail's link comes back where this began: /app/signin/code for the native app (X-Hearth-Client: app), /signin/code for a browser.",
		DefaultStatus: 200}, Public,
		func(ctx context.Context, in *guestCodeInput) (*guestCodeOutput, error) {
			state, err := s.auth.GuestCodeStart(ctx, clientOf(ctx), in.Body.Address)
			if err != nil {
				return nil, err
			}
			out := &guestCodeOutput{}
			out.Body.State = state
			return out, nil
		})

	register(s, huma.Operation{OperationID: "signin-guest-verify", Method: http.MethodPost, Path: "/auth/signin/guest-code/verify", Tags: tags,
		Summary: "A guest signs in with the code from their mail"}, Public,
		func(ctx context.Context, in *guestVerifyInput) (*signinOutput, error) {
			res, err := s.auth.GuestCodeFinish(ctx, clientOf(ctx), in.Body.Address, in.Body.Code, in.Body.State)
			countSignin("email_code", err)
			if err != nil {
				return nil, err
			}
			return s.signedIn(ctx, res)
		})

	register(s, huma.Operation{OperationID: "signin-totp", Method: http.MethodPost, Path: "/auth/signin/totp", Tags: tags,
		Summary: "Second factor: a code from an authenticator app"}, Pending,
		func(ctx context.Context, in *codeInput) (*signinOutput, error) {
			res, err := s.auth.TOTP(ctx, clientOf(ctx), pendingSession(ctx), in.Body.Code)
			countSignin("totp", err)
			if err != nil {
				return nil, err
			}
			return s.signedIn(ctx, res)
		})

	register(s, huma.Operation{OperationID: "signin-backup-code", Method: http.MethodPost, Path: "/auth/signin/backup-code", Tags: tags,
		Summary: "Second factor: a backup code"}, Pending,
		func(ctx context.Context, in *codeInput) (*signinOutput, error) {
			res, err := s.auth.BackupCode(ctx, clientOf(ctx), pendingSession(ctx), in.Body.Code)
			countSignin("backup_code", err)
			if err != nil {
				return nil, err
			}
			return s.signedIn(ctx, res)
		})

	register(s, huma.Operation{OperationID: "signin-passkey-begin", Method: http.MethodPost, Path: "/auth/signin/passkey/begin", Tags: tags,
		Summary: "Second factor: start the passkey prompt"}, Pending,
		func(ctx context.Context, _ *empty) (*optionsOutput, error) {
			opts, err := s.auth.BeginPasskeySecondFactor(ctx, pendingSession(ctx))
			if err != nil {
				return nil, err
			}
			return &optionsOutput{Body: opts}, nil
		})

	register(s, huma.Operation{OperationID: "signin-passkey-finish", Method: http.MethodPost, Path: "/auth/signin/passkey/finish", Tags: tags,
		Summary: "Second factor: the passkey's answer"}, Pending,
		func(ctx context.Context, in *rawInput) (*signinOutput, error) {
			res, err := s.auth.FinishPasskeySecondFactor(ctx, clientOf(ctx), pendingSession(ctx), raw(in.Body))
			countSignin("passkey_2fa", err)
			if err != nil {
				return nil, err
			}
			return s.signedIn(ctx, res)
		})

	register(s, huma.Operation{OperationID: "passkey-begin", Method: http.MethodPost, Path: "/auth/passkey/begin", Tags: tags,
		Summary: "Sign in with a passkey alone: start the prompt"}, Public,
		func(ctx context.Context, _ *empty) (*passkeySigninBegin, error) {
			id, opts, err := s.auth.BeginPasskeySignin(ctx, clientOf(ctx))
			if err != nil {
				return nil, err
			}
			out := &passkeySigninBegin{}
			out.Body.ID, out.Body.Options = id, opts
			return out, nil
		})

	register(s, huma.Operation{OperationID: "passkey-finish", Method: http.MethodPost, Path: "/auth/passkey/finish", Tags: tags,
		Summary: "Sign in with a passkey alone: the passkey's answer"}, Public,
		func(ctx context.Context, in *passkeySigninFinish) (*signinOutput, error) {
			res, err := s.auth.FinishPasskeySignin(ctx, clientOf(ctx), in.ID, raw(in.Body))
			countSignin("passkey", err)
			if err != nil {
				return nil, err
			}
			return s.signedIn(ctx, res)
		})

	register(s, huma.Operation{OperationID: "signout", Method: http.MethodPost, Path: "/auth/signout", Tags: tags,
		Summary:     "Sign out this browser (or, with a Bearer token, this app)",
		Description: "next, when set, is where the browser goes to sign out at the organisation's identity provider too."}, Public,
		func(ctx context.Context, _ *empty) (*signoutOutput, error) {
			out := &signoutOutput{Status: http.StatusNoContent, SetCookie: s.sessionCookie("")}
			if sess := cookieSession(ctx); sess != nil {
				if err := s.auth.SignOut(ctx, sess); err != nil {
					return nil, err
				}
				// The phone or browser stops getting this account's
				// notifications at once.
				if err := s.push.ForgetSession(ctx, sess.ID); err != nil {
					return nil, err
				}
				// Last: the provider may take its time to answer.
				if s.sso != nil {
					if next := s.sso.SignOutTo(ctx, sess); next != "" {
						out.Status, out.Body = http.StatusOK, &signoutNext{Next: next}
					}
				}
			}
			return out, nil
		})

	register(s, huma.Operation{OperationID: "confirm-password", Method: http.MethodPost, Path: "/auth/confirm", Tags: tags,
		Summary: "Confirm the password before security changes"}, Browser,
		func(ctx context.Context, in *passwordInput) (*bootOutput, error) {
			p := principal(ctx)
			if err := s.auth.ConfirmPassword(ctx, clientOf(ctx), p.Session, in.Body.Password); err != nil {
				return nil, err
			}
			b, err := s.boot(ctx, p.Session)
			return &bootOutput{Body: b}, err
		})

	register(s, huma.Operation{OperationID: "confirm-passkey-begin", Method: http.MethodPost, Path: "/auth/confirm/passkey/begin", Tags: tags,
		Summary: "Confirm it is you with one of your passkeys: start the prompt"}, Browser,
		func(ctx context.Context, _ *empty) (*passkeyConfirmBegin, error) {
			opts, ok, err := s.auth.BeginPasskeyConfirm(ctx, principal(ctx).Session)
			out := &passkeyConfirmBegin{}
			if ok {
				out.Body.Options = opts
			}
			return out, err
		})

	register(s, huma.Operation{OperationID: "confirm-passkey-finish", Method: http.MethodPost, Path: "/auth/confirm/passkey/finish", Tags: tags,
		Summary: "Confirm it is you with one of your passkeys: the passkey's answer"}, Browser,
		func(ctx context.Context, in *passkeyConfirmFinish) (*bootOutput, error) {
			p := principal(ctx)
			if err := s.auth.FinishPasskeyConfirm(ctx, clientOf(ctx), p.Session, raw(in.Body)); err != nil {
				return nil, err
			}
			b, err := s.boot(ctx, p.Session)
			return &bootOutput{Body: b}, err
		})

	register(s, huma.Operation{OperationID: "me", Method: http.MethodGet, Path: "/auth/me", Tags: tags,
		Summary: "Who is signed in (the first screen's data again)"}, Device,
		func(ctx context.Context, _ *empty) (*bootOutput, error) {
			p := principal(ctx)
			if p.Session == nil {
				u, err := s.users.Get(ctx, p.User.ID)
				if err != nil {
					return nil, err
				}
				b := Boot{SignedIn: true, User: &u, Apps: s.apps(ctx, &u), Theming: s.themingFor(ctx, u.ID)}
				s.meetingOptions(ctx, &b, &u)
				return &bootOutput{Body: b}, nil
			}
			b, err := s.boot(ctx, p.Session)
			return &bootOutput{Body: b}, err
		})
}

func (s *Server) meetingOptions(ctx context.Context, b *Boot, u *users.User) {
	if s.talk != nil && u.Kind != users.KindGuest {
		b.TalkMeetings = s.talk.CallsOn()
		b.TalkRecording = s.talk.RecorderOn()
		b.PlugNmeet = s.talk.PlugNmeetConnectionID() != ""
		var err error
		if b.CallServers, err = s.talk.CallServers(ctx, u.ID); err != nil {
			s.log.WarnContext(ctx, "where other servers carry their calls is not known", "err", err)
		}
	}
}

func countSignin(method string, err error) {
	result := "ok"
	if err != nil {
		result = "refused"
	}
	signins.WithLabelValues(method, result).Inc()
}

// appListed reports whether a person's app list has an app.
func appListed(apps []App, id string) bool {
	for _, a := range apps {
		if a.ID == id {
			return true
		}
	}
	return false
}
