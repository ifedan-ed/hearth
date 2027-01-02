// Package app puts Hearth together: it connects Postgres, Valkey and the
// file store, builds the services on them and the HTTP handler in front.
// cmd/hearth runs it; the integration tests build the same thing on
// throwaway services, so what is tested is what runs.
package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hearth/internal/interviews"
	"hearth/internal/moderation"
	"hearth/internal/orgpolicy"
	"hearth/internal/signinways"
	"hearth/internal/signup"
	"hearth/internal/sso"
	"hearth/internal/starterfolders"
	"hearth/internal/sysinfo"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/appointments"
	"hearth/internal/appreports"
	"hearth/internal/appswitch"
	"hearth/internal/archives"
	"hearth/internal/atrest"
	"hearth/internal/auth"
	"hearth/internal/auth/password"
	"hearth/internal/auth/session"
	"hearth/internal/auth/tries"
	"hearth/internal/backup"
	"hearth/internal/backup/personal"
	"hearth/internal/bigbluebutton"
	"hearth/internal/caldav"
	"hearth/internal/changes"
	"hearth/internal/conferenceauth"
	"hearth/internal/conferences"
	"hearth/internal/config"
	"hearth/internal/copilot"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/deck"
	"hearth/internal/dict"
	"hearth/internal/dictate"
	"hearth/internal/digest"
	"hearth/internal/docpdf"
	"hearth/internal/elinks"
	"hearth/internal/events"
	"hearth/internal/extract"
	"hearth/internal/files"
	"hearth/internal/forms"
	"hearth/internal/httpapi"
	"hearth/internal/imageops"
	"hearth/internal/immichlive"
	"hearth/internal/index"
	"hearth/internal/index/filesrc"
	"hearth/internal/index/mailsrc"
	"hearth/internal/index/pimsrc"
	"hearth/internal/index/spacesrc"
	"hearth/internal/jitsi"
	"hearth/internal/jobs"
	"hearth/internal/kerbsignin"
	"hearth/internal/kube"
	"hearth/internal/kv"
	"hearth/internal/linkfetch"
	"hearth/internal/linkupload"
	"hearth/internal/llm"
	"hearth/internal/lookback"
	"hearth/internal/mail"
	"hearth/internal/mailadmin"
	"hearth/internal/mailapp"
	"hearth/internal/mailchannel"
	"hearth/internal/mailconsole"
	"hearth/internal/mailprov"
	"hearth/internal/meetingsettings"
	"hearth/internal/mounts"
	"hearth/internal/ncbi"
	"hearth/internal/netguard"
	"hearth/internal/notes"
	"hearth/internal/notifications"
	"hearth/internal/observe"
	"hearth/internal/ocm"
	"hearth/internal/ocrcloud"
	"hearth/internal/ocrengine"
	"hearth/internal/ocrtext"
	"hearth/internal/ocs"
	"hearth/internal/office"
	"hearth/internal/pagefigures"
	"hearth/internal/passwords"
	"hearth/internal/pdfengine"
	"hearth/internal/pdfneeds"
	"hearth/internal/pdfops"
	"hearth/internal/photos"
	"hearth/internal/pictures"
	"hearth/internal/pim"
	"hearth/internal/pim/sched"
	"hearth/internal/plugnmeet"
	"hearth/internal/preprints"
	"hearth/internal/preview"
	"hearth/internal/proofing"
	"hearth/internal/publink"
	"hearth/internal/push"
	"hearth/internal/readaudit"
	"hearth/internal/reader"
	"hearth/internal/references"
	"hearth/internal/savedpages"
	"hearth/internal/savedpages/archivebox"
	"hearth/internal/scan"
	"hearth/internal/scim"
	"hearth/internal/secretbox"
	"hearth/internal/shares"
	"hearth/internal/signals"
	"hearth/internal/signerclient"
	"hearth/internal/signing"
	"hearth/internal/spaces"
	"hearth/internal/spaces/site"
	"hearth/internal/stats"
	"hearth/internal/stickers"
	"hearth/internal/storage"
	"hearth/internal/storage/local"
	"hearth/internal/storage/s3"
	"hearth/internal/tables"
	"hearth/internal/talk"
	"hearth/internal/talkbots"
	"hearth/internal/teams"
	"hearth/internal/telegram"
	"hearth/internal/telemetry"
	"hearth/internal/theming"
	"hearth/internal/translate"
	"hearth/internal/typst"
	"hearth/internal/typstlive"
	"hearth/internal/typstpkg"
	"hearth/internal/users"
	"hearth/internal/vaultwarden"
	"hearth/internal/versiondiff"
	"hearth/internal/watermark"
	"hearth/internal/web"
	"hearth/internal/webdav"
	"hearth/internal/webread"
)

// App is everything a running Hearth is made of, for serving and for the
// commands that need the services (user create), and for the integration
// tests, which build the same thing on throwaway services.
type App struct {
	Config *config.Config
	Log    *slog.Logger
	// LookBack, when set, says this Hearth is a copy of an earlier night,
	// to read and never to change (internal/lookback); nil otherwise.
	LookBack *lookback.Copy
	rep      *observe.Reporter
	Pool     *pgxpool.Pool
	KV       valkey.Client
	store    storage.Backend
	Hub      *events.Hub
	notes    *notifications.Service
	themes   *theming.Service
	// Push sends notifications to the phone app (internal/push).
	Push  *push.Service
	Auth  *auth.Service
	Users *users.Service
	// Policies are the organisation's security policies (internal/orgpolicy).
	Policies *orgpolicy.Service
	// Watermarks draws the sharing policy's watermarks (internal/
	// watermark).
	Watermarks *watermark.Service
	// PolicyCache is people's policies kept against the policy version,
	// for checks on paths that run often (a link's every opening).
	PolicyCache *orgpolicy.Cache
	// SSO is sign-in through the organisation's identity provider
	// (internal/sso), off until an admin sets it up.
	SSO *sso.Service
	// SigninWays are the admins' sign-in settings (internal/signinways).
	SigninWays *signinways.Service
	// Kerberos is Kerberos sign-in (internal/kerbsignin): off until an
	// admin sets it up.
	Kerberos *kerbsignin.Service
	// MailProv makes new members' Hearth Mail mailboxes (internal/mailprov).
	MailProv *mailprov.Service
	// MailAdmin administers Hearth Mail from Administration, Mailboxes
	// (internal/mailadmin).
	MailAdmin *mailadmin.Service
	teams     *teams.Service
	// Files is the file system (internal/files).
	Files *files.Service
	// Feed is the sync feed's reading half (internal/changes): run its
	// restore check with Feed.CheckRestore before serving and Feed.RunMark
	// beside the server. Its HTTP layer comes later (docs/sync.md 10).
	Feed *changes.Feed
	// Jobs is the scheduler (internal/jobs), run by cmd/hearth serve.
	Jobs *jobs.Runner
	// Mounts is external storage management (internal/mounts).
	Mounts *mounts.Service
	// Keyring holds the at-rest encryption keys (internal/atrest).
	Keyring *atrest.Keyring
	// Shares is sharing (internal/shares).
	// OCM is this server among the others (shares between servers).
	OCM    *ocm.Service
	Shares *shares.Service
	// ELinks keeps end-to-end public links (internal/elinks).
	ELinks *elinks.Service
	// PIM is calendars, contacts and tasks (internal/pim).
	PIM *pim.Service
	// Sched is scheduling, reminders and subscriptions (internal/pim/sched).
	Sched *sched.Service
	// Appointments is booking pages and date polls (internal/appointments).
	Appointments *appointments.Service
	// Interviews is Meetings' interview days (internal/interviews).
	Interviews *interviews.Service
	// Spaces is SharePoint's part (internal/spaces).
	Spaces *spaces.Service
	// Moderation checks comments under Spaces' pages (internal/moderation).
	Moderation *moderation.Service
	// Tables is the one rows engine: people's tables and spaces' lists.
	Tables *tables.Service
	// Forms is forms whose answers are rows of their owners' tables.
	Forms *forms.Service
	// Archives is Files' compressing and extracting.
	Archives *archives.Service
	// Links are uploads from a link and the person's upload folder.
	Links *linkupload.Service
	// StarterFolders makes the folders every new account starts with
	// (internal/starterfolders).
	StarterFolders *starterfolders.Service
	// Notes is OneNote's part (internal/notes).
	Notes *notes.Service
	// Deck is boards of cards (internal/deck).
	Deck *deck.Service
	// Literature reaches PubMed, PMC and Crossref (internal/ncbi), for
	// References and the Copilot's literature tools (each lookup through
	// Literature.For, for one person).
	Literature *ncbi.Service
	// References is the reference library (internal/references).
	References *references.Service
	// Mail is the mail app's server side (internal/mailapp): run its
	// watcher with Mail.Run.
	Mail *mailapp.Service
	// Office is the WOPI host and the Office settings (internal/office).
	Office *office.Service
	// PDF runs the PDF engine (internal/pdfengine); nil when PDF_ENGINE
	// is not set (the PDF tools are then off).
	PDF *pdfengine.Engine
	// OCR runs the text recognition helper (internal/ocrengine); nil when
	// OCR_HELPER is not set (no recognition: scans are not searchable by
	// their words, and Recognise text is off).
	OCR *ocrengine.Engine
	// OCRReader is what every recognition reads with (OCR_PROVIDER): the
	// helper above, or a provider. Nil: no recognition.
	OCRReader ocrengine.Reader
	// Signing is document signing (internal/signing).
	Signing *signing.Service
	// PDFTools is the PDF workspace's operations (internal/pdfops).
	PDFTools *pdfops.Service
	// Images is the picture engine (internal/imageops; nil when off) and
	// Pictures Files' picture tools over it (internal/pictures).
	Images   *imageops.Engine
	Pictures *pictures.Service
	// PDFNeeds keeps which PDFs need filling or signing (internal/pdfneeds).
	PDFNeeds *pdfneeds.Service
	// Documents makes PDFs of .typ and Markdown files through Typst
	// (internal/docpdf over internal/typst; refuses when TYPST_ENGINE is
	// not set).
	Documents *docpdf.Service
	// Compare compares a version of a file with the current one
	// (internal/versiondiff).
	Compare *versiondiff.Comparer
	// TypstPackages is the mirror of Typst Universe (internal/typstpkg);
	// nil when TYPST_PACKAGES is not set (packages off).
	TypstPackages *typstpkg.Service
	// TypstLive is co-editing of .typ files (internal/typstlive).
	TypstLive *typstlive.Service
	// Copilot is the assistant (internal/copilot); off (and saying so)
	// without LiteLLM.
	Copilot *copilot.Service
	// Reader is the reading view for EPUBs and PDFs (internal/reader),
	// which the Copilot's book tools also read through.
	Reader *reader.Service
	// Signals records what each person opens, edits and shares and whom
	// they mail and meet, for the search's personal ranking. Run it with
	// Signals.Run.
	Signals *signals.Service
	// ReadAudit is the organisation's audit of reads (O6): gathered in
	// memory, written every few seconds by ReadAudit.Run.
	ReadAudit *readaudit.Service
	// AppReports is the native apps' problem reports (internal/appreports).
	AppReports *appreports.Service
	// SCIM is the directory's provisioning (O10).
	SCIM *scim.Service
	// ContentMail is the content index's mail source (internal/index/
	// mailsrc): mail found beside everything else, and the Mail screen's
	// own search by meaning.
	ContentMail *mailsrc.Source
	// Content is the content index of files and notes (internal/index):
	// its work runs in the job lanes; serving starts its backfill.
	Content *index.Service
	// ContentFiles is the index's files source (a person's folders kept
	// out of it).
	ContentFiles *filesrc.Source
	// ContentPIM is the index's calendar, tasks and contacts source
	// (tests flush its noted changes).
	ContentPIM *pimsrc.Source
	// ScanWatch says whether clamd answers (internal/scan); nil when files
	// are not scanned. Run it with ScanWatch.Run.
	ScanWatch *scan.Watch
	// Digest is the weekly summary for admins (internal/digest).
	Digest *digest.Service
	// System is Administration, System (internal/sysinfo): every role
	// samples itself with System.Run.
	System *sysinfo.Service
	// Mailer is Hearth's own outgoing mail (nil: MAIL_* not set).
	Mailer *mail.Mailer
	// Passwords is the vault accounts on Hearth's Vaultwarden
	// (internal/passwords); nil when VAULTWARDEN_* is not set.
	Passwords *passwords.Service
	// Talk is Hearth's chat; nil with TALK off. TalkBots is its bots
	// (webhooks, outgoing bots, commands), nil with Talk.
	Talk *talk.Service
	// Invites is Talk, or without it a service for the invitations between
	// servers alone, which are for sharing files too.
	Invites  *talk.Service
	TalkBots *talkbots.Service
	// PlugNmeet is independent of Talk and absent without its own configuration.
	PlugNmeet *plugnmeet.Service
	// Conferences handles delegated meeting accounts when configured.
	Conferences     *conferenceauth.Service
	ConferenceRooms *conferences.Service
	BigBlueButton   *bigbluebutton.Service
	// Jitsi is the configured Jitsi Meet server (nil: none).
	Jitsi *jitsi.Service
	// MeetingSettings is what admins saved in Administration, Meetings.
	MeetingSettings *meetingsettings.Service
	// Apps says which apps are switched off (internal/appswitch).
	Apps *appswitch.Service
	// Photos is nil when PHOTOS=off.
	Photos *photos.Service
	// Immich is people's own Immich, connected in Settings
	// (internal/immichlive).
	Immich *immichlive.Service
	// SavedPages is people's own page archives (internal/savedpages).
	SavedPages *savedpages.Service
	// Load is the machine's load, read for the job lanes' pause.
	Load *jobs.ProcLoad
	// Backup is the server's own backup (internal/backup).
	Backup *backup.Service
	// PersonalBackup is people's own backups (internal/backup/personal).
	PersonalBackup *personal.Service
	// Stats writes this instance's request and error tally (internal/
	// stats): run it with Stats.Run.
	Stats   *stats.Recorder
	hasher  *password.Hasher
	cleanup []func()
	// keepAssets, set by Handler when WEB_ASSETS_DIR is, brings the kept
	// web files up to date (KeepAssets runs it daily).
	keepAssets func() error
	// draining: SIGTERM came; see Drain.
	draining atomic.Bool
	// guestIdle is GUEST_IDLE_DAYS (the job users.idle_guests).
	guestIdle time.Duration
}

