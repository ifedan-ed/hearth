// Package config reads Hearth's settings from the environment, once, at
// start.
//
// Every setting is read here and nowhere else, with its default and its
// allowed range written next to it; the packages that need one are handed
// it. A wrong value stops the server at start with every mistake named at
// once, never a quiet fallback. docs/manual/admin/configuration.md lists the settings.
package config

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/apps"
	"hearth/internal/bigbluebutton"
	"hearth/internal/conferenceapi"
	"hearth/internal/nativeapp"
	"hearth/internal/telemetry"
)

// Config is every setting the server reads.
type Config struct {
	// HEARTH_ROLE: what this process of `hearth serve` does (Role): web
	// (requests, the live event stream, sync), jobs (every job lane and
	// timed job, the mail indexer; only a health listener) or all of it
	// (the default, for tests and small installs). docs/decisions.md,
	// "Web and jobs apart".
	Role Role
	// LISTEN: where the web app and the API are served, e.g. ":8080"; in
	// the role jobs, only /healthz and /readyz.
	Listen string
	// METRICS_LISTEN: where Prometheus scrapes /metrics, never the public
	// address. Empty: no metrics are served.
	MetricsListen string
	// GRAFANA_DASHBOARD_URL: the Grafana dashboard that watches this
	// Hearth, linked from Administration, System for anything older than
	// its last hour. Empty: no link.
	GrafanaDashboard string
	// PUBLIC_URL: the address people use, e.g. https://hearth.example.
	// It fixes the cookie's Secure flag, the passkeys' relying party and the
	// origin every changing request must come from. http is allowed only for
	// localhost (tests and development).
	PublicURL *url.URL
	// DATABASE_URL: Postgres.
	DatabaseURL string
	// DATABASE_MAX_CONNS: the pool's size (default 20).
	DatabaseMaxConns int32
	// VALKEY_URL: Valkey, e.g. redis://valkey:6379/0 (sessions, sign-in
	// throttling, the live event stream).
	ValkeyURL string
	// MASTER_KEY_FILE: a file holding 32 random bytes, hex or base64. It
	// seals secrets kept in the database (TOTP secrets now; chat and vault
	// keys later, decisions.md). Losing it loses those.
	MasterKey []byte
	// TRUSTED_PROXIES: comma-separated CIDRs whose X-Forwarded-For is
	// believed (Caddy). Empty: the connection's own address is the client.
	TrustedProxies []netip.Prefix

	Storage  Storage
	Files    Files
	Sessions Sessions
	Signin   Signin
	Errors   ErrorReports
	// Telemetry is what goes to an OpenTelemetry receiver (telemetry). Its
	// packages read OpenTelemetry's variables themselves; here it is only
	// decided which kinds are on.
	Telemetry telemetry.Signals
	Media     Media
	Scan      Scan
	Mail      Mail
	Mailboxes Mailboxes
	// MailChannel is the internal listener Hearth Mail calls
	// (INTERNAL_LISTEN, MAIL_SERVICE_KEY_FILE).
	MailChannel MailChannel
	LiteLLM     LiteLLM
	Qdrant      Qdrant
	Push        Push
	// ProfileSigner is the profile signer (cmd/hearth-signer).
	ProfileSigner ProfileSigner
	// MailConsole is Hearth Mail's admin console signed in through
	// Hearth (mailconsole.go).
	MailConsole MailConsole
	// NativeMinBuilds: NATIVE_MIN_BUILD_IOS (the iPhone and iPad app),
	// NATIVE_MIN_BUILD_MACOS and NATIVE_MIN_BUILD_ANDROID, the oldest
	// build of each native app the API still serves (default 0: any). An
	// older one is answered 426 app_update_required and shows "Update
	// Hearth" (internal/nativeapp).
	NativeMinBuilds nativeapp.MinBuilds
	// APP_RELEASES_DIR: the folder of Hearth's own native app builds,
	// written by the release script on the host and mounted read-only
	// (internal/appreleases: index.json, the updater's signed manifests,
	// the builds). Served through the API to signed-in people and to the
	// apps' updaters. Empty: no releases are served. An absolute path.
	AppReleasesDir string
	Federation     Federation
	Spaces         Spaces
	Office         Office
	PDF            PDF
	OCR            OCR
	Images         Images
	Typst          Typst
	Notes          Notes
	Literature     Literature
	Translate      Translate
	Passwords      Passwords
	Talk           Talk
	PlugNmeet      PlugNmeet
	Conferences    []conferenceapi.OAuthConfig `json:"-"`
	BigBlueButton  *bigbluebutton.Client       `json:"-"`
	Jitsi          Jitsi                       `json:"-"`
	// MeetingSources says where each meeting service's settings came
	// from (keys as MeetingSettings'): "env" for the deployment's,
	// "saved" for what an admin saved in Administration, Meetings
	// (ApplySavedMeetings); a service set up by neither is absent.
	MeetingSources map[string]string `json:"-"`
	Jobs           Jobs
	Photos         Photos
	// APPS_OFF: apps this server does not offer, by their ids
	// (internal/apps), separated by commas; default none. They cannot be
	// turned on in Administration, Apps.
	AppsOff   []string
	Immich    Immich
	WebAssets WebAssets
	Backup    Backup

	// MIGRATE_ON_START: apply database migrations when serving starts
	// (default true). Set false where a separate step runs `hearth migrate`
	// first (the Kubernetes migration Job). Either way is safe with several
	// instances: goose holds a Postgres advisory lock while migrating.
	MigrateOnStart bool
	// SHUTDOWN_SECONDS: on SIGTERM, how long requests in flight (uploads)
	// may take to finish before the process exits (default 30; 1 to 600).
	// The event streams are ended at once and /readyz answers 503.
	ShutdownGrace time.Duration
	// SCRATCH_DIR: a folder on disk of this process's own for its large
	// temporary files: the engines' job folders, a notes export or a
	// workbook while it is imported, OneNote's pages, OneDrive's spool
	// (internal/scratch). serve empties it of Hearth's leftovers at start,
	// so it must not be shared with another Hearth process. Empty: the
	// system's temporary folder, never emptied. Where /tmp is memory (a
	// tmpfs), set it, or those files count as the container's memory.
	ScratchDir string
	// LOG_LEVEL: debug, info (default), warn or error.
	LogLevel string
	// WEB_DIR: serve the web app from this folder instead of the copy built
	// into the binary; for working on the web app only. Empty: built in.
	WebDir string
}

// Role is which half of Hearth a serving process runs. One image, two
// containers on a server with background work to spare the people using
// it: web answers requests and runs no job at all; jobs runs every lane
// and timed job with its own memory cap and a lower processor priority,
// and serves no page or API. Both share Postgres, Valkey, the file store
// and Qdrant; jobs' live events reach web's tabs through Valkey.
type Role string

const (
	// RoleAll is both halves in one process.
	RoleAll Role = "all"
	// RoleWeb is requests and sync only.
	RoleWeb Role = "web"
	// RoleJobs is background work only.
	RoleJobs Role = "jobs"
)

// Web reports whether the role serves the web app, the API and sync.
func (r Role) Web() bool { return r == RoleAll || r == RoleWeb }

// Jobs reports whether the role runs the job runner (lanes and timed
// jobs) and the mail indexer.
func (r Role) Jobs() bool { return r == RoleAll || r == RoleJobs }

// Storage is where files are kept (internal/storage).
type Storage struct {
	// STORAGE: "local" (a folder) or "s3". No default: the choice decides
	// where people's files live.
	Kind string
	// STORAGE_DIR: the folder, with STORAGE=local.
	Dir string
	// S3_ENDPOINT (host:port), S3_REGION, S3_BUCKET, S3_PREFIX,
	// S3_ACCESS_KEY, S3_SECRET_KEY_FILE, S3_USE_SSL (default true),
	// S3_PATH_STYLE (default true, as MinIO wants): with STORAGE=s3.
	S3Endpoint  string
	S3Region    string
	S3Bucket    string
	S3Prefix    string
	S3AccessKey string
	S3SecretKey string
	S3UseSSL    bool
	S3PathStyle bool
}

// Files are the file system's own settings (internal/files).
type Files struct {
	// TRASH_DAYS: deleted items are kept this long (default 30, 1 to 3650).
	TrashDays int
	// MAX_VERSIONS: kept versions of one file at most, after the thinning
	// rules (default 50, 1 to 1000).
	MaxVersions int
	// EXTERNAL_LOCAL_ROOTS: comma-separated server folders under which
	// admins may mount "server folder" storage. Empty: none.
	LocalRoots []string
	// FILES_SCAN_MINUTES: how often people's files are compared with the
	// disk to pick up changes made outside Hearth (default 15, 1 to 1440).
	ScanEvery time.Duration
	// SYNC_GONE_DAYS: how long the sync feed keeps its removal markers; a
	// device away longer lists its folders again (default 90, 1 to 3650).
	SyncGoneDays int
	// SYNC_HASH_MB_PER_S: how fast the background job reads files that
	// have no content hash yet, in MB a second (default 16, 1 to 1000);
	// it also waits while the load average is four times the CPU count.
	// The cutting job reads its backlog (large files without a manifest
	// for block transfer) at the same rate.
	SyncHashRate int64
	// SYNC_TOKEN_IDLE_DAYS: a sync device that makes no request for this
	// long is disconnected (default 180, 0 to 3650; 0: never).
	SyncIdleDays int
	// GUEST_IDLE_DAYS: a guest (someone outside, invited by address) who
	// has not signed in for this long is switched off and whoever shared
	// with them told (default 180, 0 to 3650; 0: never).
	GuestIdleDays int
	// SYNC_RESTORE_GUARD: where the sync restore guard keeps its value
	// outside the database and the primary store, never in a backup and
	// never written by a restore (docs/sync-api.md 6.8; internal/changes
	// outside.go). folder (the default, the Compose install): the folder
	// SYNC_LINEAGE_DIR. kubernetes (a cluster): the ConfigMap
	// SYNC_RESTORE_GUARD_CONFIGMAP in the pod's own namespace, through
	// the cluster's API with the pod's service account. Each mode refuses
	// the other's setting. Lost, the value costs every sync device one
	// listing of each folder, never data.
	SyncRestoreGuard string
	// SYNC_LINEAGE_DIR: the guard's folder; required with folder, refused
	// with kubernetes.
	SyncLineageDir string
	// SYNC_RESTORE_GUARD_CONFIGMAP: the guard's ConfigMap's name; required
	// with kubernetes, refused with folder.
	SyncRestoreGuardConfigMap string
	// FILES_LINK_ALLOW_PRIVATE: let uploads from a link reach private and
	// loopback addresses (internal/linkfetch). Tests on one machine only;
	// never on a deployment.
	LinkAllowPrivate bool
	// EXTERNAL_OWN_ALLOW_PRIVATE: let people's own external storage and
	// personal backup targets be on private and loopback addresses
	// (external.OwnDialer). Tests on one machine only; never on a
	// deployment: storage on the local network is an administrator's
	// mount.
	OwnStorageAllowPrivate bool
}

