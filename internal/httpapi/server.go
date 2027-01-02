// Package httpapi is Hearth's HTTP API: typed handlers on Huma, so the
// OpenAPI document (GET /api/v1/openapi.json, `hearth openapi`) is
// generated from the code and the web app's types from it.
//
// Every operation is registered through register, which records its Access
// rule; one middleware checks it before any handler runs (access.go).
// Handlers only translate between HTTP and the services (internal/auth,
// users, teams, notifications), which hold the rules.
package httpapi

import (
	"context"
	"hearth/internal/appreleases"
	"hearth/internal/appreports"
	"hearth/internal/appswitch"
	"hearth/internal/comments"
	"hearth/internal/interviews"
	"hearth/internal/mail"
	"hearth/internal/moderation"
	"hearth/internal/orgpolicy"
	"hearth/internal/signinways"
	"hearth/internal/sso"
	"hearth/internal/starterfolders"
	"hearth/internal/sysinfo"
	"log/slog"
	"net/http"
	"reflect"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/appointments"
	"hearth/internal/archives"
	"hearth/internal/auth"
	"hearth/internal/backup"
	"hearth/internal/backup/personal"
	"hearth/internal/bigbluebutton"
	"hearth/internal/changes"
	"hearth/internal/conferenceauth"
	"hearth/internal/config"
	"hearth/internal/copilot"
	"hearth/internal/db/store"
	"hearth/internal/deck"
	"hearth/internal/dict"
	"hearth/internal/dictate"
	"hearth/internal/digest"
	"hearth/internal/docpdf"
	"hearth/internal/elinks"
	"hearth/internal/events"
	"hearth/internal/files"
	"hearth/internal/forms"
	"hearth/internal/immichlive"
	"hearth/internal/index"
	"hearth/internal/index/filesrc"
	"hearth/internal/jitsi"
	"hearth/internal/jobs"
	"hearth/internal/kerbsignin"
	"hearth/internal/linkupload"
	"hearth/internal/lookback"
	"hearth/internal/mailadmin"
	"hearth/internal/mailapp"
	"hearth/internal/mailconsole"
	"hearth/internal/mailprov"
	"hearth/internal/meetings"
	"hearth/internal/meetingsettings"
	"hearth/internal/mounts"
	"hearth/internal/notes"
	"hearth/internal/notifications"
	"hearth/internal/ocm"
	"hearth/internal/office"
	"hearth/internal/passwords"
	"hearth/internal/pdfengine"
	"hearth/internal/pdfneeds"
	"hearth/internal/pdfops"
	"hearth/internal/photos"
	"hearth/internal/pictures"
	"hearth/internal/pim"
	"hearth/internal/plugnmeet"
	"hearth/internal/proofing"
	"hearth/internal/publink"
	"hearth/internal/push"
	"hearth/internal/readaudit"
	"hearth/internal/reader"
	"hearth/internal/references"
	"hearth/internal/savedpages"
	"hearth/internal/scan"
	"hearth/internal/scim"
	"hearth/internal/shares"
	"hearth/internal/signals"
	"hearth/internal/signerclient"
	"hearth/internal/signing"
	"hearth/internal/spaces"
	"hearth/internal/tables"
	"hearth/internal/talk"
	"hearth/internal/talkbots"
	"hearth/internal/teams"
	"hearth/internal/theming"
	"hearth/internal/translate"
	"hearth/internal/typstbib"
	"hearth/internal/typstlive"
	"hearth/internal/typstpkg"
	"hearth/internal/users"
	"hearth/internal/versiondiff"
	"hearth/internal/watermark"
)

// Prefix is where the API lives; everything else is the web app.
const Prefix = "/api/v1"