// Notifications is the bell's service: what an admin is told, and how
// (the tests give it a mailer as the server's start does, SetMail).
func (a *App) Notifications() *notifications.Service { return a.notes }

// Close releases what Open connected, in reverse order.
func (a *App) Close() {
	for i := len(a.cleanup) - 1; i >= 0; i-- {
		a.cleanup[i]()
	}
}

// Open connects everything cfg names and migrates the database. On an
// error the returned App (when not nil) still needs Close.
func Open(ctx context.Context, cfg *config.Config) (*App, error) {
	return open(ctx, cfg, false)
}

// OpenToCopy opens a database just restored to look back at, before it is
// closed (cmd/hearth restore-server --look-back): with a copy's settings
// and no way out, but able to finish what the night's server had begun.
func OpenToCopy(ctx context.Context, cfg *config.Config) (*App, error) {
	return open(ctx, cfg, true)
}

func open(ctx context.Context, cfg *config.Config, making bool) (*App, error) {
	a := &App{Config: cfg}
	var err error
	if a.rep, err = observe.NewReporter(cfg.Errors.ServerDSN, cfg.Errors.Environment); err != nil {
		return nil, err
	}
	a.cleanup = append(a.cleanup, a.rep.Flush)
	a.Log = observe.Logger(cfg.LogLevel, a.rep)
	slog.SetDefault(a.Log)

	if a.Pool, err = db.Open(ctx, cfg.DatabaseURL, cfg.DatabaseMaxConns); err != nil {
		return a, err
	}
	a.cleanup = append(a.cleanup, a.Pool.Close)
	db.RegisterPoolMetrics(a.Pool)
	// A copy for looking back (docs/look-back.md) says so itself, in its
	// database. From here on it has only the settings reading needs, and is
	// never migrated: that would change it.
	if !making {
		if a.LookBack, err = lookback.Read(ctx, a.Pool); err != nil {
			return a, err
		}
	}
	if making || a.LookBack != nil {
		*cfg = *cfg.ForLookBack()
	}
	// After the copy's settings: a copy sends nothing.
	if cfg.Telemetry.Any() {
		service := "hearth"
		if cfg.Role == config.RoleJobs {
			service = "hearth-jobs"
		}
		stop, err := telemetry.Start(ctx, cfg.Telemetry, service, observe.Release(), a.Log)
		if err != nil {
			return a, fmt.Errorf("OTEL_EXPORTER_OTLP_ENDPOINT: %w", err)
		}
		a.cleanup = append(a.cleanup, stop)
	}
	if a.LookBack != nil {
		a.Log.Info("this is a copy for looking back: read-only, and nothing leaves it", "run", a.LookBack.Run)
	} else if cfg.MigrateOnStart {
		if err := db.Migrate(ctx, a.Pool); err != nil {
			return a, fmt.Errorf("migrations: %w", err)
		}
	}
	if a.KV, err = kv.Open(ctx, cfg.ValkeyURL); err != nil {
		return a, err
	}
	a.cleanup = append(a.cleanup, a.KV.Close)
	if a.store, err = openStorage(ctx, cfg.Storage); err != nil {
		return a, err
	}
	// Connected to all a copy has: every other way out is closed.
	if making || a.LookBack != nil {
		a.cleanup = append(a.cleanup, netguard.Close())
	}
	if a.LookBack != nil {
		a.store = storage.ReadOnlyPrimary(a.store)
	}
	box, err := secretbox.New(cfg.MasterKey)
	if err != nil {
		return a, err
	}
	// Encryption at rest wraps the primary store: what the owners chose is
	// sealed below everything else (internal/atrest, decisions.md "file
	// encryption").
	if a.Keyring, err = atrest.NewKeyring(a.Pool, cfg.MasterKey); err != nil {
		return a, err
	}
	a.store = atrest.Wrap(a.store, a.Keyring, files.NewCryptPolicy(a.Pool, a.Keyring))
	a.hasher = password.NewHasher(password.DefaultParams, cfg.Signin.HashesAtOnce, "")
	a.Hub = events.NewHub(a.KV, a.Log)
	sessions := session.NewStore(a.KV, cfg.Sessions.Idle, cfg.Sessions.Max, cfg.Sessions.AppIdle)
	a.themes = theming.New(a.Pool)
	if a.Push, err = openPush(cfg.Push, a.Pool, sessions, a.themes, a.Log); err != nil {
		return a, err
	}
	a.cleanup = append(a.cleanup, a.Push.Close)
	a.notes = notifications.New(a.Pool, a.Hub, a.Push)
	// Which apps are off. Made before the apps, which it is given to; the
	// switches the Copilot and Office keep themselves join it once they
	// are made (below), before anything is served.
	ownSwitches, openWork := map[string]appswitch.Switch{}, map[string]appswitch.Waiting{}
	a.Apps = appswitch.New(appswitch.Deps{Pool: a.Pool, Log: a.Log, ServerOff: serverOff(cfg), NotSetUp: notSetUp(cfg), Own: ownSwitches, Open: openWork, Look: a.themes.PageLook})
	a.notes.SetApps(a.Apps)
	// One count of wrong tries for every secret: passwords, codes, app
	// passwords, link passwords, signers' codes, vault passwords.
	thr := tries.New(a.KV, cfg.Signin.PerNetwork, cfg.Signin.Window)
	a.Auth, err = auth.New(auth.Deps{
		Pool: a.Pool, KV: a.KV, Hasher: a.hasher, Box: box, Hub: a.Hub, Notes: a.notes, Log: a.Log,
		Sessions: sessions,
		Tries:    thr, MasterKey: cfg.MasterKey,
		Origin: cfg.Origin(), RPID: cfg.PublicURL.Hostname(), Confirm: cfg.Sessions.Confirm, SyncIdleDays: cfg.Files.SyncIdleDays,
	})
	if err != nil {
		return a, err
	}
	if a.LookBack != nil {
		a.Auth.SetLookBack()
	}
	a.Users = users.New(a.Pool, a.hasher, a.Auth, a.notes)
	a.Policies = orgpolicy.New(a.Pool)
	// A saved policy, or a person joining or leaving a group (whose policy
	// then covers them or no longer does), raises the policy version:
	// every session takes its limits again on its next request (O3).
	bump := func(ctx context.Context) {
		if err := sessions.BumpPolicy(ctx); err != nil {
			a.Log.ErrorContext(ctx, "policy version not raised", "err", err)
		}
	}
	a.Policies.OnChanged(bump)
	a.Users.OnJoinedGroups(func(ctx context.Context, _ []int64) { bump(ctx) })
	a.Users.OnLeftGroups(func(ctx context.Context, _ []int64) { bump(ctx) })
	// The organisation's identity provider (O10a): its sign-in ends in
	// auth's signIn; SSO-only policies apply only while it is on.
	a.SSO = sso.New(sso.Deps{Pool: a.Pool, KV: a.KV, Box: box, Auth: a.Auth, Users: a.Users, Log: a.Log, Origin: cfg.Origin(), Off: a.LookBack != nil})
	a.Auth.SetSSO(a.SSO.On)
	a.Users.SetSSO(a.SSO.On)
	// Who may get in by themselves (Administration, Sign-in): members'
	// emailed codes, and creating accounts.
	a.SigninWays = signinways.New(a.Pool)
	a.Auth.SetSigninSettings(a.SigninWays.Get)
	a.Users.SetSigninSettings(a.SigninWays.Get)
	// The server's sign-up hook (internal/signup): a build's own file in
	// package main may register one (billing); none is signup.Nop.
	a.Users.SetSignupHook(signup.Registered())
	// Kerberos sign-in: its sessions are made by auth's SignInKerberos.
	a.Kerberos = kerbsignin.New(kerbsignin.Deps{Pool: a.Pool, KV: a.KV, Box: box, Auth: a.Auth, Users: a.Users, Ways: a.SigninWays.Get, Log: a.Log, Off: a.LookBack != nil})
	a.teams = teams.New(a.Pool, a.notes)
	var scanner files.Scanner
	if cfg.Scan.Address != "" {
		scanner = a.openScanner()
	}
	// Accepted federated shares are mounted through the shares service, and
	// external storage through the mounts service, both made just below (the
	// files core asks for them only when used).
	var sh *shares.Service
	// The store must be the one the database describes before anything
	// reads it: an empty folder where the files should be (a disk not
	// mounted) would otherwise be recorded as everything deleted
	// (internal/files storemark.go).
	if err := files.ClaimStore(ctx, a.Pool, a.store); err != nil {
		return a, err
	}
	a.Files = files.New(files.Deps{Pool: a.Pool, Primary: a.store, Keyring: a.Keyring, Hub: a.Hub, Log: a.Log, Locks: files.NewLocks(a.KV), Scanner: scanner, LookBack: a.LookBack != nil,
		External: func(ctx context.Context, m files.ExternalMount) (storage.Backend, error) {
			return a.Mounts.Opener()(ctx, m)
		},
		Remote:      func(ctx context.Context, id int64) (storage.Backend, error) { return sh.OpenRemote(ctx, id) },
		LeaveRemote: func(ctx context.Context, u files.User, id int64) error { return sh.LeaveRemote(ctx, u, id) },
		Options:     files.Options{TrashDays: cfg.Files.TrashDays, MaxVersions: cfg.Files.MaxVersions, ScanRetry: cfg.Scan.RetryFor}})
	// The encryption policy for the folders people make at the top of
	// their files (O4): one statement, only for such a folder.
	a.Files.SetFolderRule(func(ctx context.Context, userID int64) (string, error) {
		eff, err := orgpolicy.For(ctx, store.New(a.Pool), userID)
		return eff.E2EE, err
	})
	guard, err := restoreGuard(cfg.Files, a.Pool)
	if err != nil {
		return a, err
	}
	if a.Feed, err = changes.New(changes.Deps{Pool: a.Pool, Files: a.Files, Store: a.store, Hub: a.Hub, MasterKey: cfg.MasterKey,
		GoneDays: cfg.Files.SyncGoneDays, Outside: guard, Log: a.Log}); err != nil {
		return a, err
	}
	m := cfg.Mail
	mailer := mail.New(mail.Config{Host: m.Host, Port: m.Port, Username: m.Username, Password: m.Password, TLS: m.TLS, From: m.From, FromName: m.FromName})
	a.Mailer = mailer
	a.OCM = ocm.New(ocm.Config{Pool: a.Pool, Log: a.Log, Origin: cfg.Origin(), MasterKey: cfg.MasterKey,
		Enabled: cfg.Federation.Enabled, AllowInsecure: cfg.Federation.AllowInsecure, Talk: cfg.Talk.Enabled, Calls: cfg.Talk.Enabled && ocm.CallsAddress(cfg.Talk.Calls.URL) != ""})
	sh = shares.New(shares.Deps{Pool: a.Pool, Files: a.Files, Notes: a.notes, Hasher: a.hasher, Tries: thr, Box: box,
		Mailer: mailer, Guests: a.Users,
		Log: a.Log, Origin: cfg.Origin(), MasterKey: cfg.MasterKey,
		Federation: shares.Federation{OCM: a.OCM, Offers: publink.NewLimiter(a.KV, "ocm")}})
	a.Shares = sh
	// The sharing policy (O5): judged at making and every opening.
	a.PolicyCache = orgpolicy.NewCache(a.Pool, a.Auth.Sessions().CachedPolicyVersion)
	sh.SetPolicy(a.PolicyCache)
	// A notebook shared with someone opens in their Notes from the bell.
	sh.SetNotifyLink(func(n files.Node, id int64) string {
		if notes.IsNotebook(n) {
			return fmt.Sprintf("/notes/shared/%d", id)
		}
		return ""
	})
	// End-to-end public links (internal/elinks), under the same policy.
	a.ELinks = elinks.New(a.Pool, a.Files, thr, cfg.MasterKey)
	a.ELinks.SetPolicy(a.PolicyCache)
	// Guests sign in with a code mailed to them (auth/guestcode.go).
	a.Auth.SetGuestMailer(mailer)
	// Invitations are mailed too (internal/users invites.go).
	a.Users.SetMailer(mailer, cfg.Origin())
	a.guestIdle = time.Duration(cfg.Files.GuestIdleDays) * 24 * time.Hour
	// Each expiring share is cleaned up at its time; an hourly sweep catches
	// anything a lost job missed.
	a.Shares.SetExpiryScheduler(func(ctx context.Context, id int64, at time.Time) error {
		_, err := a.Jobs.Enqueue(ctx, "shares.expire", strconv.FormatInt(id, 10), nil, at)
		return err
	})
	a.Shares.SetAgain(func(ctx context.Context, w shares.Word, at time.Time) error {
		_, err := a.Jobs.Enqueue(ctx, shares.TellKind, "", w, at)
		return err
	})
	// The picture engine decodes every picture, in its own confined
	// process: thumbnails, the editor, batch actions, SVG.
	im := cfg.Images
	if a.Images, err = imageops.New(imageops.Config{Path: im.Engine, Workers: im.Workers, Threads: im.Threads, Timeout: im.Timeout,
		MemoryMB: im.MemoryMB, Limiter: im.Limiter, MaxPixels: int64(im.MaxMegapixels) * 1_000_000, MaxInput: int64(im.MaxInputMB) << 20}); err != nil {
		return a, err
	}
	if a.Images != nil {
		// Said once at start: which confinement holds on this kernel.
		if sb, err := a.Images.Sandbox(ctx); err != nil {
			a.Log.Warn("picture engine does not start", "err", err)
		} else {
			a.Log.Info("picture engine", "sandbox", sb)
		}
	}
	// One preview generator: thumbnails, and PDF text for the Copilot.
	// ffmpeg runs only in the jail: a server that cannot jail it does not
	// start with FFMPEG_PATH set, rather than run it bare.
	ff, err := preview.NewFFmpeg(cfg.Media.FFmpegPath, cfg.Media.Jail, "")
	if err != nil {
		return a, fmt.Errorf("FFMPEG_PATH: %w", err)
	}
	gen := preview.New(preview.Config{FFmpeg: ff, Images: a.Images, Jail: cfg.Media.Jail})
	a.cleanup = append(a.cleanup, func() { _ = gen.Close() })
	// One adapter, so Files' thumbnails and Photos' tiers share its slots.
	pv := &previews{g: gen, slots: make(chan struct{}, 4)}
	a.Files.SetPreviewer(pv)
	// What a process that died left between two steps is finished before
	// anything is served. A failure here is not fatal: each such file
	// answers "unavailable" until it is finished, and the job tries again
	// every minute (registerJobs).
	// (A look-back copy was finished when it was made: the restore opens
	// Hearth once before it closes the tables.)
	if a.LookBack != nil {
		a.Log.Debug("files: nothing is recovered in a copy")
	} else if n, err := a.Files.Recover(ctx); err != nil {
		a.Log.ErrorContext(ctx, "files: unfinished operations not all finished at start", "finished", n, "err", err)
	} else if n > 0 {
		a.Log.WarnContext(ctx, "files: unfinished operations finished at start", "operations", n)
	}
	a.PIM = pim.New(pim.Deps{Pool: a.Pool, Log: a.Log, Events: a.Hub})
	a.Jobs = jobs.New(a.Pool, a.Log, 4)
	// Background lanes pause while the whole server is this busy (cmd
	// serve samples it).
	a.Load = &jobs.ProcLoad{MemoryPercent: cfg.Jobs.PauseMemory, CPUPercent: cfg.Jobs.PauseCPU}
	a.Jobs.SetLoad(a.Load)
	// Every few minutes the provider is asked whether it still knows each
	// linked person (internal/sso check.go).
	a.SSO.RegisterJobs(a.Jobs)
	a.Pictures = pictures.New(pictures.Deps{Files: a.Files, Engine: a.Images, KV: a.KV, Jobs: a.Jobs, Log: a.Log})
	// Typst: every compile confined (internal/typst) and held to its
	// limits.
	ty := cfg.Typst
	// Packages: Hearth's own mirror of Typst Universe (internal/typstpkg),
	// read by the jailed compile and served to the browser's.
	a.TypstPackages, err = typstpkg.New(typstpkg.Config{Dir: ty.Packages, URL: ty.PackagesURL,
		MaxArchive: int64(ty.PackageMaxMB) << 20, MaxUnpacked: int64(ty.PackageMaxMB) << 22}, store.New(a.Pool))
	if err != nil {
		return a, err
	}
	te, err := typst.New(typst.Config{Path: ty.Engine, Fonts: ty.Fonts, Jail: ty.Jail, Workers: ty.Workers, Wait: ty.Wait, Threads: ty.Threads,
		Timeout: ty.Timeout, MemoryMB: ty.MemoryMB, MaxInput: int64(ty.MaxInputMB) << 20, MaxFiles: ty.MaxFiles,
		MaxOutput: int64(ty.MaxOutputMB) << 20, Packages: a.TypstPackages, SharedFonts: ty.SharedFonts})
	if err != nil {
		return a, err
	}
	a.Documents = docpdf.New(a.Files, te)
	// Co-editing of .typ files (internal/typstlive): the server holds the
	// text and writes the file.
	a.TypstLive = typstlive.New(a.Pool, a.Files, a.Hub, a.KV, a.Jobs, a.Log)
	a.registerJobs()
	night, err := jobs.ParseHours(cfg.Jobs.NightHours, cfg.Jobs.TimeZone)
	if err != nil {
		return a, err
	}
	a.registerScanJobs(night)
	// A person's own Immich (Settings, Immich): the disk cache of its
	// pictures is the web process's alone (jobs serve no pictures).
	var immichCache *immichlive.Cache
	if cfg.Immich.CacheDir != "" && cfg.Role.Web() {
		if immichCache, err = immichlive.NewCache(cfg.Immich.CacheDir, int64(cfg.Immich.CacheMB)<<20); err != nil {
			return a, fmt.Errorf("IMMICH_CACHE_DIR: %w", err)
		}
	}
	// A person's own page archive (Settings, Saved pages), read live.
	a.SavedPages = savedpages.New(savedpages.Deps{Pool: a.Pool, Box: box, Log: a.Log, Open: archivebox.Open})
	a.Immich = immichlive.New(immichlive.Deps{Pool: a.Pool, Box: box, Log: a.Log, Cache: immichCache})
	// Photos: an index over pictures already in Files, its work in the
	// job lanes above.
	if cfg.Photos.Enabled {
		a.Photos = photos.New(photos.Deps{Pool: a.Pool, Files: a.Files, Jobs: a.Jobs, Hub: a.Hub, Log: a.Log,
			Previewer: pv,
			Config: photos.Config{RateDay: cfg.Photos.RateDay,
				RateNight: cfg.Photos.RateNight, NightHours: night}})
		a.Photos.Register()
	}
	// Scheduling, reminders, subscriptions and published calendars hook
	// into the calendar store and the scheduler (internal/pim/sched).
	var schedMail sched.Mailer
	if mailer != nil {
		schedMail = a.Apps.Mail("calendar", mailer)
	}
	a.Sched = sched.New(sched.Deps{Pool: a.Pool, PIM: a.PIM, Mailer: schedMail, Notes: a.notes, Jobs: a.Jobs,
		Log: a.Log, Origin: cfg.Origin(), MasterKey: cfg.MasterKey, Look: a.themes.PageLook})
	a.Sched.Register()
	// Appointments: booking pages and date polls over Calendar's free
	// time; its mail and reminders run on the scheduler.
	var apptMail appointments.Mailer
	if mailer != nil {
		apptMail = a.Apps.Mail("appointments", mailer)
	}
	a.Appointments = appointments.New(appointments.Deps{Pool: a.Pool, PIM: a.PIM, Mailer: apptMail, Notes: a.notes, Jobs: a.Jobs,
		Limit: publink.NewLimiter(a.KV, "appt"), AddressLimit: publink.NewAddressLimiter(a.KV), Log: a.Log, Origin: cfg.Origin(), MasterKey: cfg.MasterKey, Look: a.themes.PageLook})
	a.Appointments.Register()
	a.Mounts = mounts.New(a.Pool, a.KV, box, a.Files, cfg.Files.LocalRoots, cfg.Origin(), cfg.Files.OwnStorageAllowPrivate)
	// Spaces: a space is made with each team, in the team's transaction
	// (teams made before Spaces get theirs when serving starts).
	// Tables: the rows engine; a space's lists are its tables, served
	// through Spaces' rules (Spaces registers itself with it).
	a.Tables = tables.New(a.Pool)
	a.Tables.SetBackground(a.Jobs, a.Hub)
	a.Tables.SetWatchers(a.Hub)
	// Its imports: two runs at once across instances, in the jobs
	// process; staged files go after a day (registered here, not in
	// registerJobs, which runs before the engine is made).
	a.Jobs.AddLane(jobs.Lane{Name: tables.ImportLane, Width: 2})
	a.Jobs.Register(a.Tables.ImportJob())
	a.Jobs.Register(a.Tables.SweepJob())
	// Archives in Files: compressing and extracting, two runs at once
	// across instances, in the jobs process; the audit of reads hears of
	// what a request opens (set below, once the audit exists).
	a.Archives = archives.New(archives.Deps{Pool: a.Pool, Files: a.Files, Jobs: a.Jobs, Hub: a.Hub, Box: box, Log: a.Log,
		Opened: func(ctx context.Context, userID int64, n files.Node) {
			if a.ReadAudit != nil {
				a.ReadAudit.File(ctx, userID, n.ID, n.Name, readaudit.Opened)
			}
		}})
	a.Jobs.AddLane(jobs.Lane{Name: archives.Lane, Width: 2})
	for _, k := range a.Archives.Kinds() {
		a.Jobs.Register(k)
	}
	// Uploads from a link: downloads in the background, four at once
	// across instances, in the jobs process (internal/linkupload).
	a.Links = linkupload.New(linkupload.Deps{Pool: a.Pool, Files: a.Files, Fetch: linkfetch.New(cfg.Files.LinkAllowPrivate), Jobs: a.Jobs,
		Hub: a.Hub, Notify: a.notes, Log: a.Log})
	a.Jobs.AddLane(jobs.Lane{Name: linkupload.Lane, Width: linkupload.LaneWidth})
	a.Jobs.Register(a.Links.Job())
	a.Jobs.Register(a.Links.SweepJob())
	// The folders for new accounts: made once, as each account is made,
	// by whichever path made it (users.OnMade).
	a.StarterFolders = starterfolders.New(a.Pool, a.Files, a.Log)
	a.Users.OnMade(a.StarterFolders.Make)
	// Public links of spaces published to the web (internal/publink):
	// under the sharing policy, wrong passwords counted as files' links'.
	pubLinks := publink.New(a.Pool, a.hasher, publink.NewLimiter(a.KV, "link"))
	pubLinks.SetPolicy(a.PolicyCache)
	pubLinks.SetUnlock(thr, cfg.MasterKey)
	// A mention is mailed as well, unless the person said no (Settings).
	a.notes.SetMail(mailer, cfg.Origin(), a.Log)
	// Forms: answers as rows of the owner's table, uploads into their
	// Files, a public link (under the sharing policy) while anyone may
	// answer.
	a.Forms = forms.New(forms.Deps{Pool: a.Pool, Tables: a.Tables, Links: pubLinks, Files: a.Files, Notes: a.notes, Origin: cfg.Origin(), Look: a.themes.PageLook, Log: a.Log})
	// The one LiteLLM client: comment moderation and the Copilot.
	models := llm.New(cfg.LiteLLM.URL, cfg.LiteLLM.Key)
	a.Moderation = moderation.New(a.Pool, models, nil, a.Log)
	a.Spaces = spaces.New(spaces.Deps{Pool: a.Pool, Tables: a.Tables, Files: a.Files, Notes: a.notes, Jobs: a.Jobs, Hub: a.Hub, Log: a.Log,
		Options: spaces.Options{EmbedHosts: cfg.Spaces.EmbedHosts}, Links: pubLinks, Moderation: a.Moderation,
		Joins: publink.NewLimiterOf(a.KV, "spacejoin", spaces.JoinsPerDay, 24*time.Hour)})
	a.teams.OnMade(a.Spaces.TeamCreated)
	a.teams.OnDelete(a.Spaces.TeamDeletable)
	// Who reaches a space's library, for the access list of its files.
	a.Shares.SetStorageAccess(a.Spaces)
	// Notes: pages are Markdown files in Files; the service hooks into
	// the files system to keep its index current.
	a.Notes = notes.New(notes.Deps{Pool: a.Pool, Files: a.Files, Hub: a.Hub, KV: a.KV, Log: a.Log, ClipAllowPrivate: cfg.Notes.ClipAllowPrivate})
	// Deck: boards of cards; its reminders and trash run on the scheduler.
	a.Deck = deck.New(deck.Deps{Pool: a.Pool, Files: a.Files, Hub: a.Hub, Notes: a.notes, Jobs: a.Jobs, Log: a.Log})
	a.Deck.RegisterJobs()
	// A deleted account's, group's or team's place on boards and cards
	// goes with its row (migration 00212's trigger).
	// Tables: a person's own tables go before the account (its cascade
	// cannot delete a table and null its rows' makers in one statement).
	a.Users.OnDelete(a.Tables.ForgetUser)
	// References and the Copilot share one literature client, paced and
	// cached through Valkey so every instance together keeps to NCBI's
	// and Crossref's limits; a person's own NCBI key (kept by References)
	// has its own pace. An empty NCBI_TOOL (only in tests' own settings:
	// the setting's default is "hearth") leaves the lookups off.
	if lit := cfg.Literature; lit.Tool != "" {
		if a.Literature, err = ncbi.New(ncbi.Config{Tool: lit.Tool, Email: lit.Email, APIKey: lit.APIKey, CrossrefMailto: lit.CrossrefMailto,
			OpenAlexKey:        lit.OpenAlexKey,
			NCBILimiter:        kv.NewPacer(a.KV, "ncbi", ncbi.NCBIRate(lit.APIKey != "")),
			CrossrefLimiter:    kv.NewPacer(a.KV, "crossref", ncbi.CrossrefRate),
			DataCiteLimiter:    kv.NewPacer(a.KV, "datacite", ncbi.DataCiteRate),
			OpenAlexLimiter:    kv.NewPacer(a.KV, "openalex", ncbi.OpenAlexRate),
			OpenLibraryLimiter: kv.NewPacer(a.KV, "openlibrary", ncbi.OpenLibraryRate),
			PersonalLimiter: func(key string) ncbi.Limiter {
				return kv.NewPacer(a.KV, "ncbi:"+kv.Fingerprint(key), ncbi.NCBIRate(true))
			},
			Keys:  ncbi.KeyFunc(func(ctx context.Context, id int64) (string, error) { return a.References.PersonalKey(ctx, id) }),
			Cache: kv.NewCache(a.KV, "literature")}); err != nil {
			return a, err
		}
	}
	// arXiv and the preprint servers, paced across instances (arXiv asks
	// for one request every three seconds) and cached with the
	// literature's answers: References checks arXiv numbers there, the
	// Copilot searches them.
	pre := preprints.New(preprints.Config{ArxivLimiter: kv.NewPacerEvery(a.KV, "arxiv", 3*time.Second),
		EuropePMCLimiter: kv.NewPacer(a.KV, "europepmc", 5), Cache: kv.NewCache(a.KV, "literature")})
	// Records are checked at their sources as they are added, and the
	// ones still to check in the background (references.check).
	var arxiv references.Arxiv
	if a.Literature != nil {
		arxiv = pre
	}
	a.References = references.New(a.Pool, a.Files, a.Literature, arxiv, box, cfg.Origin())
	a.References.RegisterJobs(a.Jobs)
	a.Mail = mailapp.New(mailapp.Deps{Pool: a.Pool, KV: a.KV, Box: box, Hub: a.Hub, Notes: a.notes, Jobs: a.Jobs, PIM: a.PIM,
		Files: a.Files, Shares: a.Shares, Log: a.Log, Config: cfg.Mailboxes, Origin: cfg.Origin()})
	a.cleanup = append(a.cleanup, a.Mail.Close)
	a.Mail.RegisterJobs()
	a.Mail.UseIMAP()
	// Calendar mail goes from people's own mailboxes when they have one,
	// and answers that reach a mailbox are recorded on the event
	// (docs/decisions.md, "One sender of invitations").
	a.Sched.UseOwnMail(a.Mail)
	a.Mail.UseScheduling(a.Sched)
	// The mail policy's answers follow the policy version (O3's).
	a.Mail.SetPolicyVersion(a.Auth.Sessions().CachedPolicyVersion)
	// Each new member's Hearth Mail mailbox (internal/mailprov), when
	// Hearth Mail's address and key are set and an admin switched it on;
	// kept for the retention period after the account is deleted.
	var mailAdmin *mailprov.Client
	if mb := cfg.Mailboxes; mb.ProvisionURL != "" {
		mailAdmin = mailprov.NewClient(mb.ProvisionURL, mb.ProvisionToken, nil)
	}
	a.MailProv = mailprov.New(mailprov.Deps{Pool: a.Pool, Jobs: a.Jobs, Mail: a.Mail, Client: mailAdmin, URL: cfg.Mailboxes.ProvisionURL, Log: a.Log, Notes: a.notes,
		Channel: cfg.MailChannel.Enabled(),
		Person: func(ctx context.Context, id int64) (mailapp.User, error) {
			u, err := a.Users.Get(ctx, id)
			return mailapp.User{ID: u.ID, Username: u.Username, Email: u.Email, Name: u.Name(), Guest: u.Kind == users.KindGuest}, err
		}})
	a.MailProv.RegisterJobs(a.Jobs)
	// The same management API for an admin's day-to-day mail
	// administration (domains, mailboxes, groups, lists), read and written
	// live on the server.
	if cfg.MailConsole.OnHearthsHost {
		a.Log.Warn("the mail server's console is off: MAIL_CONSOLE_URL is on Hearth's own host name, and another port is not enough; give the console a host name of its own there, or remove the MAIL_CONSOLE_* settings")
	}
	a.MailAdmin = mailadmin.New(mailadmin.Deps{Pool: a.Pool, Client: mailAdmin, Console: cfg.MailConsole.On(), Log: a.Log, Prov: a.MailProv,
		MembersChanged: a.Mail.MembersChanged, MailboxRemoved: a.Mail.MailboxRemoved, LinkThreshold: cfg.Mailboxes.LinkThreshold,
		Notes: a.notes, Mailer: mailer, Origin: cfg.Origin()})
	a.MailAdmin.RegisterJobs(a.Jobs)
	// A person's legal hold reaches their Hearth Mail mailbox as a hold
	// of the mail server's own (O7; mailprov holds.go).
	a.Policies.OnHold(a.MailProv.HoldChanged)
	a.Users.OnNewMember(a.MailProv.NewMember)
	a.Users.OnDelete(a.MailProv.Retain)
	// A name or address written (by an admin, the directory, or the
	// person's own confirmed change), or someone added to a group: the
	// reconcile brings Hearth Mail's directory in step shortly after.
	a.Users.OnProfile(a.MailProv.PeopleChanged)
	a.Users.OnJoinedGroups(a.MailProv.PeopleChanged)
	a.Auth.OnEmailChanged(a.MailProv.PeopleChanged)
	// An app password revoked, or the person disabled, deleted or signed
	// out everywhere: Hearth Mail checks their mail programs again at once.
	a.Auth.OnMailSigninsEnd(a.MailProv.EndSignins)
	// Disabled, nobody signs in to their mailboxes on the mail server
	// either; enabled, they open again and web Mail connects again.
	a.Users.OnDisable(a.MailProv.AccessChanged)
	if a.PDF, err = pdfengine.New(pdfengine.Config{Path: cfg.PDF.Engine, FontsDir: cfg.PDF.FontsDir,
		ServerFontsDir: cfg.PDF.ServerFontsDir, Workers: cfg.PDF.Workers, Timeout: cfg.PDF.Timeout, MemoryMB: cfg.PDF.MemoryMB, Limiter: cfg.PDF.Limiter, TSA: cfg.PDF.TSA}); err != nil {
		return a, err
	}
	if a.PDF.Enabled() {
		// Said once at start: a signer whose name needs a missing font is
		// refused with that font's name when they sign.
		switch missing := pdfengine.MissingFonts(cfg.PDF.FontsDir); {
		case cfg.PDF.FontsDir == "":
			a.Log.Warn("PDF_FONTS_DIR is not set: visible signatures draw only Latin, Greek and Cyrillic names; others are refused")
		case len(missing) > 0:
			a.Log.Warn("PDF_FONTS_DIR lacks fonts: names that need them are refused in visible signatures", "dir", cfg.PDF.FontsDir, "missing", missing)
		}
		if d := cfg.PDF.ServerFontsDir; d != "" && pdfengine.CountFaces(d) == 0 {
			a.Log.Warn("PDF_SERVER_FONTS_DIR has no .ttf or .otf files: edits of subset fonts use stand-in faces", "dir", d)
		}
	}
	// Text recognition: one helper for the index's background reading and
	// the PDF workspace's Recognise text, choosing its tiny model while
	// the server or this container is busy (a.Load, sampled by serve).
	oc := cfg.OCR
	if a.OCR, err = ocrengine.New(ocrengine.Config{Path: oc.Helper, ModelsDir: oc.ModelsDir, Limiter: oc.Limiter, Workers: oc.Workers,
		Threads: oc.Threads, Timeout: oc.Timeout, MemoryMB: oc.MemoryMB, Load: a.Load,
		Tiny: ocrengine.Thresholds{MemoryPercent: oc.TinyMemoryPercent, CPUPercent: oc.TinyCPUPercent}}); err != nil {
		return a, err
	}
	// The content index: files and Notes pages, words in Postgres and
	// meaning in Qdrant through the admin's embedding model. PDFs are
	// read where they live, page by page (preview.Paged), whatever their
	// size; EPUB books through the reader's own text of them (so Library's
	// search finds words inside books).
	ixDeps := index.Deps{Pool: a.Pool, Jobs: a.Jobs, Log: a.Log, Reader: index.GoReader{X: extract.New(gen).WithPages(extract.BookPages).WithStream(preview.Paged{G: gen}).WithEPUB(reader.BookText)},
		LiteLLMURL: cfg.LiteLLM.URL, LiteLLMKey: cfg.LiteLLM.Key, QdrantURL: cfg.Qdrant.URL, QdrantKey: cfg.Qdrant.Key, Night: night}
	// One reader for all text recognition (OCR_PROVIDER): the helper, or
	// a provider (internal/ocrcloud). The index reads scans and pictures
	// in the background with it, its pages drawn on the engines'
	// background copies (their own slot, the idle priority); the helper
	// itself reads there through its background copy too. A Config made
	// by a test names no provider: the helper, when it has one.
	var bgReader ocrengine.Reader
	switch cfg.OCR.Provider {
	case config.OCRGoogleVision:
		a.OCRReader = ocrcloud.NewVision(cfg.OCR.GoogleVisionKey, "")
		bgReader = a.OCRReader
	case config.OCRMistral:
		a.OCRReader = ocrcloud.NewMistral(cfg.LiteLLM.URL, cfg.LiteLLM.Key)
		bgReader = a.OCRReader
	default:
		if a.OCR != nil {
			a.OCRReader, bgReader = a.OCR, a.OCR.Background()
		}
	}
	if ocr := ocrtext.New(bgReader, a.PDF.Background(), a.Images.Background()); ocr != nil {
		ixDeps.OCR = ocr
	}
	a.Content = index.New(ixDeps)
	a.Content.SetOff(a.Apps.Index)
	a.ContentFiles = filesrc.New(a.Pool, a.Files, a.Jobs, a.Log)
	a.Content.AddSource(a.ContentFiles)
	a.ContentMail = mailsrc.New(a.Pool, a.Jobs, a.Log)
	a.ContentMail.SetAccounts(mailapp.IndexAccounts{S: a.Mail})
	a.Content.AddSource(a.ContentMail)
	a.Mail.SetIndex(a.ContentMail)
	// Calendar events, tasks and contacts (docs/plans/one-index.md).
	a.ContentPIM = pimsrc.New(a.Pool, a.PIM, a.Jobs, a.Log)
	a.Content.AddSource(a.ContentPIM)
	a.Content.AddSource(spacesrc.New(a.Pool, a.Spaces, a.Tables, a.Jobs, a.Log))
	a.Content.Register()
	// The readers come before the Copilot, whose book tools read EPUBs'
	// contents and search inside books through them.
	a.Reader = reader.New(reader.Deps{Pool: a.Pool, Files: a.Files, Content: a.Content, LiteLLMURL: cfg.LiteLLM.URL, LiteLLMKey: cfg.LiteLLM.Key, Log: a.Log})
	// Personal ranking: what each person works with, counted where it
	// passes (signals.go) and read by the index's ranking.
	a.Signals = signals.New(a.Pool, a.Log, a.Content.SignalsOn)
	a.Signals.RegisterJobs(a.Jobs)
	a.ReadAudit = readaudit.New(a.Pool, a.Log, a.Auth.Sessions().CachedPolicyVersion)
	a.ReadAudit.RegisterJobs(a.Jobs)
	if a.LookBack != nil {
		a.ReadAudit.Everyone()
	}
	a.AppReports = appreports.New(a.Pool)
	a.AppReports.RegisterJobs(a.Jobs)
	a.SCIM = scim.New(a.Pool, a.Users)
	a.Files.AddWatcher(savedFiles{a.Signals})
	a.Shares.OnShared(shared(a.Signals))
	a.PIM.AddHook(meetings{a.Signals})
	a.ContentMail.OnSent(sentMail(a.Signals))
	// The PDF tools come before the Copilot, which fills forms and finds
	// places to sign through them.
	a.PDFTools = pdfops.New(pdfops.Deps{Files: a.Files, Engine: a.PDF, OCR: a.OCRReader, Images: a.Images, Log: a.Log})
	// The Copilot reads as each person through the services above; its
	// settings are shared with the Office editor's assistant.
	// The Copilot's web reading reads PDFs through the same extractor;
	// the Copilot's own reading of files and attachments lays their pages
	// out (tables as Markdown: extract's WithLayout).
	cx := extract.New(gen)
	// Comparing a file's versions reads them through it too.
	a.Compare = versiondiff.New(cx)
	web := webread.New(func(ctx context.Context, data []byte) (string, error) {
		return cx.Text(ctx, "page.pdf", "application/pdf", data)
	}, cfg.LiteLLM.WebAllowPrivate)
	a.Copilot = copilot.New(copilot.Deps{Apps: a.Apps, Pool: a.Pool, LLM: models, Files: a.Files, PIM: a.PIM, Web: web,
		Literature: a.Literature, Preprints: pre, References: a.References,
		Mail: a.Mail, Spaces: a.Spaces, Deck: a.Deck, Tables: a.Tables, Forms: a.Forms, Extract: cx.WithLayout(gen), KV: a.KV, Index: a.Content, Shares: a.Shares, Users: a.Users, Log: a.Log,
		Sched: a.Sched, Notes: a.Notes, PDF: a.PDFTools, Documents: a.Documents, Origin: cfg.Origin(), Pictures: a.Pictures, Images: a.Images,
		Reader: a.Reader, PDFPages: gen, PageFigures: pagefigures.New(a.Files, gen, a.Log), Jobs: a.Jobs, Hub: a.Hub,
		Accent: func(ctx context.Context) string {
			if inst, err := a.themes.Instance(ctx); err == nil {
				return inst.Primary
			}
			return ""
		},
		Logo: func(ctx context.Context) (string, []byte, string, error) {
			return a.themes.Image(ctx, "logo")
		},
		// Signing is made below (it needs Office, which needs the
		// Copilot): asked for when a tool runs.
		Signing: func() *signing.Service { return a.Signing },
		Instance: func(ctx context.Context) string {
			if inst, err := a.themes.Instance(ctx); err == nil {
				return inst.Name
			}
			return "Hearth"
		}})
	ownSwitches["copilot"] = a.Copilot
	// Title checks a turn left running finish before the database closes.
	a.cleanup = append(a.cleanup, a.Copilot.Wait)
	// New mail is told to the Copilot, which drafts replies for those who
	// asked it to (copilot/drafts.go; the job kind is in registerJobs),
	// and to the person's browsers (push web.go).
	a.Mail.OnArrival(func(ctx context.Context, userID, account int64, mails []mailapp.NewMail) {
		if a.Apps.Off(ctx, "mail") {
			return
		}
		a.Copilot.MailArrived(ctx, userID, account, mails)
		a.Push.Mail(userID, account, mailItems(mails))
	})
	if a.Office, err = office.New(office.Deps{Off: slices.Contains(cfg.AppsOff, "office"), Pool: a.Pool, KV: a.KV, Files: a.Files, Shares: a.Shares, Theming: a.themes,
		MasterKey: cfg.MasterKey, Origin: cfg.Origin(), LiteLLMURL: cfg.LiteLLM.URL, Assistant: a.Copilot,
		SharedDir: cfg.Office.SharedDir, Proofing: cfg.Office.LanguageToolURL != "", JWTSecret: cfg.Office.JWTSecret, Log: a.Log}); err != nil {
		return a, err
	}
	ownSwitches["office"] = a.Office
	// Office documents converted ahead of their open, as they are written
	// (internal/office prepare.go).
	a.Office.RegisterPrepare(a.Jobs)
	// Readers of a library under content approval open its documents as
	// approved.
	a.Office.SetApproved(a.Spaces)
	// Mentions in documents' comments, and where a copy goes.
	a.Office.SetMentions(a.Users, a.notes)
	a.Office.SetHub(a.Hub)
	// Whoever loses a share is taken out of the documents it opened, as is
	// whoever leaves the team or group it was with. A team's or a group's
	// change reaches its members' files at once (a team's space's library
	// too), not when the mount table's cache lapses.
	a.Shares.OnEnded(a.Office.AccessEnded)
	a.teams.OnChanged(func(ids ...int64) { a.Files.Invalidate(ids...); a.Office.AccessEnded(0) })
	a.Users.OnLeftGroups(func(_ context.Context, ids []int64) { a.Files.Invalidate(ids...); a.Office.AccessEnded(0) })
	// So is somebody whose account is disabled, and those who had a
	// document open through what they shared.
	a.Users.OnDisable(func(_ context.Context, _ int64, disabled bool) error {
		if disabled {
			a.Files.Invalidate() // what they shared on ends
			a.Office.AccessEnded(0)
		}
		return nil
	})
	a.Watermarks = watermark.New(a.PDF, a.Images)
	// The sharing policy's watermark opens documents in secure view (O5).
	a.Office.SetPolicy(a.PolicyCache)
	// The PDF tools' Convert to PDF goes through the chosen office engine.
	a.PDFTools.SetConverter(a.Office)
	// Signing trusts Hearth's own authority and the system's roots (the
	// image's CA bundle) when verifying.
	var signMail signing.Mailer
	if mailer != nil {
		signMail = a.Apps.Mail("pdf", mailer)
	}
	if a.Signing, err = signing.New(signing.Deps{Pool: a.Pool, Files: a.Files, Engine: a.PDF, Typst: te, Office: a.Office, Mailer: signMail,
		Notes: a.notes, Jobs: a.Jobs, MasterKey: cfg.MasterKey, Origin: cfg.Origin(), Log: a.Log,
		SystemRoots: "/etc/ssl/certs/ca-certificates.crt", Tries: thr, Build: observe.Release(),
		Instance: func(ctx context.Context) string {
			if inst, err := a.themes.Instance(ctx); err == nil {
				return inst.Name
			}
			return "Hearth"
		}}); err != nil {
		return a, err
	}
	openWork["pdf"] = a.Signing
	for _, k := range a.Signing.JobKinds() {
		a.Jobs.Register(jobs.Kind{Name: k.Name, Every: k.Every, Handler: k.Handler, MaxAttempts: k.MaxAttempts, OnFail: k.OnFail})
	}
	a.Users.OnDelete(a.Signing.ForgetUser)
	// What PDFs ask of their readers: analysed in the background as they
	// are written (only with the engine; without it the answers are the
	// engine's "off").
	a.PDFNeeds = pdfneeds.New(pdfneeds.Deps{Pool: a.Pool, Files: a.Files, PDF: a.PDFTools, Jobs: a.Jobs, Notify: a.notes, OCRWorkers: cfg.OCR.Workers, Log: a.Log})
	if a.PDFTools.Enabled() {
		a.PDFNeeds.Register()
	}
	// Deleting an account removes what it keeps outside its rows: the
	// files on storage and the mail search vectors.
	a.Users.OnDelete(a.Files.DeleteHome)
	// The content index forgets an account's own files at once (the
	// reconcile would only find them within six hours).
	a.Users.OnDelete(func(ctx context.Context, id int64) error {
		return a.Content.ForgetScope(ctx, "home:"+strconv.FormatInt(id, 10))
	})
	a.Users.OnDelete(a.ContentMail.ForgetUser)
	// Passwords: a deleted account's vault account goes with it, and a
	// disabled one's is disabled, so Bitwarden's own apps stop too.
	if p := cfg.Passwords; p.Enabled() {
		a.Passwords = passwords.New(passwords.Deps{Pool: a.Pool, KV: a.KV, Box: box, VW: vaultwarden.New(p.URL, p.AdminToken),
			EmailDomain: p.EmailDomain, PublicURL: p.PublicURL, Tries: thr, TwoFactor: a.Auth, Log: a.Log})
		a.Users.OnDelete(a.Passwords.Remove)
		a.Users.OnDisable(a.Passwords.SetDisabled)
	}
	// What admins saved in Administration, Meetings for the meeting
	// services the deployment's settings leave off, read once at start as
	// the environment is: a change applies at the next start. A service
	// whose saved settings no longer pass the checks stays off.
	a.MeetingSettings = meetingsettings.New(a.Pool, box)
	if a.LookBack != nil {
		a.Log.Debug("meetings: no meeting service in a copy")
	} else if saved, err := a.MeetingSettings.Load(ctx); err != nil {
		a.Log.Warn("meetings: saved settings not read", "err", err)
	} else if err := cfg.ApplySavedMeetings(saved); err != nil {
		a.Log.Warn("meetings: a saved meeting service stays off", "err", err)
	}
	if len(cfg.Conferences) != 0 {
		a.Conferences, err = conferenceauth.New(conferenceauth.Deps{
			Pool: a.Pool, KV: a.KV, Sessions: sessions, MasterKey: cfg.MasterKey,
			Registrations: cfg.Conferences,
		})
		if err != nil {
			return a, err
		}
		a.ConferenceRooms, err = conferences.New(a.Pool, a.Conferences, cfg.MasterKey)
		if err != nil {
			return a, err
		}
		a.ConferenceRooms.SetNotices(a.Log, func(ctx context.Context, owner int64, subject, link string) error {
			announce, err := a.notes.Notify(ctx, nil, owner, notifications.KindCalendar, subject, link)
			if err == nil {
				announce()
			}
			return err
		})
		// Calendar and booking transactions only queue work. A slow provider
		// cannot hold a reservation lock or delay an unrelated web request.
		a.Jobs.Register(jobs.Kind{Name: "conference.dispatch", Every: 5 * time.Second, Timeout: time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
			_, err := a.ConferenceRooms.Work(ctx, 16)
			return err
		}})
	}
	if cfg.BigBlueButton != nil {
		a.BigBlueButton = bigbluebutton.Connect(cfg.BigBlueButton, a.Pool)
		a.Jobs.Register(jobs.Kind{Name: bigbluebutton.CleanupKind, Every: time.Minute, Timeout: time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
			return a.BigBlueButton.Cleanup(ctx)
		}})
		// Also without a recorder now: recordings made before are still
		// fetched. Asks the server nothing while no room allowed recording.
		a.Jobs.Register(jobs.Kind{Name: "bigbluebutton.recordings", Every: time.Minute, Timeout: recordingsJobTimeout, Handler: func(ctx context.Context, _ json.RawMessage) error {
			return a.BigBlueButton.Recordings(ctx, recordingKeeper{a}, a.Log)
		}})
	}
	if j := cfg.Jitsi; j.URL != "" {
		c, err := jitsi.New(j.URL, j.AppID, j.Secret)
		if err != nil {
			return a, err
		}
		a.Jitsi = jitsi.Connect(c, a.Pool)
	}
	if p := cfg.PlugNmeet; p.URL != "" {
		c, err := plugnmeet.NewWithRoots(p.URL, p.Key, p.Secret, p.RootCAs)
		if err != nil {
			return a, err
		}
		a.PlugNmeet = plugnmeet.Connect(c, a.Pool)
		a.PlugNmeet.SetRecorder(p.Recording)
		a.Jobs.Register(jobs.Kind{Name: plugnmeet.CleanupKind, Every: time.Minute, Timeout: time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
			return a.PlugNmeet.Cleanup(ctx)
		}})
		// Recordings are fetched even after the recorder is switched off,
		// so none already made is left on the provider.
		a.Jobs.Register(jobs.Kind{Name: "plugnmeet.recordings", Every: time.Minute, Timeout: recordingsJobTimeout, Handler: func(ctx context.Context, _ json.RawMessage) error {
			return a.RunMeetingRecordings(ctx)
		}})
		a.Jobs.Register(jobs.Kind{Name: "plugnmeet.forget", Every: time.Hour, Timeout: time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
			q := store.New(a.Pool)
			return errors.Join(q.PlugnmeetForget(ctx), q.PlugnmeetForgetRecordings(ctx))
		}})
	}
	if cfg.Talk.Enabled {
		// Sticker packs from Telegram (internal/talk stickersets.go): the
		// converter over the picture engine, with ffmpeg in the jail for
		// video stickers. An ffmpeg that cannot be jailed costs only the
		// video stickers, so it is said and not fatal.
		conv, err := stickers.New(stickers.Config{Images: a.Images, FFmpeg: cfg.Media.FFmpegPath, Jail: cfg.Media.Jail})
		if err != nil {
			a.Log.Warn("talk: video stickers are off", "err", err)
			if conv, err = stickers.New(stickers.Config{Images: a.Images}); err != nil {
				return a, err
			}
		}
		a.Talk = talk.New(talk.Deps{Pool: a.Pool, KV: a.KV, Box: box, Hub: a.Hub, SealedCopyDefault: cfg.Talk.SealedCopyDefault,
			Telegram: telegram.New(cfg.Talk.TelegramAPI, cfg.Talk.TelegramToken), Stickers: conv,
			TwoFactor: a.Auth, GiphyKey: cfg.Talk.GiphyKey, Images: a.Images, LiveKit: livekitOf(cfg.Talk.Calls), Recorder: recorderOf(cfg.Talk.Calls), PlugNmeet: a.PlugNmeet,
			BigBlueButton: a.BigBlueButton, Jitsi: a.Jitsi, Grants: a.Conferences, Conferences: a.ConferenceRooms,
			Links:  linkfetch.New(cfg.Files.LinkAllowPrivate),
			Notify: a.notes, Phones: a.Push, Jobs: a.Jobs, Asker: copilot.TalkAsker{S: a.Copilot}, Origin: cfg.Origin(), Log: a.Log,
			Servers: a.OCM, MayFederate: a.Shares.MayFederate, AcceptShare: a.Shares.AcceptFrom})
		// Bots reach their addresses through the link fetcher's rules:
		// the open internet, or any address for a bot an admin allowed
		// on a private network.
		// A guest who became a member has a new address for other servers.
		a.Users.OnRenamed(a.Talk.Renamed)
		a.Users.OnDisable(a.Talk.AccountDisabled)
		a.TalkBots = talkbots.New(talkbots.Deps{Pool: a.Pool, KV: a.KV, Box: box, Talk: a.Talk, Jobs: a.Jobs, Notify: a.notes,
			Fetch: linkfetch.New(cfg.Files.LinkAllowPrivate), Private: linkfetch.New(true), Log: a.Log})
		a.registerTalkJobs()
	}
	if a.Invites = a.Talk; a.Invites == nil {
		a.Invites = talk.New(talk.Deps{Pool: a.Pool, Notify: a.notes, Origin: cfg.Origin(), Log: a.Log,
			Servers: a.OCM, MayFederate: a.Shares.MayFederate})
	}
	// Keep cancellations and native Calendar updates working while
	// Talk is switched off. New times for external booking meetings
	// require their original provider. The calendar-only service has no
	// call, messaging or provider capabilities. Do not mount it on the API.
	meetingCalendar := a.Talk
	if meetingCalendar == nil {
		meetingCalendar = talk.New(talk.Deps{Pool: a.Pool, Origin: cfg.Origin(), Log: a.Log})
	}
	// Expired links still need to retire their provider rooms after the
	// administrator turns off Talk. Keep the same recurring job key.
	a.Jobs.Register(jobs.Kind{Name: talk.MeetingEndKind, Every: time.Minute, Timeout: time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		n, err := meetingCalendar.EndDueMeetings(ctx)
		if n > 0 {
			a.Log.InfoContext(ctx, "talk: meetings ended at their time", "meetings", n)
		}
		return err
	}})
	a.PIM.AddHook(talkMeetings{t: meetingCalendar, pim: a.PIM, log: a.Log})
	a.Appointments.SetMeetings(meetingCalendar)
	// Meetings' interview days: their calls are Talk's meetings, and what
	// they mail to an address counts with what booking pages do.
	var interviewMail interviews.Mailer
	if mailer != nil {
		interviewMail = a.Apps.Mail("meetings", mailer)
	}
	a.Interviews = interviews.New(interviews.Deps{Pool: a.Pool, Calls: meetingCalendar, Files: a.Files, Mailer: interviewMail, Jobs: a.Jobs,
		AddressLimit: publink.NewAddressLimiter(a.KV), AskLimit: publink.NewLimiter(a.KV, "interview"), Log: a.Log, Origin: cfg.Origin(), MasterKey: cfg.MasterKey})
	a.Interviews.Register()
	// The weekly summary for admins, through the same mail as invitations,
	// with its checks on what this deploy has set up.
	a.Digest = digest.New(digest.Deps{Pool: a.Pool, Mailer: mailer, Jobs: a.Jobs, Origin: cfg.Origin(), Checks: a.digestChecks(), Log: a.Log,
		Instance: func(ctx context.Context) string {
			if inst, err := a.themes.Instance(ctx); err == nil {
				return inst.Name
			}
			return "Hearth"
		}})
	a.Digest.Register()
	// Administration, System: the weekly summary's engines with Talk's
	// LiveKit and the mail server, probed while the page is open.
	services := append(a.engines(), digest.Engine{Name: "Mail server", Link: "/admin/mail-server", Check: func(ctx context.Context) error {
		if !mailer.Enabled() {
			return digest.ErrNotInUse
		}
		return mailer.Ping(ctx)
	}})
	storageDir := ""
	if cfg.Storage.Kind == "local" {
		storageDir = cfg.Storage.Dir
	}
	a.System = sysinfo.New(sysinfo.Deps{Pool: a.Pool, KV: a.KV, Jobs: a.Jobs, Role: string(cfg.Role), Release: observe.Release(), Requests: observe.RequestTotals,
		StorageDir: storageDir, Services: services, Grafana: cfg.GrafanaDashboard, Log: a.Log})
	if err := a.openBackup(box); err != nil {
		return a, err
	}
	a.Stats = stats.New(a.Pool, a.Log, observe.Release())
	return a, nil
}