// Sessions are browser sign-ins (internal/auth/session).
type Sessions struct {
	// SESSION_IDLE_HOURS: a session unused this long ends (default 168, a
	// week; 1 to 2160).
	Idle time.Duration
	// SESSION_MAX_DAYS: a session ends this long after sign-in however much
	// it is used (default 30; 1 to 365).
	Max time.Duration
	// CONFIRM_MINUTES: how long a password confirmation lasts for security
	// changes and admin actions (default 30; 1 to 1440).
	Confirm time.Duration
	// APP_SESSION_IDLE_DAYS: a phone app's sign-in unused this long ends
	// (default 180; 1 to 3650). Used, it never ends: apps have no overall
	// limit like SESSION_MAX_DAYS.
	AppIdle time.Duration
}

// Signin is the network ceiling of the one count of wrong tries
// (internal/auth/tries). Each account's own ladders are fixed, not
// settings; these bound how many wrong tries one network (an IPv4 address
// or an IPv6 /64) may make over all accounts, from its first wrong try: a
// high flood ceiling, never low enough to hold back a household.
type Signin struct {
	// SIGNIN_FAILURES_PER_IP: wrong tries per network in the window;
	// default 300, 1 to 10000 (a flood ceiling, not the guard).
	PerNetwork int
	// SIGNIN_WINDOW_MINUTES: the network's window; default 15, 1 to 1440.
	Window time.Duration
	// PASSWORD_HASHES_AT_ONCE: argon2 computations allowed at the same time
	// (each takes 64 MiB); default 4, 1 to 64.
	HashesAtOnce int
}

// ErrorReports go to GlitchTip (internal/observe). Off while the DSN is
// empty. The browser's reports come to Hearth first and are forwarded with
// the web DSN, which never reaches a browser.
type ErrorReports struct {
	// ERROR_REPORTS_SERVER_DSN, ERROR_REPORTS_WEB_DSN.
	ServerDSN string
	WebDSN    string
	// ERROR_REPORTS_ENVIRONMENT: default "production".
	Environment string
}

// Media is what previews may use (internal/preview).
type Media struct {
	// FFMPEG_PATH: the ffmpeg binary for video poster frames and video
	// stickers (the image ships /usr/local/bin/ffmpeg, a static build).
	// Empty: no video thumbnails. It only ever runs in the jail.
	FFmpegPath string
	// Jail is the jail program ffmpeg runs in (cmd/hearth-jail beside
	// Hearth's binary): not a setting.
	Jail string
}

// Scan is the virus scan on upload (internal/scan).
type Scan struct {
	// CLAMAV_ADDRESS: clamd's host:port. Empty: files are not scanned.
	Address string
	// CLAMAV_TIMEOUT_SECONDS: how long clamd may stay silent in a scan,
	// taking a chunk or giving its verdict (default 120; 5 to 3600).
	Timeout time.Duration
	// CLAMAV_RETRY_SECONDS: how long an upload waits for clamd when it
	// does not answer, before the upload is refused (default 60; 0 to
	// 600). It covers a signature reload (about 25 s) and a restart of
	// the clamd container (about 30 s) with room to spare; 0 refuses at
	// once. The file is never kept unscanned either way.
	RetryFor time.Duration
}

// Federation is sharing with people on other servers (Open Cloud Mesh,
// internal/shares).
type Federation struct {
	// FEDERATION: on (default) or off.
	Enabled bool
	// FEDERATION_ALLOW_INSECURE: true lets federation use http and private
	// addresses. Only for tests on one machine: on a real server it would
	// let a share to user@10.0.0.5 make Hearth call into its own network.
	// Default false.
	AllowInsecure bool
}

// Spaces are the Spaces module's settings (internal/spaces).
// Jobs is how background work behaves (internal/jobs, lanes.go).
type Jobs struct {
	// JOBS_PAUSE_MEMORY_PERCENT and JOBS_PAUSE_CPU_PERCENT: the backlog of
	// background lanes waits while the server's memory or processors are
	// this busy (default 80 and 90, the limits set for Maintainer's server).
	PauseMemory, PauseCPU int
	// JOBS_NIGHT_HOURS: the window where the backlog runs at its night
	// rate, "HH:MM-HH:MM" in JOBS_TIME_ZONE (default 01:00-07:00); empty:
	// no night rate.
	NightHours string
	// JOBS_TIME_ZONE: the zone of that window (default UTC).
	TimeZone *time.Location
}

// Backup is the server's own backup and people's personal backups
// (internal/backup; docs/operations.md, "Backups"). What is backed up where and when
// is set in Administration, Backups; these say what this deploy offers.
type Backup struct {
	// BACKUP_RESTIC: the restic program (the image has /usr/local/bin/
	// restic). Empty: the server's backup is off (personal backups do not
	// need it).
	Restic string
	// BACKUP_WORK_DIR: a folder on disk for restic's cache, the files of a
	// restore before they are put back, and the dumps of a backup that
	// goes to several places. Required with BACKUP_RESTIC.
	WorkDir string
	// BACKUP_LOCAL_ROOTS: comma-separated folders under which an admin may
	// keep a backup on this server's own disks ("Local folder"). Empty: no
	// local backups.
	LocalRoots []string
	// BACKUP_VAULTWARDEN_DIR: Passwords' Vaultwarden data folder, mounted
	// read-only, which the backup copies. Empty: left out (the page says
	// so).
	VaultwardenDir string
	// BACKUP_MAIL_DATABASE_URL_FILE: a file with the address of Hearth
	// Mail's PostgreSQL database (postgres://...), as a role that may only
	// read it. Set, the mail is backed up too; empty, the page says how.
	MailDatabaseURL string
	// BACKUP_THREADS: processors restic may use (default 2; 1 to 16).
	Threads int
	// BACKUP_TEST_DATABASE_URL: an empty database the weekly restore test
	// loads the backup into. Default empty: the test makes a database of
	// its own on the same server (DATABASE_URL's role needs CREATEDB) and
	// drops it after.
	TestDatabaseURL string
}

// AppsOff reads APPS_OFF: apps by their ids (internal/apps), separated by
// commas. Files, which every app stands on, cannot be among them.
func (r *reader) appsOff() []string {
	off := r.list("APPS_OFF")
	for _, id := range off {
		if !slices.Contains(apps.IDs(), id) {
			r.fail("APPS_OFF: %q is not an app that can be turned off (they are %s)", id, strings.Join(apps.IDs(), ", "))
		}
	}
	return off
}

// Photos is the Photos module (internal/photos, docs/photos.md).
type Photos struct {
	// PHOTOS: on or off (default on). Off leaves the module out whole.
	Enabled bool
	// PHOTOS_RATE_DAY and PHOTOS_RATE_NIGHT: how many backlog jobs a
	// minute each Photos lane may start, by day and in the night window
	// (default 60 and 600). What a person is waiting for is never capped
	// by these.
	RateDay, RateNight int
}

// WebAssets is where the web app's built files are kept from one release
// to the next (internal/web, keep.go): a page opened before a deploy goes
// on asking for the files of the build it came from, and they are served
// from here.
type WebAssets struct {
	// WEB_ASSETS_DIR: the folder, on a volume that outlives the container
	// and that every web instance shares. Empty keeps none: only this
	// build's own files are served, and a page opened before a deploy
	// loads itself again at its next step.
	Dir string
	// WEB_ASSETS_DAYS: how long a file no running build has is kept
	// (default 14). WEB_ASSETS_MB: the folder's size, past which the
	// oldest such files go first (default 1024).
	Days int
	MB   int
}

// Immich is people's own Immich, connected in Settings
// (internal/immichlive).
type Immich struct {
	// IMMICH_CACHE_DIR: where the web process keeps the thumbnails and
	// previews it fetched for the Immich picker (internal/immichlive
	// cache.go); empty keeps none on disk (the browser's cache still
	// holds them). IMMICH_CACHE_MB: its size (default 512).
	CacheDir string
	CacheMB  int
}

// Translate is the reader's Look up's translation of phrases
// (internal/translate).
type Translate struct {
	// LIBRETRANSLATE_URL: the LibreTranslate server Hearth asks, server
	// to server (http://libretranslate:5000 on live, on the network
	// site_translate). Empty: phrases are not translated, and Look up
	// says so; single words still come from the dictionaries.
	URL string
}

// Literature is how Hearth reaches PubMed, PMC and Crossref
// (internal/ncbi), for References and the Copilot. The services need no
// account; these settings are what NCBI and Crossref ask a client to send.
type Literature struct {
	// NCBI_TOOL: the program's name sent to NCBI (default hearth).
	Tool string
	// NCBI_EMAIL: the deployment's contact address sent to NCBI, a
	// generic one (never a person's). Empty: none is sent.
	Email string
	// NCBI_API_KEY_FILE: a file holding an NCBI API key, which raises the
	// limit from 3 to 10 requests a second. Empty: no key.
	APIKey string
	// CROSSREF_MAILTO: the contact address for Crossref's polite pool
	// (faster, more reliable DOI lookups), also sent to the other
	// services in the User-Agent. Empty: the public pool.
	CrossrefMailto string
	// OPENALEX_API_KEY_FILE: a file holding an OpenAlex API key, with
	// which References looks a DOI up by title for records that have
	// none. Empty: no title lookups (OpenAlex's keyless allowance is a
	// few requests a day per address).
	OpenAlexKey string
}

// Notes are Notes' settings (internal/notes).
type Notes struct {
	// NOTES_CLIP_ALLOW_PRIVATE: let the web clipper fetch pictures from
	// private and loopback addresses. Tests on one machine only; off, a
	// clipped page cannot make Hearth reach into its own network.
	ClipAllowPrivate bool
}

type Spaces struct {
	// SPACES_EMBED_HOSTS: comma-separated host names whose pages a space's
	// embed block may show (www.youtube.com, player.vimeo.com); a host also
	// allows the names below it. Each is added to the Content-Security-
	// Policy's frame-src. Empty (default): embeds are off.
	EmbedHosts []string
}