// Server is the API.
type Server struct {
	// scanner is the virus scanner's watch; nil when files are not
	// scanned.
	scanner *scan.Watch
	cfg     *config.Config
	pool    *pgxpool.Pool
	api     huma.API
	auth    *auth.Service
	users   *users.Service
	// policies: Administration, Security (docs/plans/organisations.md).
	policies *orgpolicy.Service
	teams    *teams.Service
	theming  *theming.Service
	dictate  *dictate.Service
	reader   *reader.Service
	office   *office.Service
	proofing *proofing.Client
	dict     *dict.Service
	lt       *translate.Client
	copilot  *copilot.Service
	digest   *digest.Service
	// system is Administration, System; mailer Hearth's own outgoing
	// mail (nil: off), for Administration, Mail server.
	system   *sysinfo.Service
	mailer   *mail.Mailer
	backup   *backup.Service
	personal *personal.Service
	// profileSigner signs the contacts and calendars profile (nil: no
	// signer; the profile is served unsigned).
	profileSigner *signerclient.Client
	// passwords is nil when Vaultwarden is not set up.
	passwords *passwords.Service
	// talk is Hearth's chat; nil with TALK off. talkbots is its bots
	// (nil with Talk).
	talk     *talk.Service
	invites  *talk.Service
	talkbots *talkbots.Service
	// plugnmeet receives signed notifications only when configured.
	plugnmeet *plugnmeet.Service
	// conferences exchanges delegated grants only when configured.
	conferences *conferenceauth.Service
	// bigbluebutton is the configured server (nil: none), for
	// Administration, Meetings' status and test.
	bigbluebutton *bigbluebutton.Service
	// jitsi is the configured Jitsi Meet server (nil: none).
	jitsi *jitsi.Service
	// meetingTests spaces Administration, Meetings' connection tests.
	meetingTests meetingTests
	// savedMeetings is what admins saved there; bootedAt is when this
	// server read them (and the rest of its settings).
	savedMeetings *meetingsettings.Service
	// switches says which apps are off (nil: none).
	switches *appswitch.Service
	bootedAt time.Time
	// photos is nil when PHOTOS=off.
	photos *photos.Service
	immich *immichlive.Service
	// savedPages is people's own page archives (savedpages.go).
	savedPages *savedpages.Service
	// content is the content index; contentFiles its files source (a
	// person's folders kept out).
	content      *index.Service
	signals      *signals.Service
	reads        *readaudit.Service
	scim         *scim.Service
	contentFiles *filesrc.Source
	pdf          *pdfengine.Engine
	// marks draws the organisation's watermarks (internal/watermark;
	// nil: none can be drawn, and a file a policy marks is refused).
	marks    *watermark.Service
	signing  *signing.Service
	pdftools *pdfops.Service
	pictures *pictures.Service
	pdfneeds *pdfneeds.Service
	// documents makes PDFs of .typ and Markdown files (internal/docpdf).
	documents *docpdf.Service
	// compare compares a version of a file with the current one.
	compare *versiondiff.Comparer
	// typstbib keeps Typst documents' bibliographies from References.
	typstbib *typstbib.Service
	// typstpkg is the mirror of Typst Universe (nil: packages off).
	typstpkg *typstpkg.Service
	// typstlive is co-editing of .typ files.
	typstlive *typstlive.Service
	// sso is the organisation's identity provider's sign-in.
	sso *sso.Service
	// ways are the admins' sign-in settings (selfservice.go).
	ways *signinways.Service
	// kerberos is Kerberos sign-in (kerberos.go).
	kerberos *kerbsignin.Service
	// mailprov makes new members' Hearth Mail mailboxes.
	mailprov *mailprov.Service
	// mailadmin administers Hearth Mail (domains, mailboxes, groups, lists).
	mailadmin *mailadmin.Service
	files     *files.Service
	mounts    *mounts.Service
	jobs      *jobs.Runner
	shares    *shares.Service
	ocm       *ocm.Service
	elinks    *elinks.Service
	pim       *pim.Service
	mail      *mailapp.Service
	spaces    *spaces.Service
	mod       *moderation.Service
	tables    *tables.Service
	forms     *forms.Service
	archives  *archives.Service
	links     *linkupload.Service
	starter   *starterfolders.Service
	// notebook is Notes (internal/notes); notes is the notifications.
	notebook   *notes.Service
	notes      *notifications.Service
	deck       *deck.Service
	appts      *appointments.Service
	interviews *interviews.Service
	meetings   *meetings.Service
	refs       *references.Service
	push       *push.Service
	hub        *events.Hub
	errors     ClientErrorSink
	log        *slog.Logger
	cookieName string
	// feed is the sync feed's reading half (internal/changes).
	feed *changes.Feed
	// draining says SIGTERM came (the sync API then answers 503
	// draining); nil: never.
	draining func() bool
	// releases is Hearth's own native app builds (appreleases.go);
	// installTokens signs iOS's install links (nil without a master key,
	// as in Spec).
	releases      *appreleases.Store
	installTokens *appreleases.Tokens
	installLimit  *publink.Limiter
	// appReports is the native apps' problem reports (nativeapps.go).
	appReports *appreports.Service
	// mailConsole is Hearth Mail's admin console through Hearth
	// (mailconsole.go); nil when MAIL_CONSOLE_* is not set.
	mailConsole *mailconsole.Service
	// lookBack, when set, says this Hearth is a copy of an earlier night,
	// only to read (lookback.go).
	lookBack *lookback.Copy
	// instanceID is read once (syncaccess.go).
	instanceMu sync.Mutex
	instanceID string
}