// serverOff are the apps the deployment's settings switch off, each with
// the setting that does (Administration, Apps shows it and cannot change
// it).
func serverOff(cfg *config.Config) map[string]string {
	off := map[string]string{}
	if !cfg.Photos.Enabled {
		off["photos"] = "PHOTOS"
	}
	for _, id := range cfg.AppsOff {
		off[id] = "APPS_OFF"
	}
	return off
}

// notSetUp are the apps this deployment has not set up, each with the
// settings that would. The Copilot and Office say it themselves
// (appswitch.Switch); the Copilot's settings are named here, Office's are
// in Administration.
func notSetUp(cfg *config.Config) map[string][]string {
	not := map[string][]string{}
	if !cfg.Talk.Enabled {
		not["talk"] = []string{"TALK"}
	}
	if cfg.LiteLLM.URL == "" {
		not["copilot"] = []string{"LITELLM_URL", "LITELLM_KEY_FILE"}
	}
	if cfg.PDF.Engine == "" {
		not["pdf"] = []string{"PDF_ENGINE"}
	}
	if !cfg.Passwords.Enabled() {
		not["passwords"] = []string{"VAULTWARDEN_URL"}
	}
	return not
}

// digestChecks are the weekly summary's checks outside the database: the
// certificates of Hearth's and Office's public addresses, the file store's
// disk, and Office's engine when this deploy has set it up (left out, it
// is not checked, not reported missing).
func (a *App) digestChecks() digest.Checks {
	cfg := a.Config
	c := digest.Checks{CertTargets: func(ctx context.Context) []digest.CertTarget {
		urls := []string{cfg.Origin()}
		if pub, ok, err := a.Office.InUse(ctx); err == nil && ok {
			urls = append(urls, pub)
		}
		return digest.CertTargetsOf(urls...)
	}}
	if cfg.Storage.Kind == "local" {
		c.StorageDir = cfg.Storage.Dir
	}
	c.Engines = a.engines()
	return c
}