// Mailboxes are the mail app's settings (internal/mailapp): people's own
// mailboxes, which each sign in on their own.
type Mailboxes struct {
	// MAIL_LINK_THRESHOLD_MB: files larger than this go out as share links
	// instead of attachments (default 10; 1 to 1000).
	LinkThreshold int64
	// MAIL_GOOGLE_CLIENT_ID and MAIL_GOOGLE_CLIENT_SECRET_FILE: a Google
	// OAuth client for Gmail over IMAP (XOAUTH2). Empty: Gmail is added
	// with an app password.
	GoogleClientID, GoogleClientSecret string
	// MAIL_MICROSOFT_CLIENT_ID and MAIL_MICROSOFT_CLIENT_SECRET_FILE: the
	// same for Outlook and Microsoft 365.
	MicrosoftClientID, MicrosoftClientSecret string
	// MAIL_PRIVATE_SERVERS: the mail servers on the organisation's own
	// network that mailboxes may be on, by host name or address as people
	// type it, comma-separated (default: none). Mailboxes otherwise live
	// on the open internet only: an address someone types must not make
	// Hearth connect into its own network. TLS is required as everywhere.
	PrivateServers []string
	// MAIL_ALLOW_PRIVATE_SERVERS: let mailboxes live on private or
	// loopback addresses (default false). For tests on one machine only:
	// otherwise an address someone types could make Hearth connect into
	// its own network.
	AllowPrivate bool
	// MAIL_PROVISION_URL and MAIL_PROVISION_TOKEN_FILE: Hearth Mail's
	// address (its JMAP and management API) and an API key of one of its
	// admins, with which Hearth makes each new member's mailbox there
	// (internal/mailprov; docs/plans/organisations.md). Both or neither;
	// neither: mailboxes are connected by an admin (`hearth mail native`).
	ProvisionURL, ProvisionToken string
	// MAIL_GROUP_MAILBOXES: show a member the group mailboxes of their
	// mail server beside their own mailbox in Mail (default false). They
	// are the other accounts the mailbox's own sign-in may use, as its
	// JMAP session lists them (Hearth Mail: a group mailbox for its
	// members); nothing is stored for them in Hearth. Off, Mail shows
	// each person's own mailboxes only, as before.
	GroupMailboxes bool
}

// MailChannel is the channel Hearth Mail reaches Hearth by
// (internal/mailchannel; docs/mail-integration.md, section 2): a listener
// of its own on the private network, which serves /internal/mail/ and
// nothing else, and the key every request there carries. The public
// listener (LISTEN) never serves an /internal/ path.
type MailChannel struct {
	// INTERNAL_LISTEN: where the channel is served, an address with its
	// host, e.g. "172.30.81.2:8081" on a network only Hearth and Hearth
	// Mail join; never all interfaces, never an address published to the
	// internet. Empty: there is no channel.
	Listen string
	// MAIL_SERVICE_KEY_FILE: a file holding the shared key (32
	// characters or more), the same one Hearth Mail has as
	// HEARTH_MAIL_HEARTH_KEY_FILE. Both settings or neither.
	Key string
}

// Enabled reports whether the channel is served.
func (m MailChannel) Enabled() bool { return m.Listen != "" }

// PDF is Hearth's PDF engine, hearth-pdf (pdf/, internal/pdfengine): the
// PDF workspace's tools, signing and verifying.
type PDF struct {
	// PDF_ENGINE: the hearth-pdf program (the image ships
	// /usr/local/bin/hearth-pdf). Empty: the PDF tools are off; PDFs still
	// open in the viewer.
	Engine string
	// PDF_FONTS_DIR: the fonts the engine draws text beyond Western
	// European with in a visible signature (the signer's name in Yoruba,
	// Arabic, Chinese...): the image ships them with Typst's, in
	// /usr/local/share/typst/fonts. Empty: only Latin, Greek and Cyrillic
	// names are drawn (the engine's own Inter); others are refused.
	FontsDir string
	// PDF_SERVER_FONTS_DIR: complete faces this server may use for the
	// fonts PDFs name (the deploy points it at the Office core fonts:
	// Georgia, Times New Roman, Arial...). An edit to text whose PDF
	// embeds only a subset writes a letter the subset lacks in the
	// complete face of exactly that font. Empty: such a letter needs the
	// person's agreement to a stand-in face, as before.
	ServerFontsDir string
	// PDF_WORKERS: jobs at once (default 2, 1 to 32); more wait their turn.
	Workers int
	// PDF_TIMEOUT_SECONDS: one job's limit (default 300; 10 to 3600).
	Timeout time.Duration
	// PDF_MEMORY_MB: one job's memory (default 1536; 256 to 16384).
	MemoryMB int
	// Limiter is the jail program that sets the limits before the
	// engine starts (cmd/hearth-jail, as Typst.Jail): not a setting.
	Limiter string
	// PDF_TSA_URL: the RFC 3161 timestamp authority certificate signatures
	// are timestamped by (PAdES B-T and up). Empty: signatures carry the
	// signer's clock only and cannot be made long-term verifiable.
	TSA string
}

// OCR is the text recognition helper, hearth-ocr (ocr/, internal/
// ocrengine): PaddleOCR's PP-OCRv6 models on ONNX Runtime, for the
// content index's background recognition and the PDF workspace's
// Recognise text (decisions.md, "Text recognition on PP-OCR").
type OCR struct {
	// OCR_HELPER: the hearth-ocr program (the image ships
	// /usr/local/bin/hearth-ocr). Empty: no text recognition (scans and
	// pictures are not searchable by their words; Recognise text is off).
	Helper string
	// OCR_MODELS_DIR: its models, a folder of small and tiny (the image
	// ships /usr/local/share/hearth-ocr/models). Required with the helper.
	ModelsDir string
	// OCR_WORKERS: pages read at once for people waiting (Recognise
	// text; default 2, 1 to 16). The background has one of its own.
	Workers int
	// OCR_THREADS: cores one reading may use (default 2, 1 to 16).
	Threads int
	// OCR_TIMEOUT_SECONDS: one reading's limit (default 300; 10 to 3600).
	Timeout time.Duration
	// OCR_MEMORY_MB: one reading's memory (default 2048; 512 to 16384).
	// A page takes about 1 GB with the small model, 0.5 GB with tiny
	// (docs/performance.md, "Text recognition").
	MemoryMB int
	// OCR_TINY_MEMORY_PERCENT and OCR_TINY_CPU_PERCENT: at or above
	// either (this container's memory against its limit, its processor
	// time against its quota), pages are read with the tiny model, half
	// the memory and twice as fast (defaults 65 and 70; 1 to 100).
	TinyMemoryPercent, TinyCPUPercent int
	// Limiter is the jail program that sets the limits before the
	// helper starts (cmd/hearth-jail, as PDF.Limiter): not a setting.
	Limiter string
	// OCR_PROVIDER: what reads every scan and picture (the content
	// index, Recognise text, and so Fill & Sign's places on scans):
	//   - local (the default): the helper above (OCR_HELPER; without it
	//     nothing is read, as before);
	//   - google-vision: Cloud Vision's DOCUMENT_TEXT_DETECTION, called
	//     directly with the key in GOOGLE_VISION_API_KEY_FILE (required);
	//     words come with their boxes, as the helper's;
	//   - mistral: Mistral OCR through the LiteLLM proxy (LITELLM_URL
	//     required; model mistral-ocr there), text only: Recognise text
	//     lays a page's text as one block and Fill & Sign finds nothing
	//     on scans.
	// No other is tried when the one named fails, and one missing what it
	// needs stops the start.
	Provider string
	// GOOGLE_VISION_API_KEY_FILE: Cloud Vision's API key, for
	// google-vision.
	GoogleVisionKey string
}

// The OCR_PROVIDER values.
const (
	OCRLocal        = "local"
	OCRGoogleVision = "google-vision"
	OCRMistral      = "mistral"
)

// Images is Hearth's picture engine, hearth-image (imageops/,
// internal/imageops): thumbnails of every picture kind, the editor, batch
// actions and the SVG tools.
type Images struct {
	// IMAGE_ENGINE: the hearth-image program (the image ships
	// /usr/local/bin/hearth-image). Empty: picture tools are off; pictures
	// show as the browser can, with no thumbnails.
	Engine string
	// IMAGE_WORKERS: jobs at once (default 4, 1 to 64).
	Workers int
	// IMAGE_THREADS: cores one job may use (default 2, 1 to 16).
	Threads int
	// IMAGE_TIMEOUT_SECONDS: one job's limit (default 120; 5 to 3600).
	Timeout time.Duration
	// IMAGE_MEMORY_MB: one job's memory (default 3072; 256 to 32768).
	// A 100-megapixel picture needs about 2 GB while edited.
	MemoryMB int
	// Limiter is the jail program that sets the limits before the
	// engine starts (cmd/hearth-jail, as Typst.Jail): not a setting.
	Limiter string
	// IMAGE_MAX_MEGAPIXELS: the largest picture read (default 100; 1 to
	// 1000), checked from its header before decoding.
	MaxMegapixels int
	// IMAGE_MAX_INPUT_MB: the largest picture file read (default 256; 1
	// to 4096).
	MaxInputMB int
}

// Typst is the Typst compiler on the server (internal/typst): export of
// .typ documents and Markdown files to PDF. Every compile is confined
// (no network, its own folder and the fonts only) and held to the limits
// below; a refusal names the limit.
type Typst struct {
	// TYPST_ENGINE: the typst program (the image ships
	// /usr/local/bin/typst). Empty: no export to PDF; the browser's
	// preview of .typ files still works.
	Engine string
	// TYPST_FONTS: the bundled fonts (the image ships
	// /usr/local/share/typst/fonts); required with TYPST_ENGINE. The only
	// fonts a document sees, the same the browser's preview uses.
	Fonts string
	// Jail is the jail program every compile runs in (cmd/hearth-jail):
	// not a setting. It is always hearth-jail beside Hearth's own binary
	// (the image has /hearth and /hearth-jail); typst.New refuses to
	// start when it is missing. Tests set it to the one they build.
	Jail string
	// TYPST_WORKERS: compiles at once (default 2, 1 to 32).
	Workers int
	// TYPST_WAIT_SECONDS: how long a compile waits for one of them before
	// it is refused as busy (default 10; 1 to 300).
	Wait time.Duration
	// TYPST_THREADS: threads one compile uses (default 2, 1 to 16).
	Threads int
	// TYPST_TIMEOUT_SECONDS: one compile's limit (default 60; 5 to 600).
	Timeout time.Duration
	// TYPST_MEMORY_MB: one compile's memory (default 1536; 128 to 16384).
	MemoryMB int
	// TYPST_MAX_INPUT_MB: a document and the files it uses (default 64;
	// 1 to 1024).
	MaxInputMB int
	// TYPST_MAX_FILES: files one document may use (default 500; 1 to
	// 10000).
	MaxFiles int
	// TYPST_MAX_OUTPUT_MB: the largest PDF (default 100; 1 to 2048).
	MaxOutputMB int
	// TYPST_PACKAGES: the folder of Hearth's mirror of Typst Universe
	// (internal/typstpkg). Empty: packages are off (an import says so).
	Packages string
	// TYPST_PACKAGES_URL: the registry the mirror fetches from
	// (https://packages.typst.org); required with TYPST_PACKAGES.
	PackagesURL string
	// TYPST_SHARED_FONTS: the folder of fonts for everyone an admin adds
	// (Administration, Typst packages and fonts). Empty: none.
	SharedFonts string
	// TYPST_PACKAGE_MAX_MB: the largest package archive fetched (default
	// 100; 1 to 1024); a package may hold four times that unpacked.
	PackageMaxMB int
}