// ClientErrorSink forwards the web app's error reports (internal/observe).
type ClientErrorSink interface {
	Report(ctx context.Context, r ClientError)
}

// Deps is what the API is built on.
type Deps struct {
	// Apps says which apps are switched off (internal/appswitch; nil:
	// none, as in Spec).
	Apps   *appswitch.Service
	Config *config.Config
	Pool   *pgxpool.Pool
	Auth   *auth.Service
	Users  *users.Service
	// Policies: the organisation's security policies (internal/orgpolicy).
	Policies *orgpolicy.Service
	// SSO: sign-in through the organisation's identity provider
	// (internal/sso); nil in tests that make none.
	SSO *sso.Service
	// SigninWays are the admins' sign-in settings (internal/signinways).
	SigninWays *signinways.Service
	// Kerberos is Kerberos sign-in (internal/kerbsignin).
	Kerberos *kerbsignin.Service
	// MailProv makes new members' Hearth Mail mailboxes (internal/mailprov).
	MailProv *mailprov.Service
	// MailAdmin administers Hearth Mail (internal/mailadmin).
	MailAdmin *mailadmin.Service
	Teams     *teams.Service
	Theming   *theming.Service
	Dictate   *dictate.Service
	Reader    *reader.Service
	Office    *office.Service
	// Proofing is the LanguageTool client (nil: not set up).
	Proofing *proofing.Client
	// ProfileSigner is the profile signer's client (nil: not set up).
	ProfileSigner *signerclient.Client
	// Dict is Look up's dictionaries; Translate its LibreTranslate
	// client (nil: phrases are not translated).
	Dict      *dict.Service
	Translate *translate.Client
	PDF       *pdfengine.Engine
	// Watermarks draws the sharing policy's watermarks (nil in tests
	// that need none).
	Watermarks *watermark.Service
	Signing    *signing.Service
	PDFTools   *pdfops.Service
	Pictures   *pictures.Service
	PDFNeeds   *pdfneeds.Service
	Documents  *docpdf.Service
	// Compare compares a file's versions (internal/versiondiff).
	Compare       *versiondiff.Comparer
	TypstPackages *typstpkg.Service
	TypstLive     *typstlive.Service
	Copilot       *copilot.Service
	Digest        *digest.Service
	// System is Administration, System (internal/sysinfo).
	System *sysinfo.Service
	// Mailer is Hearth's outgoing mail (nil: MAIL_* not set).
	Mailer         *mail.Mailer
	Backup         *backup.Service
	PersonalBackup *personal.Service
	Passwords      *passwords.Service
	Talk           *talk.Service
	Invites        *talk.Service
	TalkBots       *talkbots.Service
	PlugNmeet      *plugnmeet.Service
	Conferences    *conferenceauth.Service
	// BigBlueButton is the configured BigBlueButton server (nil: none),
	// for Administration, Meetings; Talk's meetings reach it through Talk.
	BigBlueButton *bigbluebutton.Service
	// Jitsi is the configured Jitsi Meet server (nil: none), for
	// Administration, Meetings; Talk's meetings reach it through Talk.
	Jitsi *jitsi.Service
	// MeetingSettings is what admins saved in Administration, Meetings.
	MeetingSettings *meetingsettings.Service
	// InstallLimit counts what is asked of each app link (applink.go).
	InstallLimit *publink.Limiter
	Photos       *photos.Service
	// Immich is people's own Immich, live in Photos; nil with Photos off.
	Immich *immichlive.Service
	// SavedPages is people's own page archives (internal/savedpages).
	SavedPages *savedpages.Service
	Content    *index.Service
	Signals    *signals.Service
	ReadAudit  *readaudit.Service
	// AppReports: the native apps' problem reports (internal/appreports).
	AppReports   *appreports.Service
	SCIM         *scim.Service
	ContentFiles *filesrc.Source
	Files        *files.Service
	Mounts       *mounts.Service
	Jobs         *jobs.Runner
	Shares       *shares.Service
	OCM          *ocm.Service
	// ELinks: end-to-end public links (nil: none).
	ELinks *elinks.Service
	PIM    *pim.Service
	Mail   *mailapp.Service
	Spaces *spaces.Service
	// Moderation is comment moderation's settings (Administration,
	// Comments); Spaces does the checking.
	Moderation *moderation.Service
	Tables     *tables.Service
	// Forms is forms whose answers are tables' rows (internal/forms).
	Forms *forms.Service
	// Archives is Files' compressing and extracting.
	Archives *archives.Service
	Links    *linkupload.Service
	// StarterFolders is the folders for new accounts (nil: off, tests).
	StarterFolders *starterfolders.Service
	Notes          *notes.Service
	Notifications  *notifications.Service
	Deck           *deck.Service
	// Appointments is booking pages and date polls (nil: off, tests).
	Appointments *appointments.Service
	// Interviews is Meetings' interview days.
	Interviews *interviews.Service
	References *references.Service
	Push       *push.Service
	Hub        *events.Hub
	// ScanWatch is the virus scanner's watch (nil: files not scanned).
	ScanWatch    *scan.Watch
	ClientErrors ClientErrorSink
	Log          *slog.Logger
	// Feed is the sync feed (nil in Spec: the document needs no service).
	Feed *changes.Feed
	// Draining reports a graceful stop in progress (internal/app).
	Draining func() bool
	// MailConsole: Hearth Mail's admin console through Hearth (nil: off).
	MailConsole *mailconsole.Service
	// LookBack: this is a copy for looking back (nil: an ordinary Hearth).
	LookBack *lookback.Copy
}