// engines are the services Hearth relies on that this deploy has set up
// (one left out is not checked, not reported missing): the weekly
// summary asks them, and Administration, System shows them.
func (a *App) engines() []digest.Engine {
	cfg := a.Config
	var out []digest.Engine
	out = append(out, digest.Engine{Name: "Office", Link: "/admin/office", Check: func(ctx context.Context) error {
		err := a.Office.Probe(ctx)
		if errors.Is(err, office.ErrOff) || errors.Is(err, office.ErrNotSetUp) {
			return digest.ErrNotInUse
		}
		return err
	}})
	if cfg.Scan.Address != "" {
		out = append(out, digest.Engine{Name: "The virus scanner (ClamAV)", Link: "/admin/scan", Check: scan.New(cfg.Scan.Address, cfg.Scan.Timeout).Ping})
	}
	if cfg.LiteLLM.URL != "" {
		out = append(out, digest.Engine{Name: "LiteLLM, the model proxy", Check: digest.HTTPCheck(nil, strings.TrimRight(cfg.LiteLLM.URL, "/")+"/health/liveliness")})
	}
	if cfg.Qdrant.Enabled() {
		out = append(out, digest.Engine{Name: "Qdrant, the vector store of search by meaning", Check: digest.HTTPCheck(nil, cfg.Qdrant.URL+"/readyz")})
	}
	if cfg.Passwords.Enabled() {
		out = append(out, digest.Engine{Name: "Vaultwarden, Passwords' server", Check: digest.HTTPCheck(nil, cfg.Passwords.URL+"/alive")})
	}
	if u := cfg.Office.LanguageToolURL; u != "" {
		out = append(out, digest.Engine{Name: "LanguageTool, the Office editor's spelling and grammar checker", Check: digest.HTTPCheck(nil, strings.TrimRight(u, "/")+"/v2/languages")})
	}
	if c := cfg.Talk.Calls; cfg.Talk.Enabled && c.APIURL != "" {
		// LiveKit's own server answers its root with 200 "OK".
		out = append(out, digest.Engine{Name: "LiveKit, Talk's calls", Link: "/admin/talk", Check: digest.HTTPCheck(nil, c.APIURL+"/")})
	}
	return out
}