// Office is what the office engines need from the deploy (the engine, its
// addresses and the rest are admin settings in the database,
// internal/office).
type Office struct {
	// OFFICE_ENGINE_KEY: the secret the engine's server presents to
	// Hearth's assistant gateway (its aiSettings provider key), at least 32
	// characters; in the deploy's .env, as API keys are. Empty: the gateway
	// refuses everything and the assistant cannot be used.
	EngineKey string
	// OFFICE_SHARED_DIR: the folder shared with the Hearth Office
	// container, where Hearth writes the editor's theme files and the
	// admins' extra fonts. Empty: neither is written.
	SharedDir string
	// LANGUAGETOOL_URL: Hearth's own LanguageTool server (deploy/
	// languagetool), which checks spelling and grammar for the Office
	// editor's add-in through Hearth (internal/proofing). Empty: no
	// checking, and the add-in says so.
	LanguageToolURL string
	// OFFICE_JWT_SECRET: Hearth Office's JWT secret (the engine's
	// JWT_SECRET, the same value), which signs Hearth's conversions of
	// office files to PDF (internal/office, convert.go); at least 32
	// characters, in the deploy's .env. Empty: Hearth Office does not
	// convert to PDF.
	JWTSecret string
}

// Passwords is Hearth's Vaultwarden (internal/passwords). The first three
// are all or nothing: with none of them, Passwords is not offered.
type Passwords struct {
	// VAULTWARDEN_URL: where Hearth reaches it, on the private network
	// (http://hearth-vaultwarden).
	URL string
	// VAULTWARDEN_ADMIN_TOKEN_FILE: its admin token in plain (Vaultwarden
	// itself keeps only the Argon2 hash), for making and deleting accounts.
	AdminToken string
	// VAULTWARDEN_EMAIL_DOMAIN: accounts' sign-in names are
	// <username>@<this> (no mail is sent to them).
	EmailDomain string
	// VAULTWARDEN_PUBLIC_URL: where Bitwarden's own apps reach the same
	// server (https://vault.example), shown in Passwords settings;
	// security keys are added on it. Empty: Vaultwarden is reachable only
	// through Hearth.
	PublicURL string
}

// Talk is Hearth's chat (internal/talk; docs/plans/talk.md).
type Talk struct {
	// TALK: true offers Talk (the app shows only then); false (the
	// default) leaves it out entirely.
	Enabled bool
	// TALK_SEALED_COPY_DEFAULT: true or false, required with TALK=true:
	// whether a new Talk account keeps the sealed copy of its unlock key,
	// so any sign-in opens the person's messages with nothing asked
	// (decisions.md, "Talk: the server, the keys and the threat model").
	SealedCopyDefault bool
	// GIPHY_API_KEY: GIPHY's key for GIFs and stickers in Talk's picker
	// (optional; without it the admins' GIF switch cannot be turned on).
	// GIPHY's rules have the browser search and load GIPHY itself, so the
	// key is handed to the browser and the page allows GIPHY's hosts
	// (decisions.md, "Talk: GIFs, stickers and xkcd"). A beta key is
	// limited to 100 calls an hour; a production key is GIPHY's to grant.
	GiphyKey string
	// TELEGRAM_BOT_TOKEN: a Telegram bot's token (optional; from
	// @BotFather). With it people can add sticker packs from Telegram in
	// Talk's picker: the server reads the pack through Telegram's Bot API
	// with this token and keeps its own converted copy (decisions.md,
	// "Talk: sticker packs from Telegram"). Without it no import is
	// offered. The token never leaves the server.
	TelegramToken string
	// TELEGRAM_API_URL: the Bot API server (default
	// https://api.telegram.org); another address only for a Bot API
	// server run by the admins themselves.
	TelegramAPI string
	// Calls: Hearth's own LiveKit for voice and video calls; zero (no
	// CALLS_LIVEKIT_URL) is no calls.
	Calls Calls
}

// Calls is the LiveKit server of Talk's calls (docs/plans/talk.md,
// section 6): one of Hearth's own, never Matrix's.
type Calls struct {
	// CALLS_LIVEKIT_URL: where browsers reach LiveKit (wss://...); it
	// joins the page's connect-src. Empty: Talk has no calls.
	URL string
	// CALLS_LIVEKIT_API_URL: where Hearth reaches LiveKit's API (http or
	// https), to take someone out of a call. Required with the URL.
	APIURL string
	// CALLS_LIVEKIT_KEY and CALLS_LIVEKIT_SECRET: the API key pair LiveKit
	// runs with (its LIVEKIT_KEYS), which signs room tokens and LiveKit's
	// webhooks. Required with the URL; the secret at least 32 characters.
	Key    string
	Secret string
	// CALLS_RECORDINGS_DIR: the folder LiveKit's recorder (Egress) writes
	// recordings in, which Hearth reaches at the same path. Empty: Talk's
	// calls are not recorded.
	RecordingsDir string
	// CALLS_RECORDINGS_MAX: how many calls are recorded at the same time.
	RecordingsMax int
}

// Enabled says whether Passwords is set up.
func (p Passwords) Enabled() bool { return p.URL != "" }

// LiteLLM is the model proxy every model call goes through (search by
// meaning, Dictate). Both or neither: without it, the parts that need a
// model are not offered.
type LiteLLM struct {
	// LITELLM_URL and LITELLM_KEY_FILE: the proxy's address and a key for
	// Hearth (never limited to a model list; Hearth picks models by their
	// /model/info mode).
	URL, Key string
	// COPILOT_WEB_ALLOW_PRIVATE: let the Copilot's web reading fetch
	// pages from private and loopback addresses. Tests on one machine
	// only; off, a page or a mail cannot make the Copilot reach into
	// Hearth's own network.
	WebAllowPrivate bool
}

// Enabled says whether a model proxy is set up.
func (l LiteLLM) Enabled() bool { return l.URL != "" }

// Qdrant is Hearth's own vector store, shared by mail search by meaning
// and the content index (internal/vectors). Both or neither: without it,
// neither searches by meaning.
type Qdrant struct {
	// QDRANT_URL and QDRANT_API_KEY_FILE.
	URL, Key string
}

// Enabled says whether a vector store is set up.
func (q Qdrant) Enabled() bool { return q.URL != "" }

// ProfileSigner is Hearth's profile signer (cmd/hearth-signer,
// internal/signer), a service of its own that holds the key which signs
// the native apps' contacts and calendars profile, so Hearth never does.
// Both or neither: without it the profile is served unsigned.
type ProfileSigner struct {
	// SIGNER_URL: the signer's address on an internal network, e.g.
	// http://hearth-signer:8090.
	URL string
	// SIGNER_SECRET_FILE: the secret shared with the signer (32
	// characters or more).
	Secret string
}

// Push is sending notifications to the phone app (internal/push), per
// platform and all or nothing for each: a platform with none of its
// settings is off (said once in the log at start); one half set fails at
// start.
type Push struct {
	// PUSH_APNS_KEY_FILE (the team's .p8 key, PEM), PUSH_APNS_KEY_ID,
	// PUSH_APNS_TEAM_ID and PUSH_APNS_TOPIC (the app's bundle ID): Apple's
	// push service, sent to directly.
	APNsKey, APNsKeyID, APNsTeamID, APNsTopic string
	// PUSH_APNS_VOIP_TOPIC: Hearth Talk's VoIP topic (its bundle ID and
	// ".voip", com.maintainer.hearth.talk.voip), which calls ring closed
	// iPhones on; empty: calls ring only an open app. Needs the APNs key.
	APNsVoIPTopic string
	// PUSH_FCM_SERVICE_ACCOUNT_FILE: a Google service account's JSON key
	// for Firebase Cloud Messaging (Android).
	FCMServiceAccount string
	// PUSH_WEB_VAPID_PUBLIC_KEY, PUSH_WEB_VAPID_PRIVATE_KEY (base64url, a
	// P-256 pair) and PUSH_WEB_VAPID_SUBJECT (a mailto: or https: address
	// the push services can reach the sender at): browsers' Web Push
	// (internal/push web.go). All or none.
	WebPublicKey, WebPrivateKey, WebSubject string
	// PUSH_WEB_TEST_SERVICE: an http origin the browser tests' stand-in
	// push service listens on, allowed beside the browsers' own push
	// services. For tests only.
	WebTestService string
}

// Mail is how Hearth sends email (internal/mail): share by mail. All of
// MAIL_* empty: mail is off. Any of them set: host, port, TLS and sender
// are required, so a half-written setup fails at start.
type Mail struct {
	// MAIL_SMTP_HOST, MAIL_SMTP_PORT.
	Host string
	Port int
	// MAIL_SMTP_USERNAME and MAIL_SMTP_PASSWORD_FILE (Cloudflare: user
	// api_token, the password file holding an email-sending API token).
	Username string
	Password string
	// MAIL_SMTP_TLS: tls (from the first byte, port 465), starttls, or none
	// (only for a relay on localhost).
	TLS string
	// MAIL_FROM: the sender address; MAIL_FROM_NAME: its name (default
	// "Hearth Suite").
	From     string
	FromName string
}

// Enabled reports whether mail is configured.
func (m Mail) Enabled() bool { return m.Host != "" }

// Load reads the process environment.
func Load() (*Config, error) { return load(os.Getenv, os.ReadFile) }