// Mux is what the API puts its routes on: net/http's ServeMux when
// serving, and a ServeMux that also notes each pattern in
// TestEveryRouteDocumented, which holds every route under Prefix to the
// OpenAPI document.
type Mux interface {
	HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request))
	ServeHTTP(http.ResponseWriter, *http.Request)
}

// New builds the API on mux.
func New(mux Mux, d Deps) *Server {
	s := &Server{cfg: d.Config, pool: d.Pool, auth: d.Auth, users: d.Users, policies: d.Policies, sso: d.SSO, ways: d.SigninWays, kerberos: d.Kerberos, mailprov: d.MailProv, mailadmin: d.MailAdmin, teams: d.Teams, theming: d.Theming, dictate: d.Dictate, reader: d.Reader, office: d.Office, proofing: d.Proofing, profileSigner: d.ProfileSigner, dict: d.Dict, lt: d.Translate, pdf: d.PDF, marks: d.Watermarks, signing: d.Signing, pdftools: d.PDFTools, pdfneeds: d.PDFNeeds, pictures: d.Pictures, documents: d.Documents, compare: d.Compare, copilot: d.Copilot, digest: d.Digest, system: d.System, mailer: d.Mailer, backup: d.Backup, personal: d.PersonalBackup, passwords: d.Passwords, talk: d.Talk, invites: d.Invites, talkbots: d.TalkBots, photos: d.Photos, immich: d.Immich, savedPages: d.SavedPages, content: d.Content, signals: d.Signals, reads: d.ReadAudit, appReports: d.AppReports, scim: d.SCIM, contentFiles: d.ContentFiles, files: d.Files, mounts: d.Mounts, jobs: d.Jobs, shares: d.Shares, ocm: d.OCM, elinks: d.ELinks, pim: d.PIM, mail: d.Mail, spaces: d.Spaces, mod: d.Moderation, tables: d.Tables, forms: d.Forms, links: d.Links, starter: d.StarterFolders, archives: d.Archives, notebook: d.Notes, notes: d.Notifications, deck: d.Deck, appts: d.Appointments, interviews: d.Interviews, refs: d.References, push: d.Push,
		hub: d.Hub, scanner: d.ScanWatch, errors: d.ClientErrors, log: d.Log, cookieName: CookieName(d.Config),
		feed: d.Feed, draining: d.Draining}
	s.mailConsole, s.lookBack = d.MailConsole, d.LookBack
	s.switches = d.Apps
	s.plugnmeet = d.PlugNmeet
	s.conferences = d.Conferences
	s.bigbluebutton = d.BigBlueButton
	s.jitsi = d.Jitsi
	s.meetings = meetings.New(meetings.Deps{Pool: d.Pool, PIM: d.PIM, Talk: d.Talk, Files: d.Files, Shares: d.Shares})
	s.savedMeetings, s.bootedAt = d.MeetingSettings, time.Now()
	s.releases, s.installLimit = appreleases.New(d.Config.AppReleasesDir), d.InstallLimit
	if len(d.Config.MasterKey) > 0 {
		var err error
		if s.installTokens, err = appreleases.NewTokens(d.Config.MasterKey); err != nil {
			panic(err) // hkdf of a key of this size does not fail
		}
	}
	s.api = humago.NewWithPrefix(mux, Prefix, apiConfig(CookieName(d.Config)))
	s.api.UseMiddleware(s.accessMiddleware)
	s.registerAuth()
	s.registerNativeApps()
	s.registerAppSignin()
	s.registerAppReleases()
	s.registerAppReports()
	s.registerDavAccounts()
	s.registerProfileSigning()
	s.registerSettings()
	s.registerTeams()
	s.registerAdmin()
	s.registerInvites()
	s.registerSelfService()
	s.registerPolicies()
	s.registerReadAudit()
	s.registerWipe()
	s.registerSCIMAdmin()
	s.documentSCIM()
	s.registerSSO()
	s.registerKerberos()
	s.registerMailProvisioning()
	s.registerMailAdmin()
	s.registerMailFlow()
	s.registerMailConsole()
	s.registerAdminSpaces()
	s.registerMounts()
	s.registerJobs()
	s.registerShell()
	s.registerFiles()
	s.registerFileText()
	s.registerShares()
	s.registerPublic()
	s.registerPIM()
	s.registerEvents()
	s.registerContacts()
	s.registerTasks()
	s.registerMail()
	s.registerMailSignatures()
	s.registerMailFiles()
	s.registerTheming()
	s.registerHome()
	s.registerPush()
	s.registerDictate()
	s.registerEncryption()
	s.registerELinks()
	s.registerSpaces()
	s.registerSpaceComments()
	s.registerTables()
	s.registerForms()
	s.registerTableImports()
	s.registerArchives()
	s.registerOffice()
	s.registerOfficeMentions()
	s.registerReader()
	s.registerSigning()
	s.registerPDF()
	s.registerPictures()
	s.registerPDFNeeds()
	s.registerPDFForm()
	s.typstbib = typstbib.New(store.New(d.Pool), d.Files, d.References)
	s.typstpkg = d.TypstPackages
	s.typstlive = d.TypstLive
	s.registerDocuments()
	s.registerTypstBib()
	s.registerTypstPackages()
	s.registerTypstLive()
	s.registerCopilot()
	s.registerNotes()
	s.registerDigest()
	s.registerSystem()
	s.registerBackup()
	s.registerPersonalBackup()
	s.registerScanner()
	s.registerLinks()
	s.registerStarterFolders()
	s.registerPasswords()
	s.registerTalk()
	s.registerTalkCopilot()
	s.registerTalkMedia()
	s.registerTalkStickerSets()
	s.registerDeck()
	s.registerPhotos()
	s.registerImmich()
	s.registerSavedPages()
	s.registerSync()
	s.registerSecurityDevices()
	s.registerReferences()
	s.registerIndex()
	s.registerAppointments()
	s.registerMeetings()
	s.registerInterviews()
	s.registerPlugNmeet()
	s.registerMeetingConnections()
	s.registerAdminMeetings()
	s.registerAdminApps()
	return s
}