// restoreGuard is the sync restore guard's outside place that
// SYNC_RESTORE_GUARD names (internal/changes outside.go). In a cluster the
// client is made from the pod's service account here, at start: a pod
// without one stops now, and web's first check (cmd/hearth serve) stops
// it when the API refuses, never a quiet switch to a folder.
func restoreGuard(c config.Files, pool *pgxpool.Pool) (changes.Outside, error) {
	switch c.SyncRestoreGuard {
	case config.RestoreGuardFolder:
		return changes.FolderOutside(c.SyncLineageDir), nil
	case config.RestoreGuardKubernetes:
		api, err := kube.InCluster()
		if err != nil {
			return nil, fmt.Errorf("SYNC_RESTORE_GUARD=kubernetes: %w", err)
		}
		return changes.KubeOutside(api, c.SyncRestoreGuardConfigMap, pool), nil
	}
	return nil, fmt.Errorf("SYNC_RESTORE_GUARD: unknown place %q", c.SyncRestoreGuard)
}

// openStorage opens the configured file store and proves it answers.
func openStorage(ctx context.Context, c config.Storage) (storage.Backend, error) {
	switch c.Kind {
	case "local":
		if err := os.MkdirAll(c.Dir, 0o750); err != nil {
			return nil, fmt.Errorf("STORAGE_DIR: %w", err)
		}
		b, err := local.New(c.Dir)
		if err != nil {
			return nil, fmt.Errorf("STORAGE_DIR: %w", err)
		}
		return b, nil
	case "s3":
		b, err := s3.New(s3.Config{Endpoint: c.S3Endpoint, Region: c.S3Region, Bucket: c.S3Bucket, Prefix: c.S3Prefix,
			AccessKey: c.S3AccessKey, SecretKey: c.S3SecretKey, UseSSL: c.S3UseSSL, PathStyle: c.S3PathStyle})
		if err != nil {
			return nil, fmt.Errorf("S3: %w", err)
		}
		if err := b.Check(ctx); err != nil {
			return nil, fmt.Errorf("S3: %w", err)
		}
		return b, nil
	}
	return nil, fmt.Errorf("STORAGE: %q", c.Kind)
}