// load reads from get (the environment) and readFile (for *_FILE
// settings), so tests can hand in their own.
func load(get func(string) string, readFile func(string) ([]byte, error)) (*Config, error) {
	r := &reader{get: get, readFile: readFile}
	c := &Config{
		Role:             Role(r.oneOf("HEARTH_ROLE", string(RoleAll), string(RoleAll), string(RoleWeb), string(RoleJobs))),
		Listen:           r.str("LISTEN", ":8080"),
		MetricsListen:    r.str("METRICS_LISTEN", ""),
		GrafanaDashboard: r.str("GRAFANA_DASHBOARD_URL", ""),
		DatabaseURL:      r.required("DATABASE_URL"),
		DatabaseMaxConns: int32(r.int("DATABASE_MAX_CONNS", 20, 2, 500)),
		ValkeyURL:        r.required("VALKEY_URL"),
		LogLevel:         r.oneOf("LOG_LEVEL", "info", "debug", "info", "warn", "error"),
		MigrateOnStart:   r.bool("MIGRATE_ON_START", true),
		ShutdownGrace:    time.Duration(r.int("SHUTDOWN_SECONDS", 30, 1, 600)) * time.Second,
		WebDir:           r.str("WEB_DIR", ""),
		ScratchDir:       r.str("SCRATCH_DIR", ""),
	}
	c.PublicURL = r.publicURL("PUBLIC_URL")
	c.MasterKey = r.key("MASTER_KEY_FILE")
	c.TrustedProxies = r.prefixes("TRUSTED_PROXIES")
	c.Storage = r.storage()
	c.Files = Files{
		TrashDays:              r.int("TRASH_DAYS", 30, 1, 3650),
		MaxVersions:            r.int("MAX_VERSIONS", 50, 1, 1000),
		ScanEvery:              time.Duration(r.int("FILES_SCAN_MINUTES", 15, 1, 1440)) * time.Minute,
		LocalRoots:             r.list("EXTERNAL_LOCAL_ROOTS"),
		SyncGoneDays:           r.int("SYNC_GONE_DAYS", 90, 1, 3650),
		SyncHashRate:           int64(r.int("SYNC_HASH_MB_PER_S", 16, 1, 1000)) << 20,
		SyncIdleDays:           r.int("SYNC_TOKEN_IDLE_DAYS", 180, 0, 3650),
		GuestIdleDays:          r.int("GUEST_IDLE_DAYS", 180, 0, 3650),
		LinkAllowPrivate:       r.bool("FILES_LINK_ALLOW_PRIVATE", false),
		OwnStorageAllowPrivate: r.bool("EXTERNAL_OWN_ALLOW_PRIVATE", false),
	}
	c.Files.SyncRestoreGuard, c.Files.SyncLineageDir, c.Files.SyncRestoreGuardConfigMap = r.restoreGuard()
	c.Sessions = Sessions{
		Idle:    time.Duration(r.int("SESSION_IDLE_HOURS", 168, 1, 2160)) * time.Hour,
		Max:     time.Duration(r.int("SESSION_MAX_DAYS", 30, 1, 365)) * 24 * time.Hour,
		Confirm: time.Duration(r.int("CONFIRM_MINUTES", 30, 1, 1440)) * time.Minute,
		AppIdle: time.Duration(r.int("APP_SESSION_IDLE_DAYS", 180, 1, 3650)) * 24 * time.Hour,
	}
	c.Signin = Signin{
		PerNetwork:   r.int("SIGNIN_FAILURES_PER_IP", 300, 1, 10000),
		Window:       time.Duration(r.int("SIGNIN_WINDOW_MINUTES", 15, 1, 1440)) * time.Minute,
		HashesAtOnce: r.int("PASSWORD_HASHES_AT_ONCE", 4, 1, 64),
	}
	c.Errors = ErrorReports{
		ServerDSN:   r.str("ERROR_REPORTS_SERVER_DSN", ""),
		WebDSN:      r.str("ERROR_REPORTS_WEB_DSN", ""),
		Environment: r.str("ERROR_REPORTS_ENVIRONMENT", "production"),
	}
	all := r.receiver("OTEL_EXPORTER_OTLP_ENDPOINT")
	c.Telemetry = telemetry.Signals{
		Traces:  r.oneOf("OTEL_TRACES_EXPORTER", "otlp", "otlp", "none") == "otlp" && (r.receiver("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") || all),
		Logs:    r.oneOf("OTEL_LOGS_EXPORTER", "otlp", "otlp", "none") == "otlp" && (r.receiver("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT") || all),
		Metrics: r.oneOf("OTEL_METRICS_EXPORTER", "otlp", "otlp", "none") == "otlp" && (r.receiver("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT") || all),
	}
	c.Media = Media{FFmpegPath: r.str("FFMPEG_PATH", "")}
	c.Scan = Scan{
		Address:  r.hostPort("CLAMAV_ADDRESS"),
		Timeout:  time.Duration(r.int("CLAMAV_TIMEOUT_SECONDS", 120, 5, 3600)) * time.Second,
		RetryFor: time.Duration(r.int("CLAMAV_RETRY_SECONDS", 60, 0, 600)) * time.Second,
	}
	c.Mail = r.mail()
	c.Mailboxes = r.mailboxes()
	c.MailChannel = r.mailChannel(c.Listen, c.MetricsListen)
	c.MailConsole = r.mailConsole(c.PublicURL)
	c.LiteLLM = r.litellm()
	c.Qdrant = r.qdrant()
	c.ProfileSigner = r.profileSigner()
	c.Push = r.push()
	c.NativeMinBuilds = nativeapp.MinBuilds{
		IOS:     r.int("NATIVE_MIN_BUILD_IOS", 0, 0, 1<<31-1),
		MacOS:   r.int("NATIVE_MIN_BUILD_MACOS", 0, 0, 1<<31-1),
		Android: r.int("NATIVE_MIN_BUILD_ANDROID", 0, 0, 1<<31-1),
	}
	if c.AppReleasesDir = r.str("APP_RELEASES_DIR", ""); c.AppReleasesDir != "" && !strings.HasPrefix(c.AppReleasesDir, "/") {
		r.fail("APP_RELEASES_DIR: an absolute path")
	}
	c.Office = Office{EngineKey: r.str("OFFICE_ENGINE_KEY", ""), SharedDir: r.str("OFFICE_SHARED_DIR", ""), LanguageToolURL: r.str("LANGUAGETOOL_URL", ""), JWTSecret: r.str("OFFICE_JWT_SECRET", "")}
	if u := c.Office.LanguageToolURL; u != "" && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		r.fail("LANGUAGETOOL_URL: an http or https address")
	}
	if k := c.Office.EngineKey; k != "" && len(k) < 32 {
		r.fail("OFFICE_ENGINE_KEY: at least 32 characters")
	}
	if k := c.Office.JWTSecret; k != "" && len(k) < 32 {
		r.fail("OFFICE_JWT_SECRET: at least 32 characters")
	}
	c.Federation = Federation{
		Enabled:       r.oneOf("FEDERATION", "on", "on", "off") == "on",
		AllowInsecure: r.bool("FEDERATION_ALLOW_INSECURE", false),
	}
	c.Spaces = Spaces{EmbedHosts: r.hosts("SPACES_EMBED_HOSTS")}
	c.PDF = PDF{
		Engine:         r.str("PDF_ENGINE", ""),
		FontsDir:       r.str("PDF_FONTS_DIR", ""),
		ServerFontsDir: r.str("PDF_SERVER_FONTS_DIR", ""),
		Workers:        r.int("PDF_WORKERS", 2, 1, 32),
		Timeout:        time.Duration(r.int("PDF_TIMEOUT_SECONDS", 300, 10, 3600)) * time.Second,
		MemoryMB:       r.int("PDF_MEMORY_MB", 1536, 256, 16384),
		TSA:            r.str("PDF_TSA_URL", ""),
	}
	c.OCR = OCR{
		Helper:            r.str("OCR_HELPER", ""),
		ModelsDir:         r.str("OCR_MODELS_DIR", ""),
		Workers:           r.int("OCR_WORKERS", 2, 1, 16),
		Threads:           r.int("OCR_THREADS", 2, 1, 16),
		Timeout:           time.Duration(r.int("OCR_TIMEOUT_SECONDS", 300, 10, 3600)) * time.Second,
		MemoryMB:          r.int("OCR_MEMORY_MB", 2048, 512, 16384),
		TinyMemoryPercent: r.int("OCR_TINY_MEMORY_PERCENT", 65, 1, 100),
		TinyCPUPercent:    r.int("OCR_TINY_CPU_PERCENT", 70, 1, 100),
	}
	if c.OCR.Helper != "" && c.OCR.ModelsDir == "" {
		r.fail("OCR_MODELS_DIR: required with OCR_HELPER")
	}
	switch c.OCR.Provider = r.str("OCR_PROVIDER", OCRLocal); c.OCR.Provider {
	case OCRLocal:
	case OCRGoogleVision:
		if r.str("GOOGLE_VISION_API_KEY_FILE", "") == "" {
			r.fail("GOOGLE_VISION_API_KEY_FILE: required with OCR_PROVIDER=google-vision")
		} else {
			c.OCR.GoogleVisionKey = r.secretFile("GOOGLE_VISION_API_KEY_FILE")
		}
	case OCRMistral:
		if !c.LiteLLM.Enabled() {
			r.fail("LITELLM_URL: required with OCR_PROVIDER=mistral (Mistral OCR is called through the LiteLLM proxy)")
		}
	default:
		r.fail("OCR_PROVIDER: %q is none of local, google-vision, mistral", c.OCR.Provider)
	}
	c.Images = Images{
		Engine:        r.str("IMAGE_ENGINE", ""),
		Workers:       r.int("IMAGE_WORKERS", 4, 1, 64),
		Threads:       r.int("IMAGE_THREADS", 2, 1, 16),
		Timeout:       time.Duration(r.int("IMAGE_TIMEOUT_SECONDS", 120, 5, 3600)) * time.Second,
		MemoryMB:      r.int("IMAGE_MEMORY_MB", 3072, 256, 32768),
		MaxMegapixels: r.int("IMAGE_MAX_MEGAPIXELS", 100, 1, 1000),
		MaxInputMB:    r.int("IMAGE_MAX_INPUT_MB", 256, 1, 4096),
	}
	c.Typst = Typst{
		Engine:       r.str("TYPST_ENGINE", ""),
		Fonts:        r.str("TYPST_FONTS", ""),
		Workers:      r.int("TYPST_WORKERS", 2, 1, 32),
		Wait:         time.Duration(r.int("TYPST_WAIT_SECONDS", 10, 1, 300)) * time.Second,
		Threads:      r.int("TYPST_THREADS", 2, 1, 16),
		Timeout:      time.Duration(r.int("TYPST_TIMEOUT_SECONDS", 60, 5, 600)) * time.Second,
		MemoryMB:     r.int("TYPST_MEMORY_MB", 1536, 128, 16384),
		MaxInputMB:   r.int("TYPST_MAX_INPUT_MB", 64, 1, 1024),
		MaxFiles:     r.int("TYPST_MAX_FILES", 500, 1, 10000),
		MaxOutputMB:  r.int("TYPST_MAX_OUTPUT_MB", 100, 1, 2048),
		Packages:     r.str("TYPST_PACKAGES", ""),
		PackagesURL:  r.str("TYPST_PACKAGES_URL", ""),
		PackageMaxMB: r.int("TYPST_PACKAGE_MAX_MB", 100, 1, 1024),
		SharedFonts:  r.str("TYPST_SHARED_FONTS", ""),
	}
	if c.Typst.Packages != "" && !strings.HasPrefix(c.Typst.PackagesURL, "https://") && !strings.HasPrefix(c.Typst.PackagesURL, "http://") {
		r.fail("TYPST_PACKAGES_URL: the package registry's http or https address, required with TYPST_PACKAGES")
	}
	if c.Typst.Engine != "" && c.Typst.Fonts == "" {
		r.fail("TYPST_FONTS: the bundled fonts' folder, required with TYPST_ENGINE")
	}
	// The jail program, hearth-jail beside Hearth's own binary, starts
	// every engine: it confines Typst, and sets each engine's limits
	// before the engine's first instruction (internal/confined).
	if c.Typst.Engine != "" || c.PDF.Engine != "" || c.Images.Engine != "" || c.OCR.Helper != "" || c.Media.FFmpegPath != "" {
		self, err := os.Executable()
		if err != nil {
			r.fail("TYPST_ENGINE, PDF_ENGINE, IMAGE_ENGINE, OCR_HELPER, FFMPEG_PATH: the jail program is found beside Hearth's binary, whose path is unknown: %v", err)
		}
		jail := filepath.Join(filepath.Dir(self), "hearth-jail")
		c.Typst.Jail, c.PDF.Limiter, c.Images.Limiter, c.OCR.Limiter, c.Media.Jail = jail, jail, jail, jail, jail
	}
	if t := c.PDF.TSA; t != "" && !strings.HasPrefix(t, "http://") && !strings.HasPrefix(t, "https://") {
		r.fail("PDF_TSA_URL: an http or https address")
	}
	if u := c.GrafanaDashboard; u != "" && !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		r.fail("GRAFANA_DASHBOARD_URL: an http or https address")
	}
	c.Notes = Notes{ClipAllowPrivate: r.bool("NOTES_CLIP_ALLOW_PRIVATE", false)}
	c.Translate = Translate{URL: r.str("LIBRETRANSLATE_URL", "")}
	if u := c.Translate.URL; u != "" && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		r.fail("LIBRETRANSLATE_URL: an http or https address")
	}
	c.Literature = Literature{Tool: r.str("NCBI_TOOL", "hearth"), Email: r.str("NCBI_EMAIL", ""),
		CrossrefMailto: r.str("CROSSREF_MAILTO", "")}
	if r.str("NCBI_API_KEY_FILE", "") != "" {
		c.Literature.APIKey = r.secretFile("NCBI_API_KEY_FILE")
	}
	if r.str("OPENALEX_API_KEY_FILE", "") != "" {
		c.Literature.OpenAlexKey = r.secretFile("OPENALEX_API_KEY_FILE")
	}
	for _, e := range []struct{ key, v string }{{"NCBI_EMAIL", c.Literature.Email}, {"CROSSREF_MAILTO", c.Literature.CrossrefMailto}} {
		if e.v != "" && !strings.Contains(e.v, "@") {
			r.fail("%s: an e-mail address", e.key)
		}
	}
	c.Passwords = r.passwords()
	c.PlugNmeet = r.plugNmeet(c.PublicURL)
	c.Conferences = r.conferences(c.PublicURL)
	c.BigBlueButton = r.bigBlueButton(c.PublicURL)
	c.Jitsi = r.jitsi(c.PublicURL)
	if c.Talk.Enabled = r.bool("TALK", false); c.Talk.Enabled {
		c.Talk.SealedCopyDefault = r.bool("TALK_SEALED_COPY_DEFAULT", false)
		c.Talk.GiphyKey = strings.TrimSpace(r.str("GIPHY_API_KEY", ""))
		c.Talk.TelegramToken = strings.TrimSpace(r.str("TELEGRAM_BOT_TOKEN", ""))
		c.Talk.TelegramAPI = strings.TrimRight(strings.TrimSpace(r.str("TELEGRAM_API_URL", "https://api.telegram.org")), "/")
		if u, err := url.Parse(c.Talk.TelegramAPI); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" {
			r.fail("TELEGRAM_API_URL: the Bot API server's address (https://api.telegram.org)")
		}
		if r.str("TALK_SEALED_COPY_DEFAULT", "") == "" {
			r.fail("TALK_SEALED_COPY_DEFAULT: true or false, with TALK=true")
		}
		c.Talk.Calls = r.calls()
	}
	c.Jobs = Jobs{
		PauseMemory: r.int("JOBS_PAUSE_MEMORY_PERCENT", 80, 10, 100),
		PauseCPU:    r.int("JOBS_PAUSE_CPU_PERCENT", 90, 10, 100),
		NightHours:  r.str("JOBS_NIGHT_HOURS", "01:00-07:00"),
		TimeZone:    r.zone("JOBS_TIME_ZONE", "UTC"),
	}
	c.Backup = Backup{
		Restic:          r.str("BACKUP_RESTIC", ""),
		WorkDir:         r.str("BACKUP_WORK_DIR", ""),
		LocalRoots:      r.list("BACKUP_LOCAL_ROOTS"),
		VaultwardenDir:  r.str("BACKUP_VAULTWARDEN_DIR", ""),
		Threads:         r.int("BACKUP_THREADS", 2, 1, 16),
		TestDatabaseURL: r.str("BACKUP_TEST_DATABASE_URL", ""),
	}
	if r.str("BACKUP_MAIL_DATABASE_URL_FILE", "") != "" {
		c.Backup.MailDatabaseURL = r.secretFile("BACKUP_MAIL_DATABASE_URL_FILE")
		if u, err := url.Parse(c.Backup.MailDatabaseURL); c.Backup.MailDatabaseURL != "" && (err != nil || u.Scheme != "postgres" && u.Scheme != "postgresql" || u.Host == "") {
			r.fail("BACKUP_MAIL_DATABASE_URL_FILE: the file holds the mail database's address, postgres://user:password@host:5432/database")
		}
	}
	if c.Backup.Restic != "" && c.Backup.WorkDir == "" {
		r.fail("BACKUP_WORK_DIR is required with BACKUP_RESTIC")
	}
	c.AppsOff = r.appsOff()
	c.Photos = Photos{
		Enabled:   r.oneOf("PHOTOS", "on", "on", "off") == "on",
		RateDay:   r.int("PHOTOS_RATE_DAY", 60, 0, 100000),
		RateNight: r.int("PHOTOS_RATE_NIGHT", 600, 0, 100000),
	}
	c.Immich = Immich{CacheDir: r.str("IMMICH_CACHE_DIR", ""), CacheMB: r.int("IMMICH_CACHE_MB", 512, 16, 1<<20)}
	c.WebAssets = WebAssets{Dir: r.str("WEB_ASSETS_DIR", ""), Days: r.int("WEB_ASSETS_DAYS", 14, 1, 3650), MB: r.int("WEB_ASSETS_MB", 1024, 16, 1<<20)}
	if d := c.WebAssets.Dir; d != "" {
		if st, err := os.Stat(d); !filepath.IsAbs(d) || err != nil || !st.IsDir() {
			r.fail("WEB_ASSETS_DIR %q must be an existing folder, given as an absolute path", d)
		}
	}
	r.scratchApart(c)
	if err := r.err(); err != nil {
		return nil, err
	}
	c.markEnvMeetings()
	return c, nil
}