// apiConfig is Huma's configuration: the document at /api/v1/openapi.json,
// no documentation page (it would load scripts from elsewhere). The
// version is the API's, the one in the path and in X-Hearth-API
// (docs/api.md, "Versions"); cookie is the session cookie's name.
func apiConfig(cookie string) huma.Config {
	c := huma.DefaultConfig("Hearth", "1")
	c.Info.Description = "Hearth's HTTP API, version 1. Every operation lists the ways it may be signed (security) " +
		"and carries x-access, the rule that decides who may call it. Errors are application/problem+json " +
		"(ApiError: status, code, message, errors). The guide is docs/api.md."
	c.Components.SecuritySchemes = securitySchemes(cookie)
	c.DocsPath = ""
	c.SchemasPath = ""
	c.OpenAPIPath = "/openapi"
	c.Servers = []*huma.Server{{URL: Prefix}}
	// Huma's $schema links in responses would point at SchemasPath.
	c.CreateHooks = nil
	c.Components.Schemas = huma.NewMapRegistry("#/components/schemas/", schemaName)
	return c
}

// renamed are types whose name another package's type in the API also
// has (Notes' document tree has a Node and a Mark): one of each pair is
// named for its package.
var renamed = map[reflect.Type]string{
	reflect.TypeFor[files.Node]():  "FileNode",
	reflect.TypeFor[reader.Mark](): "ReaderMark",
	// Generic names in their own package, named for it in the API.
	reflect.TypeFor[conferenceauth.Connection](): "MeetingConnection",
	reflect.TypeFor[appswitch.View]():            "OfferedApp",
	reflect.TypeFor[passwords.State]():           "PasswordsState",
	reflect.TypeFor[passwords.Settings]():        "PasswordsSettings",
	reflect.TypeFor[mail.Settings]():             "MailServerSettings",
	reflect.TypeFor[mail.Answer]():               "MailTestAnswer",
	// Comments on rows and pages (internal/comments), beside Files' own.
	reflect.TypeFor[comments.Comment]():  "ThreadComment",
	reflect.TypeFor[comments.Reaction](): "CommentReaction",
	reflect.TypeFor[comments.Person]():   "CommentPerson",
	// Comment moderation's (internal/moderation) and what one is mailed.
	reflect.TypeFor[moderation.Settings]():  "ModerationSettings",
	reflect.TypeFor[moderation.Threshold](): "ModerationThreshold",
	reflect.TypeFor[moderation.Scores]():    "ModerationScores",
	reflect.TypeFor[notifications.Prefs]():  "NotificationPrefs",
	reflect.TypeFor[lookback.Copy]():        "LookBackCopy",
}