// officeEditor is the Office editor's screen in Vite's manifest
// (web/src/modules/office.ts).
const officeEditor = "src/screens/office/Editor.tsx"

// Handler is the whole HTTP surface: the API, health checks and the web
// app, behind the security headers, the client address and the request
// metrics.
func (a *App) Handler(webFiles fs.FS) (http.Handler, error) {
	mux := http.NewServeMux()
	var webErrs httpapi.ClientErrorSink
	we, err := observe.NewWebErrors(a.Config.Errors.WebDSN, a.Config.Errors.Environment)
	if err != nil {
		return nil, err
	}
	if we != nil {
		webErrs = we
		a.cleanup = append(a.cleanup, we.Flush)
	}
	api := httpapi.New(mux, httpapi.Deps{Apps: a.Apps, Config: a.Config, Pool: a.Pool, Auth: a.Auth, Users: a.Users, Policies: a.Policies, SSO: a.SSO, SigninWays: a.SigninWays, Kerberos: a.Kerberos, MailProv: a.MailProv, MailAdmin: a.MailAdmin, Teams: a.teams, Theming: a.themes, Push: a.Push, Files: a.Files, Mounts: a.Mounts, Jobs: a.Jobs, Photos: a.Photos, Immich: a.Immich, SavedPages: a.SavedPages, Content: a.Content, ContentFiles: a.ContentFiles, Signals: a.Signals, ReadAudit: a.ReadAudit, AppReports: a.AppReports, SCIM: a.SCIM, Shares: a.Shares, OCM: a.OCM, ELinks: a.ELinks, PIM: a.PIM, Mail: a.Mail,
		Spaces: a.Spaces, Moderation: a.Moderation, Tables: a.Tables, Forms: a.Forms, Archives: a.Archives, Links: a.Links, StarterFolders: a.StarterFolders, Notes: a.Notes, Deck: a.Deck, Appointments: a.Appointments, Interviews: a.Interviews, References: a.References, Dictate: dictate.New(a.Pool, a.Config.LiteLLM.URL, a.Config.LiteLLM.Key, a.Log),
		Reader: a.Reader, Office: a.Office, Proofing: proofing.New(a.Config.Office.LanguageToolURL), ProfileSigner: signerclient.New(a.Config.ProfileSigner.URL, a.Config.ProfileSigner.Secret), Dict: dict.New(a.Pool), Translate: translate.New(a.Config.Translate.URL), Copilot: a.Copilot, Digest: a.Digest, System: a.System, Mailer: a.Mailer, Backup: a.Backup, PersonalBackup: a.PersonalBackup, Passwords: a.Passwords, Talk: a.Talk, Invites: a.Invites, TalkBots: a.TalkBots, PDF: a.PDF, Watermarks: a.Watermarks, Signing: a.Signing, PDFTools: a.PDFTools, PDFNeeds: a.PDFNeeds, Pictures: a.Pictures, Documents: a.Documents, Compare: a.Compare, TypstPackages: a.TypstPackages, TypstLive: a.TypstLive, Notifications: a.notes, Hub: a.Hub, ScanWatch: a.ScanWatch, ClientErrors: webErrs, Log: a.Log,
		MailConsole: mailconsole.New(a.Config, a.KV),
		// One install asks for three things; a link is for a few people.
		InstallLimit:  publink.NewLimiterOf(a.KV, "applink", 60, publink.Window),
		PlugNmeet:     a.PlugNmeet,
		Conferences:   a.Conferences,
		BigBlueButton: a.BigBlueButton, MeetingSettings: a.MeetingSettings,
		Jitsi: a.Jitsi,
		Feed:  a.Feed, Draining: a.draining.Load, LookBack: a.LookBack})
	page, err := web.New(webFiles, func(r *http.Request) web.Page {
		b := api.BootFor(r)
		p := web.Page{Data: b, Theme: b.Theming}
		layout := api.HomeLayoutFor(r, b)
		switch {
		// Signed in at / is Home: the person's layout's chunk is linked in
		// the head, and its first screen's data is read after the head has
		// gone out, while the browser fetches the app.
		case layout != "":
			p.Preload = httpapi.HomePart(layout)
			p.Late = func() any {
				if h := api.HomeFor(r, b); h != nil {
					return h
				}
				return nil
			}
		// Nobody signed in, and not a public link's or a signer's page
		// (which load their own code): the sign-in page's chunk.
		case !b.SignedIn && b.Public == nil && b.ELink == nil && !strings.HasPrefix(r.URL.Path, "/sign/"):
			p.Preload = web.SignedOut
		// The Office editor's address: its screen's chunk with the page.
		case b.SignedIn && strings.HasPrefix(r.URL.Path, "/office/"):
			p.Preload = officeEditor
		}
		return p
	})
	if err != nil {
		return nil, err
	}
	// Earlier builds' files stay served (internal/web, keep.go): this
	// build's are copied to WEB_ASSETS_DIR before the first page goes out,
	// and a folder that cannot be written stops the start, since pages
	// already open would fail at their next step as if nothing were kept.
	if wa := a.Config.WebAssets; wa.Dir != "" {
		keep := web.Keep{Dir: wa.Dir, MaxAge: time.Duration(wa.Days) * 24 * time.Hour, MaxBytes: int64(wa.MB) << 20}
		kept, err := keep.Sync(webFiles, time.Now())
		if err != nil {
			return nil, err
		}
		page.Kept(kept)
		a.keepAssets = func() error {
			_, err := keep.Sync(webFiles, time.Now())
			return err
		}
	}
	// The Office editor's address connects to the engine ahead of the page
	// (docs/office-speed-capacity.md, section 8): on a distant line the
	// connection is a round trip or more before the editor's frame can ask
	// for anything there. The engine's origin comes from the cached
	// settings, so the hint costs no query.
	page.Hint(func(r *http.Request) []string {
		if a.Office == nil || !strings.HasPrefix(r.URL.Path, "/office/") {
			return nil
		}
		if o := a.Office.EngineOrigin(r.Context()); o != "" {
			return []string{"<" + o + ">; rel=preconnect"}
		}
		return nil
	})
	// WebDAV and the addresses the sync apps call (more specific than the
	// web app's catch-all, so they are never answered with its page).
	dav := webdav.New(webdav.Deps{Files: a.Files, Auth: a.Auth, Users: a.Users, Pool: a.Pool, Config: a.Config, Log: a.Log, ReadAudit: a.ReadAudit})
	dav.Extend(caldav.New(caldav.Deps{Apps: a.Apps, PIM: a.PIM, Pool: a.Pool, Config: a.Config, Log: a.Log}))
	// Shares by link, mail and federation, over WebDAV (the sync apps and
	// other servers read them here).
	mux.Handle("/public.php/", dav.Public(a.Shares))
	dav.Mount(mux)
	ocs.New(ocs.Deps{Config: a.Config, Auth: a.Auth, Users: a.Users, Files: a.Files, KV: a.KV, Log: a.Log, Theming: a.themes,
		Authenticate: dav.Authenticate, CookieName: httpapi.CookieName(a.Config)}).Mount(mux)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "ok", observe.Release())
	})
	mux.HandleFunc("GET /readyz", a.ready)
	// The mail reader's frame, with a policy of its own (internal/mailapp).
	mux.HandleFunc("GET /mail-frame", mailapp.ServeFrame)
	// Every method, so the more specific API catch-all below does not
	// conflict; the page itself answers only GET and HEAD.
	api.MountOCM(mux)
	// SCIM provisioning (internal/scim), more specific than the API's
	// catch-all.
	api.MountSCIM(mux)
	// The native apps' association files (passkeys and links).
	api.MountNativeApps(mux)
	a.Sched.Mount(mux)
	a.Appointments.Mount(mux)
	// Forms' fill pages (/p/f/<token>).
	api.MountForms(mux)
	// Spaces published to the web (/p/s/<token>).
	site.New(a.Spaces, a.Log, a.Config.Secure()).Mount(mux)
	mux.Handle("/", page)
	// Service workers left in browsers by what ran at this address before
	// Hearth: each is answered with a worker that removes itself.
	for _, path := range web.RetiredWorkers {
		mux.HandleFunc("GET "+path, web.ServeRetiredWorker)
	}
	// The internal API (Hearth Mail's channel, MailChannelHandler) has a
	// listener of its own: on the public one nothing is served below
	// /internal/, not even the web app's page.
	mux.HandleFunc("/internal/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"error":"not_found"}`)
	})
	// Anything else under the API's prefix is a JSON 404, not the web app.
	mux.HandleFunc(httpapi.Prefix+"/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"status":404,"code":"not_found","message":"Not found"}`)
	})
	routes := observe.Pattern(a.Apps.Gate(mux))
	if a.LookBack != nil {
		routes = lookBackGate(mux, routes)
	}
	return api.SecurityHeaders(api.Client(observe.HTTP(a.Log, api.NativeApps(page.MarkBuild(httpapi.Prefix+"/", routes))))), nil
}