// scratchApart checks SCRATCH_DIR: an existing folder given as an
// absolute path, and apart from every folder that holds data (the file
// store, the lineage, Office's folder, the Typst mirror, the backup's
// folders, the caches, the roots people's storages and backups may use):
// serve removes what it finds named "hearth-*" there at start
// (internal/scratch), which must never reach data.
func (r *reader) scratchApart(c *Config) {
	d := c.ScratchDir
	if d == "" {
		return
	}
	if st, err := os.Stat(d); !filepath.IsAbs(d) || err != nil || !st.IsDir() {
		r.fail("SCRATCH_DIR %q must be an existing folder, given as an absolute path", d)
		return
	}
	data := map[string]string{
		"SYNC_LINEAGE_DIR": c.Files.SyncLineageDir, "APP_RELEASES_DIR": c.AppReleasesDir,
		"OFFICE_SHARED_DIR": c.Office.SharedDir, "TYPST_PACKAGES": c.Typst.Packages,
		"TYPST_SHARED_FONTS": c.Typst.SharedFonts, "BACKUP_WORK_DIR": c.Backup.WorkDir,
		"BACKUP_VAULTWARDEN_DIR": c.Backup.VaultwardenDir, "IMMICH_CACHE_DIR": c.Immich.CacheDir,
		"PDF_SERVER_FONTS_DIR": c.PDF.ServerFontsDir, "WEB_ASSETS_DIR": c.WebAssets.Dir,
	}
	if c.Storage.Kind == "local" {
		data["STORAGE_DIR"] = c.Storage.Dir
	}
	for i, root := range c.Files.LocalRoots {
		data[fmt.Sprintf("EXTERNAL_LOCAL_ROOTS[%d]", i)] = root
	}
	for i, root := range c.Backup.LocalRoots {
		data[fmt.Sprintf("BACKUP_LOCAL_ROOTS[%d]", i)] = root
	}
	for name, dir := range data {
		if dir != "" && overlaps(d, dir) {
			r.fail("SCRATCH_DIR %q overlaps %s %q: it is emptied of Hearth's leftovers at each start, so it must be a folder apart from every data folder", d, name, dir)
		}
	}
}

// overlaps reports whether a and b are the same folder or one is inside
// the other.
func overlaps(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	inside := func(x, y string) bool {
		return x == y || strings.HasPrefix(x, y+string(filepath.Separator)) || y == "/"
	}
	return inside(a, b) || inside(b, a)
}

// zone is an IANA time zone name.
func (r *reader) zone(key, def string) *time.Location {
	name := r.str(key, def)
	loc, err := time.LoadLocation(name)
	if err != nil {
		r.fail("%s: %q is not a time zone", key, name)
		return time.UTC
	}
	return loc
}

// hosts is a comma-separated list of host names, lower case; anything
// else (a scheme, a path, a wildcard) is refused.
func (r *reader) hosts(key string) []string {
	var out []string
	for _, h := range r.list(key) {
		h = strings.ToLower(h)
		if !hostName.MatchString(h) {
			r.fail("%s: %q is not a host name", key, h)
			continue
		}
		out = append(out, h)
	}
	return out
}

var hostName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// mail reads MAIL_*: all or nothing.
func (r *reader) mail() Mail {
	keys := []string{"MAIL_SMTP_HOST", "MAIL_SMTP_PORT", "MAIL_SMTP_USERNAME", "MAIL_SMTP_PASSWORD_FILE", "MAIL_SMTP_TLS", "MAIL_FROM", "MAIL_FROM_NAME"}
	any := false
	for _, k := range keys {
		if r.str(k, "") != "" {
			any = true
		}
	}
	if !any {
		return Mail{}
	}
	m := Mail{
		Host:     r.required("MAIL_SMTP_HOST"),
		Port:     r.int("MAIL_SMTP_PORT", 0, 1, 65535),
		Username: r.str("MAIL_SMTP_USERNAME", ""),
		TLS:      r.oneOf("MAIL_SMTP_TLS", "", "tls", "starttls", "none"),
		From:     r.required("MAIL_FROM"),
		FromName: r.str("MAIL_FROM_NAME", "Hearth Suite"),
	}
	if m.Port == 0 {
		r.fail("MAIL_SMTP_PORT must be set (465 for tls, 587 for starttls, as the provider says)")
	}
	if m.TLS == "" {
		r.fail("MAIL_SMTP_TLS must be tls, starttls or none")
	}
	if m.TLS == "none" && m.Host != "localhost" && m.Host != "127.0.0.1" && m.Host != "::1" {
		r.fail("MAIL_SMTP_TLS=none is only for a relay on localhost")
	}
	if m.From != "" && (!strings.Contains(m.From, "@") || strings.ContainsAny(m.From, " <>\r\n")) {
		r.fail("MAIL_FROM must be a plain address like noreply@example.org")
	}
	if m.Username != "" {
		m.Password = r.secretFile("MAIL_SMTP_PASSWORD_FILE")
	} else if r.str("MAIL_SMTP_PASSWORD_FILE", "") != "" {
		r.fail("MAIL_SMTP_PASSWORD_FILE is set without MAIL_SMTP_USERNAME")
	}
	return m
}