// schemaName names the API's schemas as Huma does, except the renamed.
func schemaName(t reflect.Type, hint string) string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if name, ok := renamed[t]; ok {
		return name
	}
	// Deck's types (Board, Card, Comment, Person, ...) share their short
	// names with other modules': each is named for Deck.
	if t.PkgPath() == "hearth/internal/deck" && t.Name() != "" {
		return "Deck" + huma.DefaultSchemaNamer(t, hint)
	}
	// Appointments' types (Page, Booking, Poll, Rules, Span, ...)
	// likewise, named for Appointments.
	if t.PkgPath() == "hearth/internal/appointments" && t.Name() != "" {
		return "Appt" + huma.DefaultSchemaNamer(t, hint)
	}
	// Interview days' (Day, Person, Room, Place, Page, ...) likewise, named
	// for Interview.
	if t.PkgPath() == "hearth/internal/interviews" && t.Name() != "" {
		return "Interview" + huma.DefaultSchemaNamer(t, hint)
	}
	// The sync feed's types (Mount, Entry, Change, Quota) likewise, for
	// the sync API.
	if t.PkgPath() == "hearth/internal/changes" && t.Name() != "" {
		return "Sync" + huma.DefaultSchemaNamer(t, hint)
	}
	// References' types (Record, Note, Tag, Collection, ...) likewise,
	// named for References; csl.Item is the CSL record itself.
	if t.PkgPath() == "hearth/internal/references" && t.Name() != "" {
		return "Ref" + huma.DefaultSchemaNamer(t, hint)
	}
	if t.PkgPath() == "hearth/internal/csl" && t.Name() != "" {
		return "CSL" + huma.DefaultSchemaNamer(t, hint)
	}
	// Talk's (Me, Message, Page, Member, ...) likewise, named for Talk,
	// and its bots' (Bot, Room, Secret, Command, ...) for Talk's bots.
	if t.PkgPath() == "hearth/internal/talk" && t.Name() != "" {
		return "Talk" + huma.DefaultSchemaNamer(t, hint)
	}
	if t.PkgPath() == "hearth/internal/talkbots" && t.Name() != "" {
		return "TalkBots" + huma.DefaultSchemaNamer(t, hint)
	}
	// So are the content index's (Result, Hit, Status, Settings...).
	if (t.PkgPath() == "hearth/internal/index" || t.PkgPath() == "hearth/internal/index/filesrc") && t.Name() != "" {
		return "Index" + huma.DefaultSchemaNamer(t, hint)
	}
	// Forms' (Form, Body, Question, Settings, Summary, ...) likewise,
	// named for Forms.
	if t.PkgPath() == "hearth/internal/forms" && t.Name() != "" {
		return "Forms" + huma.DefaultSchemaNamer(t, hint)
	}
	// Administration, System's (Overview, Process, Machine, Point, ...)
	// likewise, named for System.
	if t.PkgPath() == "hearth/internal/sysinfo" && t.Name() != "" {
		return "System" + huma.DefaultSchemaNamer(t, hint)
	}
	return huma.DefaultSchemaNamer(t, hint)
}