// KeepAssets marks this build's web files as in use once a day and
// removes the ones past their time (internal/web, keep.go), until ctx
// ends: a server that runs for weeks keeps its own build's files fresh
// in a folder shared with other instances, and the folder within its
// size. Nothing to do when WEB_ASSETS_DIR is not set.
func (a *App) KeepAssets(ctx context.Context) {
	if a.keepAssets == nil {
		return
	}
	t := time.NewTicker(web.KeepEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := a.keepAssets(); err != nil {
				a.Log.Error("keeping the web app's files", "err", err)
			}
		}
	}
}

// MailChannelHandler is the internal API Hearth Mail calls
// (internal/mailchannel), for its own listener (INTERNAL_LISTEN); nil
// when the channel is not set up. It serves /internal/mail/ and nothing
// else: no web app, no public API, no health check.
func (a *App) MailChannelHandler() http.Handler {
	if !a.Config.MailChannel.Enabled() {
		return nil
	}
	return observe.HTTP(a.Log, mailchannel.New(mailchannel.Deps{Key: a.Config.MailChannel.Key, Mail: a.Mail, Calendars: a.PIM, Signin: a.Auth, Log: a.Log}))
}

// Drain starts a graceful stop: /readyz answers 503 from now on, so the
// load balancer (a Kubernetes Service) sends no new requests here, and the
// open event streams end, so their browsers reconnect to an instance that
// stays. Requests in flight carry on; the server's Shutdown waits for them.
func (a *App) Drain() {
	a.draining.Store(true)
	a.Hub.Shutdown()
}

// ready answers 200 when Postgres, Valkey, the file store and the event
// stream's subscription all answer: what a load balancer or deploy waits
// for.
func (a *App) ready(w http.ResponseWriter, r *http.Request) { a.answerReady(w, r, true) }

// answerReady is /readyz: the shared services, and with events the live
// event stream's subscription (only a process that serves tabs holds one).
func (a *App) answerReady(w http.ResponseWriter, r *http.Request, events bool) {
	if a.draining.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprintln(w, "draining")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	var problems []string
	if err := a.Pool.Ping(ctx); err != nil {
		problems = append(problems, "postgres")
	}
	if err := a.KV.Do(ctx, a.KV.B().Ping().Build()).Error(); err != nil {
		problems = append(problems, "valkey")
	}
	if _, err := a.store.Stat(ctx, ""); err != nil {
		problems = append(problems, "storage")
	}
	if events {
		if n, err := a.Hub.Subscribers(ctx); err != nil || n == 0 {
			problems = append(problems, "events")
		}
	}
	if len(problems) > 0 {
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprintln(w, "not ready:", strings.Join(problems, ", "))
		return
	}
	fmt.Fprintln(w, "ready")
}

// HealthHandler is all a jobs process serves (config.RoleJobs): /healthz
// for the container's check and /readyz for the deploy, which here asks
// for Postgres, Valkey and the file store but not the event stream (a
// jobs process publishes events and holds no tabs). Everything else is a
// 404: the web app and the API are web's.
func (a *App) HealthHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "ok", observe.Release())
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) { a.answerReady(w, r, false) })
	return mux
}

// registerTalkJobs gives the scheduler Talk's kinds. Called where Talk is
// made: registerJobs runs before it (a check of a.Talk there never held,
// so xkcd's daily refresh was never registered).
func (a *App) registerTalkJobs() {
	// xkcd's comics for Talk's /xkcd, refreshed daily from xkcd.com's own
	// JSON (internal/talk xkcd.go): the first run fetches the whole list at
	// four comics a second, newest first, and a run cut short by its
	// timeout is carried on the next day.
	a.Jobs.Register(jobs.Kind{Name: "talk.xkcd", Every: 24 * time.Hour, Timeout: 30 * time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		return a.Talk.XkcdRefresh(ctx)
	}})
	// Messages sent later: each released at its time by its own keyed
	// job, and a sweep each minute for one whose job was lost; the word
	// to a thread's people a little after a burst of replies
	// (internal/talk scheduled.go, threads.go).
	a.Jobs.Register(jobs.Kind{Name: talk.ReleaseKind, Timeout: time.Minute, Handler: a.Talk.ReleaseJob})
	// Sticker packs brought in from Telegram (internal/talk
	// stickersets.go): one pack at a time across instances, in the jobs
	// process; a person waits for it, so it is never held back as a
	// backlog is.
	a.Jobs.AddLane(jobs.Lane{Name: talk.StickerImportLane, Width: 1})
	a.Jobs.Register(jobs.Kind{Name: talk.StickerImportKind, Lane: talk.StickerImportLane, Timeout: talk.StickerImportTimeout,
		MaxAttempts: talk.StickerImportAttempts, Handler: a.Talk.StickerImportJob, OnFail: a.Talk.StickerImportFailed})
	// The Copilot's answers in Standard rooms (internal/talk standard.go),
	// and guests by link nobody has seen for a month (guests.go).
	// Talk's bots (internal/talkbots): a message to an outgoing bot, its
	// tries bounded and a failure in the audit log; a reminder due.
	a.Jobs.Register(jobs.Kind{Name: talkbots.DeliverKind, Timeout: time.Minute, MaxAttempts: talkbots.DeliverAttempts,
		Handler: a.TalkBots.DeliverJob, OnFail: a.TalkBots.DeliverFailed})
	a.Jobs.Register(jobs.Kind{Name: talkbots.RemindKind, Timeout: time.Minute, MaxAttempts: 3, Handler: a.TalkBots.RemindJob})
	a.Jobs.Register(jobs.Kind{Name: talk.CopilotKind, Timeout: 3 * time.Minute, MaxAttempts: 2, Handler: a.Talk.CopilotJob})
	a.Jobs.Register(jobs.Kind{Name: "talk.guests_gone", Every: 24 * time.Hour, Timeout: time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		_, err := a.Talk.GuestsGone(ctx)
		return err
	}})
	a.Jobs.Register(jobs.Kind{Name: talk.ReleaseDueKind, Every: time.Minute, Timeout: time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		n, err := a.Talk.ReleaseDue(ctx)
		if n > 0 {
			a.Log.InfoContext(ctx, "talk: late messages released by the sweep", "messages", n)
		}
		return err
	}})
	// Chats' messages whose time has come (internal/talk expiry.go).
	a.Jobs.Register(jobs.Kind{Name: talk.ExpireKind, Every: time.Minute, Timeout: 5 * time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		n, err := a.Talk.Expire(ctx)
		if n > 0 {
			a.Log.InfoContext(ctx, "talk: messages expired", "messages", n)
		}
		return err
	}})
	// Calls LiveKit has nobody in any more (a webhook lost, a caller's
	// page gone before it connected) ended each minute (calls.go).
	// Chats with other servers: what one of them has not heard yet
	// (internal/talk servers.go).
	a.Jobs.Register(jobs.Kind{Name: talk.FarSweepKind, Every: time.Minute, Timeout: 5 * time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		return a.Talk.FarSweep(ctx)
	}})
	a.Jobs.Register(jobs.Kind{Name: talk.CallSweepKind, Every: time.Minute, Timeout: time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		n, err := a.Talk.SweepCalls(ctx)
		if n > 0 {
			a.Log.InfoContext(ctx, "talk: calls nobody was in ended by the sweep", "calls", n)
		}
		return err
	}})
	// The recordings of Talk's calls (internal/talk recording.go), only
	// with a recorder set up.
	if a.Talk.RecorderOn() {
		a.Jobs.Register(jobs.Kind{Name: talk.RecordingsKind, Every: time.Minute, Timeout: recordingsJobTimeout, Handler: func(ctx context.Context, _ json.RawMessage) error {
			return a.RunCallRecordings(ctx)
		}})
		a.Jobs.Register(jobs.Kind{Name: talk.RecordingsForgetKind, Every: time.Hour, Timeout: time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
			return a.Talk.ForgetRecordings(ctx)
		}})
	}
	// LiveKit's SIP trunk and dispatch rule for phone dial-in kept as the
	// settings say, each minute (dialin.go): set up again after LiveKit's
	// Redis lost them, or removed until cleanup succeeds. Once off
	// with cleanup complete it asks LiveKit nothing. Only with calls set up.
	if a.Talk.CallsOn() {
		a.Jobs.Register(jobs.Kind{Name: talk.DialInSyncKind, Every: time.Minute, Timeout: time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
			return a.Talk.EnsureDialIn(ctx)
		}})
	}
	a.Jobs.Register(jobs.Kind{Name: talk.ThreadNotifyKind, Timeout: time.Minute, Handler: func(ctx context.Context, raw json.RawMessage) error {
		var p struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return jobs.Permanent(err)
		}
		return a.Talk.NotifyThread(ctx, p.Key)
	}})
}