// mailboxes reads the mail app's settings.
func (r *reader) mailboxes() Mailboxes {
	m := Mailboxes{
		LinkThreshold:  int64(r.int("MAIL_LINK_THRESHOLD_MB", 10, 1, 1000)) << 20,
		AllowPrivate:   r.bool("MAIL_ALLOW_PRIVATE_SERVERS", false),
		PrivateServers: r.list("MAIL_PRIVATE_SERVERS"),
		GroupMailboxes: r.bool("MAIL_GROUP_MAILBOXES", false),
	}
	// MAIL_OAUTH_CLIENTS named OAuth clients registered for Hearth on JMAP
	// servers, whose own sign-in pages Hearth no longer uses (2026-12-10):
	// set, it stops the start rather than be ignored
	if r.str("MAIL_OAUTH_CLIENTS", "") != "" {
		r.fail("MAIL_OAUTH_CLIENTS was removed: Hearth signs in to JMAP mail servers with a password, app password or token only. Remove it.")
	}
	pair := func(idKey, secretKey string) (string, string) {
		id := r.str(idKey, "")
		if id == "" {
			if r.str(secretKey, "") != "" {
				r.fail("%s is set without %s", secretKey, idKey)
			}
			return "", ""
		}
		return id, r.secretFile(secretKey)
	}
	m.GoogleClientID, m.GoogleClientSecret = pair("MAIL_GOOGLE_CLIENT_ID", "MAIL_GOOGLE_CLIENT_SECRET_FILE")
	m.MicrosoftClientID, m.MicrosoftClientSecret = pair("MAIL_MICROSOFT_CLIENT_ID", "MAIL_MICROSOFT_CLIENT_SECRET_FILE")
	m.ProvisionURL, m.ProvisionToken = pair("MAIL_PROVISION_URL", "MAIL_PROVISION_TOKEN_FILE")
	if m.ProvisionURL != "" {
		if u, err := url.Parse(m.ProvisionURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Path != "" && u.Path != "/" {
			r.fail("MAIL_PROVISION_URL must be the mail server's origin, like https://mail.example.org")
		}
		m.ProvisionURL = strings.TrimRight(m.ProvisionURL, "/")
		if m.ProvisionToken == "" {
			r.fail("MAIL_PROVISION_URL is set without MAIL_PROVISION_TOKEN_FILE")
		}
	}
	return m
}

// mailChannelKeyMin is the shortest shared key accepted: a key is random
// text made for this (openssl rand -hex 32), never a word someone chose.
const mailChannelKeyMin = 32

// mailChannel reads the channel's listener and key: both or neither. The
// listener must be an address of its own: served on the public one, the
// internal API would be published with it.
func (r *reader) mailChannel(public, metrics string) MailChannel {
	listen, keyFile := r.str("INTERNAL_LISTEN", ""), r.str("MAIL_SERVICE_KEY_FILE", "")
	switch {
	case listen == "" && keyFile == "":
		return MailChannel{}
	case listen == "":
		r.fail("MAIL_SERVICE_KEY_FILE is set without INTERNAL_LISTEN")
		return MailChannel{}
	case keyFile == "":
		r.fail("INTERNAL_LISTEN is set without MAIL_SERVICE_KEY_FILE")
		return MailChannel{}
	}
	m := MailChannel{Listen: listen, Key: r.secretFile("MAIL_SERVICE_KEY_FILE")}
	host, port, err := net.SplitHostPort(listen)
	if n, perr := strconv.Atoi(port); err != nil || perr != nil || n < 1 || n > 65535 {
		r.fail("INTERNAL_LISTEN must be host:port, like 172.31.187.2:8081 (it is %q)", listen)
	} else if ip, ipErr := netip.ParseAddr(host); ipErr != nil || ip.WithZone("").Unmap().IsUnspecified() {
		// All interfaces would put the channel on every network the
		// container joins, where any neighbour could knock on it: the
		// address must be named, one network only Hearth and Hearth Mail
		// share (deploy/docker-compose.yml). A literal address only: a
		// name could resolve to one on a shared network. Unspecified is
		// judged without a zone and with an IPv4-mapped address unmapped,
		// so [::%eth0] and [::ffff:0.0.0.0] are all interfaces too.
		r.fail("INTERNAL_LISTEN must be an IP address of its own network and a port, not a name and not all interfaces (it is %q)", listen)
	}
	if listen == public || (metrics != "" && listen == metrics) {
		r.fail("INTERNAL_LISTEN must be an address of its own, not LISTEN's or METRICS_LISTEN's (%q)", listen)
	}
	if m.Key != "" && len(m.Key) < mailChannelKeyMin {
		r.fail("MAIL_SERVICE_KEY_FILE: the key is shorter than %d characters", mailChannelKeyMin)
	}
	return m
}

// litellm reads the model proxy's address and key: both or neither.
// passwords reads VAULTWARDEN_*: the address, admin token and e-mail
// domain together or not at all.
// calls reads Talk's LiveKit: all four settings or none.
func (r *reader) calls() Calls {
	keys := []string{"CALLS_LIVEKIT_URL", "CALLS_LIVEKIT_API_URL", "CALLS_LIVEKIT_KEY", "CALLS_LIVEKIT_SECRET"}
	set := 0
	for _, k := range keys {
		if r.str(k, "") != "" {
			set++
		}
	}
	if set == 0 {
		if r.str("CALLS_RECORDINGS_DIR", "") != "" {
			r.fail("CALLS_RECORDINGS_DIR: set CALLS_LIVEKIT_URL, CALLS_LIVEKIT_API_URL, CALLS_LIVEKIT_KEY and CALLS_LIVEKIT_SECRET too")
		}
		return Calls{}
	}
	c := Calls{URL: strings.TrimRight(r.required("CALLS_LIVEKIT_URL"), "/"), APIURL: strings.TrimRight(r.required("CALLS_LIVEKIT_API_URL"), "/"),
		Key: r.required("CALLS_LIVEKIT_KEY"), Secret: r.required("CALLS_LIVEKIT_SECRET")}
	if !strings.HasPrefix(c.URL, "wss://") && !strings.HasPrefix(c.URL, "ws://") {
		r.fail("CALLS_LIVEKIT_URL: a wss:// address")
	}
	if !strings.HasPrefix(c.APIURL, "https://") && !strings.HasPrefix(c.APIURL, "http://") {
		r.fail("CALLS_LIVEKIT_API_URL: an http(s):// address")
	}
	if len(c.Secret) < 32 {
		r.fail("CALLS_LIVEKIT_SECRET: at least 32 characters")
	}
	if c.RecordingsDir = r.str("CALLS_RECORDINGS_DIR", ""); c.RecordingsDir != "" && !filepath.IsAbs(c.RecordingsDir) {
		r.fail("CALLS_RECORDINGS_DIR: an absolute path")
	}
	c.RecordingsMax = r.int("CALLS_RECORDINGS_MAX", 1, 1, 100)
	return c
}

func (r *reader) passwords() Passwords {
	if r.str("VAULTWARDEN_URL", "") == "" && r.str("VAULTWARDEN_ADMIN_TOKEN_FILE", "") == "" && r.str("VAULTWARDEN_EMAIL_DOMAIN", "") == "" {
		if r.str("VAULTWARDEN_PUBLIC_URL", "") != "" {
			r.fail("VAULTWARDEN_PUBLIC_URL: set VAULTWARDEN_URL, VAULTWARDEN_ADMIN_TOKEN_FILE and VAULTWARDEN_EMAIL_DOMAIN too")
		}
		return Passwords{}
	}
	p := Passwords{
		URL:         strings.TrimRight(r.required("VAULTWARDEN_URL"), "/"),
		AdminToken:  r.secretFile("VAULTWARDEN_ADMIN_TOKEN_FILE"),
		EmailDomain: strings.ToLower(r.required("VAULTWARDEN_EMAIL_DOMAIN")),
		PublicURL:   strings.TrimRight(r.str("VAULTWARDEN_PUBLIC_URL", ""), "/"),
	}
	if p.URL != "" && !strings.HasPrefix(p.URL, "http://") && !strings.HasPrefix(p.URL, "https://") {
		r.fail("VAULTWARDEN_URL: an http or https address")
	}
	// https, or http on localhost as PUBLIC_URL (the tests' Vaultwarden,
	// where the browser adds security keys on that address).
	if p.PublicURL != "" {
		p.PublicURL = r.publicURL("VAULTWARDEN_PUBLIC_URL").String()
	}
	if p.EmailDomain != "" && !hostName.MatchString(p.EmailDomain) {
		r.fail("VAULTWARDEN_EMAIL_DOMAIN: %q is not a domain", p.EmailDomain)
	}
	if t := p.AdminToken; t != "" && len(t) < 32 {
		r.fail("VAULTWARDEN_ADMIN_TOKEN_FILE: at least 32 characters")
	}
	return p
}

func (r *reader) litellm() LiteLLM {
	if r.str("LITELLM_URL", "") == "" && r.str("LITELLM_KEY_FILE", "") == "" {
		return LiteLLM{}
	}
	return LiteLLM{URL: strings.TrimRight(r.required("LITELLM_URL"), "/"), Key: r.secretFile("LITELLM_KEY_FILE"),
		WebAllowPrivate: r.bool("COPILOT_WEB_ALLOW_PRIVATE", false)}
}

// qdrant reads the vector store's address and key: both or neither.
func (r *reader) qdrant() Qdrant {
	if r.str("QDRANT_URL", "") == "" && r.str("QDRANT_API_KEY_FILE", "") == "" {
		return Qdrant{}
	}
	return Qdrant{URL: strings.TrimRight(r.required("QDRANT_URL"), "/"), Key: r.secretFile("QDRANT_API_KEY_FILE")}
}

// profileSigner reads the signer's address and secret: both or neither.
func (r *reader) profileSigner() ProfileSigner {
	if r.str("SIGNER_URL", "") == "" && r.str("SIGNER_SECRET_FILE", "") == "" {
		return ProfileSigner{}
	}
	p := ProfileSigner{URL: strings.TrimRight(r.required("SIGNER_URL"), "/"), Secret: r.secretFile("SIGNER_SECRET_FILE")}
	if p.URL != "" && !strings.HasPrefix(p.URL, "http://") && !strings.HasPrefix(p.URL, "https://") {
		r.fail("SIGNER_URL: %q is not an http or https address", p.URL)
	}
	if p.Secret != "" && len(p.Secret) < 32 {
		r.fail("SIGNER_SECRET_FILE: the secret is shorter than 32 characters")
	}
	return p
}

// push reads the push settings: each platform (and browsers) all or
// nothing.
func (r *reader) push() Push {
	var p Push
	apns := []string{"PUSH_APNS_KEY_FILE", "PUSH_APNS_KEY_ID", "PUSH_APNS_TEAM_ID", "PUSH_APNS_TOPIC"}
	for _, k := range apns {
		if r.str(k, "") != "" {
			p.APNsKey = r.secretFile("PUSH_APNS_KEY_FILE")
			p.APNsKeyID = r.required("PUSH_APNS_KEY_ID")
			p.APNsTeamID = r.required("PUSH_APNS_TEAM_ID")
			p.APNsTopic = r.required("PUSH_APNS_TOPIC")
			break
		}
	}
	if p.APNsVoIPTopic = r.str("PUSH_APNS_VOIP_TOPIC", ""); p.APNsVoIPTopic != "" && p.APNsKey == "" {
		r.fail("PUSH_APNS_VOIP_TOPIC needs PUSH_APNS_KEY_FILE, PUSH_APNS_KEY_ID, PUSH_APNS_TEAM_ID and PUSH_APNS_TOPIC")
	}
	if r.str("PUSH_FCM_SERVICE_ACCOUNT_FILE", "") != "" {
		p.FCMServiceAccount = r.secretFile("PUSH_FCM_SERVICE_ACCOUNT_FILE")
	}
	for _, k := range []string{"PUSH_WEB_VAPID_PUBLIC_KEY", "PUSH_WEB_VAPID_PRIVATE_KEY", "PUSH_WEB_VAPID_SUBJECT"} {
		if r.str(k, "") != "" {
			p.WebPublicKey = r.required("PUSH_WEB_VAPID_PUBLIC_KEY")
			p.WebPrivateKey = r.required("PUSH_WEB_VAPID_PRIVATE_KEY")
			p.WebSubject = r.required("PUSH_WEB_VAPID_SUBJECT")
			break
		}
	}
	if p.WebTestService = r.str("PUSH_WEB_TEST_SERVICE", ""); p.WebTestService != "" && p.WebPublicKey == "" {
		r.fail("PUSH_WEB_TEST_SERVICE needs PUSH_WEB_VAPID_PUBLIC_KEY, PUSH_WEB_VAPID_PRIVATE_KEY and PUSH_WEB_VAPID_SUBJECT")
	}
	return p
}

// hostPort reads an optional host:port.
func (r *reader) hostPort(key string) string {
	v := r.str(key, "")
	if v == "" {
		return ""
	}
	host, port, err := net.SplitHostPort(v)
	if n, perr := strconv.Atoi(port); err != nil || host == "" || perr != nil || n < 1 || n > 65535 {
		r.fail("%s must be host:port (it is %q)", key, v)
		return ""
	}
	return v
}

// Secure reports whether the public address is https, which decides the
// cookie's Secure flag and __Host- prefix.
func (c *Config) Secure() bool { return c.PublicURL.Scheme == "https" }

// Origin is the public address's origin ("https://hearth.example"),
// the only one a changing request may come from.
func (c *Config) Origin() string { return c.PublicURL.Scheme + "://" + c.PublicURL.Host }

// The sync restore guard's places (SYNC_RESTORE_GUARD).
const (
	RestoreGuardFolder     = "folder"
	RestoreGuardKubernetes = "kubernetes"
)

// configMapName is a Kubernetes object name (a DNS subdomain).
var configMapName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)