// Spec is the OpenAPI document, built without any service: the web app's
// build makes its types from it (`hearth openapi`).
func Spec() ([]byte, error) {
	return Document().MarshalJSON()
}

// Document is the OpenAPI document as Huma holds it, built without any
// service: Spec's source, and what the contract test validates answers
// against (its schemas resolve in Components.Schemas).
func Document() *huma.OpenAPI {
	return New(http.NewServeMux(), Deps{Config: &config.Config{}, Log: slog.Default()}).api.OpenAPI()
}

// CookieName is the session cookie's name: __Host- on https, which the
// browser keeps to this exact host, path / and Secure.
func CookieName(c *config.Config) string {
	if c.PublicURL != nil && c.Secure() {
		return "__Host-hearth"
	}
	return "hearth"
}

// register adds an operation with its access rule. Errors handlers return
// become responses here (toAPI), so handlers just return them.
func register[I, O any](s *Server, op huma.Operation, a Access, fn func(context.Context, *I) (*O, error)) {
	if op.Metadata == nil {
		op.Metadata = map[string]any{}
	}
	op.Metadata["access"] = a
	if op.Extensions == nil {
		op.Extensions = map[string]any{}
	}
	op.Extensions["x-access"] = a.name
	op.Security = securityFor(a)
	// Huma gives a body five seconds to arrive, whatever its size: too
	// little for a long note on a slow line. An operation that takes more
	// than the usual 1 MB has the server's own two minutes (serve.go).
	if op.MaxBodyBytes > 1<<20 && op.BodyReadTimeout == 0 {
		op.BodyReadTimeout = 2 * time.Minute
	}
	huma.Register(s.api, op, func(ctx context.Context, in *I) (*O, error) {
		out, err := fn(ctx, in)
		if err != nil {
			return nil, toAPI(ctx, s.log, err)
		}
		return out, nil
	})
}

// knownSuffix makes the known-device cookie's name from the session
// cookie's (__Host-hearth-known on https).
const knownSuffix = "-known"

// knownAge is how long a browser keeps its known-device cookie: 400 days,
// the longest browsers allow. Each sign-in renews it.
const knownAge = 400 * 24 * 60 * 60

// knownCookie hands a browser its known-device token (internal/auth
// known.go). It outlives sessions and stays at sign-out: it is no
// credential, only which count of wrong tries the browser's tries spend.
func (s *Server) knownCookie(token string) http.Cookie {
	return http.Cookie{Name: s.cookieName + knownSuffix, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: s.cfg.Secure(), MaxAge: knownAge}
}

// sessionCookie sets the session cookie: HttpOnly (no script reads it),
// SameSite=Lax (not sent on other sites' requests that change things), and
// Secure with the __Host- prefix on https. Max-Age is the session's longest
// life, so the browser keeps it across restarts; the server ends the
// session sooner when it goes unused. An empty token clears the cookie.
func (s *Server) sessionCookie(token string) http.Cookie {
	c := http.Cookie{Name: s.cookieName, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.cfg.Secure()}
	if token == "" {
		c.MaxAge = -1
	} else {
		c.MaxAge = int(s.cfg.Sessions.Max.Seconds())
	}
	return c
}