// registerJobs gives the scheduler its kinds: the files' housekeeping,
// each recurring and aligned to its period. Other packages add theirs
// (share expiry, mail snooze) the same way.
func (a *App) registerJobs() {
	a.Jobs.Register(a.Jobs.PurgeKind())
	a.Jobs.AddLane(pictures.BatchLane)
	a.Jobs.Register(a.Pictures.BatchJob())
	// A co-edited .typ file written a moment after typing stops, as the
	// person whose change it was.
	a.Jobs.Register(a.TypstLive.FlushJob(func(ctx context.Context, id int64) (files.User, error) {
		u, err := a.Users.Get(ctx, id)
		return files.User{ID: u.ID, Username: u.Username, Guest: u.Kind == "guest"}, err
	}))
	// The package list of Typst Universe, fetched daily (and when an
	// admin asks, Administration, Typst packages). Archives are fetched
	// when a document first imports them.
	if a.TypstPackages.Enabled() {
		a.Jobs.Register(jobs.Kind{Name: "typst.packages_index", Every: 24 * time.Hour, Timeout: 5 * time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
			n, err := a.TypstPackages.RefreshIndex(ctx)
			if err == nil {
				a.Log.InfoContext(ctx, "typst packages: index fetched", "versions", n)
			}
			return err
		}})
	}
	a.Jobs.Register(jobs.Kind{Name: "files.trash_expiry", Every: time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		n, err := a.Files.ExpireTrash(ctx)
		if n > 0 {
			a.Log.InfoContext(ctx, "trash expired", "items", n)
		}
		return err
	}})
	// Presentations the Copilot makes: a lane of fixed width across
	// instances; a job stopped by a deploy is carried on by the next
	// instance from the state it kept (copilot/presentations.go).
	a.Jobs.AddLane(jobs.Lane{Name: copilot.SlidesLane, Width: copilot.SlidesLaneWidth})
	a.Jobs.Register(jobs.Kind{Name: copilot.PresentationKind, Lane: copilot.SlidesLane, Timeout: copilot.PresentationTimeout, MaxAttempts: 3,
		Handler: func(ctx context.Context, raw json.RawMessage) error { return a.Copilot.MakePresentation(ctx, raw) },
		OnFail:  func(ctx context.Context, raw json.RawMessage, err error) { a.Copilot.PresentationFailed(ctx, raw, err) }})
	// Replies the Copilot drafts as mail arrives, for those who asked it
	// to (copilot/drafts.go): the watcher tells, a lane of one drafts.
	a.Jobs.AddLane(jobs.Lane{Name: copilot.DraftsLane, Width: copilot.DraftsLaneWidth})
	a.Jobs.Register(jobs.Kind{Name: copilot.DraftKind, Lane: copilot.DraftsLane, Timeout: copilot.DraftTimeout, MaxAttempts: 2,
		Handler: func(ctx context.Context, raw json.RawMessage) error { return a.Copilot.DraftReply(ctx, raw) }})
	a.Jobs.Register(jobs.Kind{Name: "copilot.drafts_expiry", Every: time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		return a.Copilot.ExpireDrafts(ctx)
	}})
	// Uploads left unfinished: the web app's and the sync apps'
	// chunked uploads, and the sync API's sessions (idle for a day, or finished a
	// day ago).
	a.Jobs.Register(jobs.Kind{Name: "files.upload_expiry", Every: time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		_, uerr := a.Files.ExpireUploads(ctx)
		n, serr := a.Files.ExpireSessions(ctx)
		if n > 0 {
			a.Log.InfoContext(ctx, "files: upload sessions expired", "sessions", n)
		}
		return errors.Join(uerr, serr)
	}})
	// Operations a process died in the middle of are finished (docs/
	// sync-server.md section 4): at once by whoever next touches their
	// files, and here for the rest, also when it was another instance
	// that died. Staged bytes nobody will publish any more are removed.
	a.Jobs.Register(jobs.Kind{Name: "files.recover", Every: time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		n, err := a.Files.Recover(ctx)
		if n > 0 {
			a.Log.WarnContext(ctx, "files: unfinished operations finished", "operations", n)
		}
		return err
	}})
	a.Jobs.Register(jobs.Kind{Name: "files.staged_sweep", Every: 24 * time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		n, err := a.Files.SweepStaged(ctx)
		if n > 0 {
			a.Log.InfoContext(ctx, "files: staged bytes left behind removed", "files", n)
		}
		return err
	}})
	expire := func(ctx context.Context, _ json.RawMessage) error {
		_, err := a.Shares.ExpireDue(ctx)
		return err
	}
	a.Jobs.Register(jobs.Kind{Name: "shares.expire", Handler: expire})
	a.Jobs.Register(jobs.Kind{Name: "shares.expiry_sweep", Every: time.Hour, Handler: expire})
	a.Jobs.Register(jobs.Kind{Name: shares.TellKind, Timeout: time.Minute, MaxAttempts: shares.TellAttempts, Forget: true, Handler: func(ctx context.Context, raw json.RawMessage) error {
		var w shares.Word
		if err := json.Unmarshal(raw, &w); err != nil {
			return jobs.Permanent(err)
		}
		return a.Shares.Tell(ctx, w)
	}})
	// Sync-collection answers from the change log; a month of it is kept
	// (an older token means a full sync, as RFC 6578 allows).
	a.Jobs.Register(jobs.Kind{Name: "pim.changes_trim", Every: 24 * time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		_, err := a.PIM.TrimChanges(ctx, 30*24*time.Hour)
		return err
	}})
	// Encrypting or opening the files already in a folder when its
	// encryption changes, or after a move across its edge. Retried while
	// files are locked by someone.
	a.Jobs.Register(jobs.Kind{Name: "files.crypt_convert", Timeout: 6 * time.Hour, MaxAttempts: 50, Handler: func(ctx context.Context, raw json.RawMessage) error {
		var j files.ConvertJob
		if err := json.Unmarshal(raw, &j); err != nil {
			return jobs.Permanent(err)
		}
		return a.Files.Convert(ctx, j)
	}})
	a.Files.SetCryptJobs(func(ctx context.Context, j files.ConvertJob) error {
		_, err := a.Jobs.Enqueue(ctx, "files.crypt_convert", j.Key+":"+j.Path, j, time.Now())
		return err
	})
	// What was moved out of a storage and is still sealed under its key:
	// looked for everywhere before a deleted account's keys go, and once
	// after the update that queued it (migration 00316).
	a.Jobs.Register(jobs.Kind{Name: "files.crypt_keys", Timeout: 6 * time.Hour, MaxAttempts: 50, Handler: func(ctx context.Context, raw json.RawMessage) error {
		var j files.KeyJob
		if err := json.Unmarshal(raw, &j); err != nil {
			return jobs.Permanent(err)
		}
		return a.Files.SettleKeys(ctx, j)
	}})
	a.Files.SetKeyJobs(func(ctx context.Context, j files.KeyJob) error {
		_, err := a.Jobs.Enqueue(ctx, "files.crypt_keys", "owner:"+j.Owner, j, time.Now())
		return err
	})
	a.Jobs.Register(jobs.Kind{Name: "files.scan", Every: a.Config.Files.ScanEvery, Timeout: time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		return a.Files.ScanAll(ctx)
	}})
	// The sync feed's upkeep: content hashes for files that have none yet
	// (slowly, and not while the machine is busy; each run reads for at
	// most eight minutes and the next goes on), and removal markers older
	// than SYNC_GONE_DAYS (or acknowledged by every device) dropped.
	hasher := a.Files.NewHasher(a.Config.Files.SyncHashRate, nil)
	a.Jobs.Register(jobs.Kind{Name: "sync.hash_backfill", Every: 10 * time.Minute, Timeout: 10 * time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		run, err := hasher.Run(ctx, 8*time.Minute)
		if run.Files > 0 || run.Skipped > 0 {
			a.Log.InfoContext(ctx, "sync: content hashes found", "files", run.Files, "bytes", run.Bytes, "skipped", run.Skipped, "remaining", run.Remaining)
		}
		return err
	}})
	// Block transfer's manifests (docs/sync-api.md 21.9): files that
	// arrived whole are cut by content on job lanes of their own. Two
	// lanes, so that a manifest a device waits for never queues behind
	// the backlog nor takes its payload: the backlog (found every ten
	// minutes, in id order) runs one file at a time, pauses while the
	// machine is busy, as every lane's backlog does, and is read no faster
	// than the hash job reads; a manifest asked for runs at once, two at a
	// time, at full speed. Both are the same cut (files.CutFile), which
	// does nothing for a file that has its manifest. Manifests whose file
	// no longer has their content are swept daily.
	a.Jobs.AddLane(jobs.Lane{Name: laneCut, Width: 1})
	a.Jobs.AddLane(jobs.Lane{Name: laneCutNow, Width: 2})
	cut := func(rate int64) jobs.Handler {
		return func(ctx context.Context, raw json.RawMessage) error {
			var j cutJob
			if err := json.Unmarshal(raw, &j); err != nil {
				return jobs.Permanent(err)
			}
			return a.Files.CutFile(ctx, j.File, rate)
		}
	}
	a.Jobs.Register(jobs.Kind{Name: kindCut, Lane: laneCut, Forget: true, Timeout: 24 * time.Hour, Handler: cut(a.Config.Files.SyncHashRate)})
	a.Jobs.Register(jobs.Kind{Name: kindCutNow, Lane: laneCutNow, Forget: true, Timeout: 24 * time.Hour, Handler: cut(0)})
	a.Files.SetCutJobs(func(ctx context.Context, ids []int64, waiting bool) error {
		kind, priority := kindCut, jobs.PriorityBulk
		if waiting {
			kind, priority = kindCutNow, jobs.PriorityInteractive
		}
		items := make([]jobs.Batch, len(ids))
		for i, id := range ids {
			items[i] = jobs.Batch{Key: strconv.FormatInt(id, 10), Payload: cutJob{File: id}}
		}
		return a.Jobs.EnqueueMany(ctx, kind, priority, items)
	})
	a.Jobs.Register(jobs.Kind{Name: "sync.cut_backfill", Every: 10 * time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		n, err := a.Files.QueueUncut(ctx)
		if n > 0 {
			a.Log.InfoContext(ctx, "sync: files queued for their manifests", "files", n)
		}
		return err
	}})
	a.Jobs.Register(jobs.Kind{Name: "sync.manifest_sweep", Every: 24 * time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		n, err := a.Files.SweepManifests(ctx)
		if n > 0 {
			a.Log.InfoContext(ctx, "sync: manifests of contents no file has any more removed", "manifests", n)
		}
		return err
	}})
	// Daily: accounts deleted under a retention policy go once its kept
	// days have passed (users.Delete).
	a.Jobs.Register(jobs.Kind{Name: "users.finish_deletions", Every: 24 * time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		n, err := a.Users.FinishDeletions(ctx)
		if n > 0 {
			a.Log.InfoContext(ctx, "accounts deleted after their kept days", "accounts", n)
		}
		return err
	}})
	// Daily: guests with no sign-in for GUEST_IDLE_DAYS are switched off,
	// and whoever shares with them told.
	guestIdle := a.guestIdle
	a.Jobs.Register(jobs.Kind{Name: "users.idle_guests", Every: 24 * time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		n, err := a.Users.SwitchOffIdleGuests(ctx, guestIdle)
		if n > 0 {
			a.Log.InfoContext(ctx, "guests switched off after their idle days", "guests", n)
		}
		return err
	}})
	// Daily: sync devices unused past SYNC_TOKEN_IDLE_DAYS (or never
	// collected) are removed first, so their old acknowledgements do not
	// hold markers back; then the markers go.
	a.Jobs.Register(jobs.Kind{Name: "sync.gone_retention", Every: 24 * time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		if _, err := a.Auth.PruneSyncDevices(ctx); err != nil {
			return err
		}
		_, err := a.Feed.Prune(ctx)
		return err
	}})
}

// The cutting lanes and their kinds (block transfer's manifests): the
// backlog's, and the one for manifests a device waits for.
const (
	laneCut    = "blocks"
	kindCut    = "sync.cut"
	laneCutNow = "blocks-now"
	kindCutNow = "sync.cut_now"
)

// cutJob is one file to cut.
type cutJob struct {
	File int64 `json:"file"`
}

// previews adapts internal/preview to the files service, and lets at most a
// few previews be made at once: opening a folder of 200 new photos must not
// decode 200 images in parallel. Cached previews do not wait.
type previews struct {
	g     *preview.Generator
	slots chan struct{}
}

func (p *previews) Supported(mime string) bool { return p.g.Supported(mime) }

func (p *previews) Generate(ctx context.Context, mime string, src files.PreviewSource, maxW, maxH int) ([]byte, string, error) {
	select {
	case p.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
	defer func() { <-p.slots }()
	return p.g.Generate(ctx, mime, src, maxW, maxH)
}

// mailItems is new mail as a browser notification needs it: the sender's
// name (or address), subject, preview and mailbox.
func mailItems(mails []mailapp.NewMail) []push.MailItem {
	out := make([]push.MailItem, 0, len(mails))
	for _, m := range mails {
		it := push.MailItem{ID: m.ID, Subject: m.Subject, Preview: m.Preview, Mailbox: m.Mailbox}
		if m.From != nil {
			it.From = cmp.Or(m.From.Name, m.From.Email)
		}
		out = append(out, it)
	}
	return out
}

// openPush makes the phone push service with each platform that is set
// up (config.Push); a platform left out is off, as the service logs.
func openPush(c config.Push, pool *pgxpool.Pool, sessions *session.Store, themes *theming.Service, log *slog.Logger) (*push.Service, error) {
	d := push.Deps{Pool: pool, Sessions: sessions, Theming: themes, Log: log}
	if c.APNsKey != "" {
		a, err := push.NewAPNs(push.APNsConfig{Key: c.APNsKey, KeyID: c.APNsKeyID, TeamID: c.APNsTeamID, Topic: c.APNsTopic,
			VoIPTopic: c.APNsVoIPTopic})
		if err != nil {
			return nil, err
		}
		d.APNs = a
	}
	if c.FCMServiceAccount != "" {
		f, err := push.NewFCM(c.FCMServiceAccount)
		if err != nil {
			return nil, err
		}
		d.FCM = f
	}
	if c.WebPublicKey != "" {
		w, err := push.NewWeb(push.WebConfig{PublicKey: c.WebPublicKey, PrivateKey: c.WebPrivateKey, Subject: c.WebSubject,
			TestService: c.WebTestService})
		if err != nil {
			return nil, err
		}
		d.Web = w
	}
	return push.New(d), nil
}

// livekitOf is Talk's LiveKit from the settings; nil without calls.
func livekitOf(c config.Calls) *talk.LiveKit {
	if c.URL == "" {
		return nil
	}
	return &talk.LiveKit{URL: c.URL, APIURL: c.APIURL, Key: c.Key, Secret: c.Secret}
}

// recorderOf is LiveKit's recorder from the settings; nil without one.
func recorderOf(c config.Calls) *talk.Recorder {
	if c.RecordingsDir == "" {
		return nil
	}
	return &talk.Recorder{Dir: c.RecordingsDir, Max: c.RecordingsMax}
}