// restoreGuard reads SYNC_RESTORE_GUARD and the one setting its mode
// needs; the other mode's setting given as well is a mistake, never
// ignored (no quiet second place for the value).
func (r *reader) restoreGuard() (mode, dir, configMap string) {
	mode = r.oneOf("SYNC_RESTORE_GUARD", RestoreGuardFolder, RestoreGuardFolder, RestoreGuardKubernetes)
	dir, configMap = r.str("SYNC_LINEAGE_DIR", ""), r.str("SYNC_RESTORE_GUARD_CONFIGMAP", "")
	switch mode {
	case RestoreGuardFolder:
		if dir == "" {
			r.fail("SYNC_LINEAGE_DIR must be set (the sync restore guard's folder; or SYNC_RESTORE_GUARD=kubernetes in a cluster)")
		}
		if configMap != "" {
			r.fail("SYNC_RESTORE_GUARD_CONFIGMAP is set but SYNC_RESTORE_GUARD is folder: set SYNC_RESTORE_GUARD=kubernetes, or remove it")
		}
	case RestoreGuardKubernetes:
		if dir != "" {
			r.fail("SYNC_LINEAGE_DIR is set but SYNC_RESTORE_GUARD is kubernetes: the guard keeps its value in SYNC_RESTORE_GUARD_CONFIGMAP; remove it")
		}
		if configMap == "" {
			r.fail("SYNC_RESTORE_GUARD_CONFIGMAP must be set with SYNC_RESTORE_GUARD=kubernetes (the ConfigMap's name)")
		} else if !configMapName.MatchString(configMap) {
			r.fail("SYNC_RESTORE_GUARD_CONFIGMAP: %q is not a Kubernetes object name (lower-case letters, digits, '-' and '.')", configMap)
		}
	}
	return mode, dir, configMap
}

func (r *reader) storage() Storage {
	s := Storage{Kind: r.oneOf("STORAGE", "", "local", "s3")}
	switch s.Kind {
	case "":
		r.fail("STORAGE must be set to local or s3")
	case "local":
		s.Dir = r.required("STORAGE_DIR")
	case "s3":
		s.S3Endpoint = r.required("S3_ENDPOINT")
		s.S3Region = r.str("S3_REGION", "")
		s.S3Bucket = r.required("S3_BUCKET")
		s.S3Prefix = strings.Trim(r.str("S3_PREFIX", ""), "/")
		s.S3AccessKey = r.required("S3_ACCESS_KEY")
		s.S3SecretKey = r.secretFile("S3_SECRET_KEY_FILE")
		s.S3UseSSL = r.bool("S3_USE_SSL", true)
		s.S3PathStyle = r.bool("S3_PATH_STYLE", true)
	}
	return s
}

// reader collects every mistake in one environment, so whoever fixes the
// .env sees them all at once instead of one per restart.
type reader struct {
	get      func(string) string
	readFile func(string) ([]byte, error)
	errs     []error
}

func (r *reader) fail(format string, args ...any) {
	r.errs = append(r.errs, fmt.Errorf(format, args...))
}
func (r *reader) err() error { return errors.Join(r.errs...) }

func (r *reader) str(key, def string) string {
	if v := strings.TrimSpace(r.get(key)); v != "" {
		return v
	}
	return def
}

func (r *reader) required(key string) string {
	v := r.str(key, "")
	if v == "" {
		r.fail("%s must be set", key)
	}
	return v
}

func (r *reader) int(key string, def, lo, hi int) int {
	raw := r.str(key, "")
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < lo || n > hi {
		r.fail("%s must be a whole number from %d to %d (it is %q)", key, lo, hi, raw)
		return def
	}
	return n
}

func (r *reader) bool(key string, def bool) bool {
	switch r.str(key, "") {
	case "":
		return def
	case "true":
		return true
	case "false":
		return false
	}
	r.fail("%s must be true or false", key)
	return def
}

func (r *reader) oneOf(key, def string, allowed ...string) string {
	v := r.str(key, def)
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	if v != "" {
		r.fail("%s must be one of %s (it is %q)", key, strings.Join(allowed, ", "), v)
	}
	return v
}

// receiver is whether key names an OpenTelemetry receiver. Its packages
// would only warn of a bad address and send to localhost instead.
func (r *reader) receiver(key string) bool {
	raw := r.str(key, "")
	if raw == "" {
		return false
	}
	if u, err := url.Parse(raw); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		r.fail("%s must be an address like http://collector:4318", key)
	}
	return true
}

func (r *reader) publicURL(key string) *url.URL {
	raw := r.required(key)
	if raw == "" {
		return &url.URL{Scheme: "https", Host: "invalid"}
	}
	u, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
		r.fail("%s must be an address like https://hearth.example.com (no path)", key)
		return &url.URL{Scheme: "https", Host: "invalid"}
	}
	u.Path = ""
	switch {
	case u.Scheme == "https":
	// http only on localhost (tests, development): browsers treat it as
	// secure, and passkeys need a name, not an address.
	case u.Scheme == "http" && u.Hostname() == "localhost":
	default:
		r.fail("%s must be https (http only for localhost)", key)
	}
	return u
}

// secretFile reads a secret from the file a *_FILE setting names, so the
// secret is not in the environment for every child process and log to see.
// The value is never put in an error message.
func (r *reader) secretFile(key string) string {
	path := r.required(key)
	if path == "" {
		return ""
	}
	b, err := r.readFile(path)
	if err != nil {
		r.fail("%s: cannot read %s: %v", key, path, errors.Unwrap(err))
		return ""
	}
	v := strings.TrimSpace(string(b))
	if v == "" {
		r.fail("%s: %s is empty", key, path)
	}
	return v
}

// key reads a 32-byte key, written as 64 hex characters or base64.
func (r *reader) key(name string) []byte {
	v := r.secretFile(name)
	if v == "" {
		return nil
	}
	if b, err := hex.DecodeString(v); err == nil && len(b) == 32 {
		return b
	}
	if b, err := base64.StdEncoding.DecodeString(v); err == nil && len(b) == 32 {
		return b
	}
	r.fail("%s must hold 32 bytes as 64 hex characters or base64 (e.g. openssl rand -hex 32)", name)
	return nil
}

// list is a comma-separated setting, blanks dropped.
func (r *reader) list(key string) []string {
	var out []string
	for _, part := range strings.Split(r.str(key, ""), ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func (r *reader) prefixes(key string) []netip.Prefix {
	var out []netip.Prefix
	for _, part := range strings.Split(r.str(key, ""), ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		p, err := netip.ParsePrefix(part)
		if err != nil {
			if a, aerr := netip.ParseAddr(part); aerr == nil {
				p = netip.PrefixFrom(a, a.BitLen())
			} else {
				r.fail("%s: %q is not an address or CIDR", key, part)
				continue
			}
		}
		out = append(out, p.Masked())
	}
	return out
}
