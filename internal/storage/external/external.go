// Package external turns an external storage mount's settings into a
// storage.Backend: the one place that knows every kind (a server folder,
// S3, SMB, SFTP, FTP, WebDAV, another Hearth or compatible server, Google Drive,
// OneDrive, Dropbox) and what each needs.
//
// A mount is stored as a Config: its Kind, its plain Params (host, share,
// folder...) and its Secret values (passwords, keys, tokens), which the
// caller keeps sealed with the master key and opens only to call Open.
// Kinds() describes each kind's fields, so the admin screens draw their
// forms from it instead of knowing them. Validate names every mistake at
// once. Any kind can be made read-only.
package external

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/netguard"
	"hearth/internal/storage"
	"hearth/internal/storage/dropbox"
	"hearth/internal/storage/ftp"
	"hearth/internal/storage/gdrive"
	"hearth/internal/storage/local"
	"hearth/internal/storage/oauthtoken"
	"hearth/internal/storage/onedrive"
	"hearth/internal/storage/s3"
	"hearth/internal/storage/sftp"
	"hearth/internal/storage/smb"
	"hearth/internal/storage/webdav"
)

// Field types, for the form.
const (
	Text     = "text"
	Number   = "number"
	Bool     = "bool"
	Password = "password"
	LongText = "longtext" // a private key
)

// Param is one field of a kind's form.
type Param struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Type     string `json:"type"`
	Required bool   `json:"required"`
	// Secret values go in Config.Secret and are stored sealed.
	Secret bool `json:"secret"`
	// Default is what a missing value means ("true" for S3's HTTPS), so
	// a form shows a new item as it will behave.
	Default string `json:"default,omitempty"`
}

// Kind is one kind of mount and its fields.
type Kind struct {
	Name   string  `json:"name"`
	Label  string  `json:"label"`
	Params []Param `json:"params"`
	// OAuth: connecting needs the provider's consent (a refresh token),
	// fetched by Hearth's OAuth flow rather than typed in.
	OAuth bool `json:"oauth"`
}

// on marks a switch whose missing value means on.
func on(pr Param) Param { pr.Default = "true"; return pr }

// Every kind takes these.
var common = []Param{{Name: "read_only", Label: "Read-only", Type: Bool}}

func p(name, label, typ string, required bool) Param {
	return Param{Name: name, Label: label, Type: typ, Required: required, Secret: typ == Password || typ == LongText}
}

var oauthParams = []Param{
	p("client_id", "Client ID", Text, true),
	{Name: "client_secret", Label: "Client secret", Type: Password, Required: true, Secret: true},
	// Filled in by the OAuth flow, not typed.
	{Name: "refresh_token", Label: "Connection", Type: Password, Secret: true},
}

// KindFileServer is the kind for a folder on another Hearth or a server
// compatible with the desktop and phone sync apps (WebDAV at
// /remote.php/dav/files/<user>/, with an app password). Its value is
// stored in every mount and personal backup of the kind, so it never
// changes.
const KindFileServer = "nextcloud"

var kinds = []Kind{
	{Name: "local", Label: "Server folder", Params: []Param{p("path", "Folder on the server", Text, true)}},
	{Name: "s3", Label: "Amazon S3 or compatible", Params: []Param{
		p("endpoint", "Endpoint", Text, true), p("region", "Region", Text, false), p("bucket", "Bucket", Text, true),
		p("prefix", "Folder in the bucket", Text, false), p("access_key", "Access key", Text, true),
		p("secret_key", "Secret key", Password, true), on(p("use_ssl", "HTTPS", Bool, false)), on(p("path_style", "Path-style addresses", Bool, false))}},
	{Name: "smb", Label: "SMB / Windows share", Params: []Param{
		p("host", "Host", Text, true), p("port", "Port", Number, false), p("share", "Share", Text, true),
		p("root", "Folder in the share", Text, false), p("domain", "Domain", Text, false),
		p("username", "Username", Text, true), p("password", "Password", Password, false)}},
	{Name: "sftp", Label: "SFTP", Params: []Param{
		p("host", "Host", Text, true), p("port", "Port", Number, false), p("root", "Folder", Text, false),
		p("username", "Username", Text, true), p("password", "Password", Password, false),
		p("private_key", "Private key", LongText, false), p("passphrase", "Key passphrase", Password, false),
		p("host_key", "Host key fingerprint (SHA256)", Text, false), p("insecure_host_key", "Accept any host key", Bool, false)}},
	{Name: "ftp", Label: "FTP / FTPS", Params: []Param{
		p("host", "Host", Text, true), p("port", "Port", Number, false), p("root", "Folder", Text, false),
		p("username", "Username", Text, true), p("password", "Password", Password, false),
		p("tls", "TLS (FTPS)", Bool, false), p("insecure_tls", "Accept any certificate", Bool, false)}},
	{Name: "webdav", Label: "WebDAV", Params: []Param{
		p("url", "Address", Text, true), p("username", "Username", Text, false), p("password", "Password", Password, false),
		p("insecure_tls", "Accept any certificate", Bool, false)}},
	{Name: KindFileServer, Label: "Hearth or compatible server", Params: []Param{
		p("url", "Server address", Text, true), p("username", "Username", Text, true),
		p("app_password", "App password", Password, true), p("root", "Folder", Text, false),
		p("insecure_tls", "Accept any certificate", Bool, false)}},
	{Name: "gdrive", Label: "Google Drive", OAuth: true, Params: append([]Param{p("root", "Folder", Text, false)}, oauthParams...)},
	{Name: "onedrive", Label: "OneDrive", OAuth: true,
		Params: append([]Param{p("root", "Folder", Text, false), p("drive_id", "Drive ID", Text, false)}, oauthParams...)},
	{Name: "dropbox", Label: "Dropbox", OAuth: true, Params: append([]Param{p("root", "Folder", Text, false)}, oauthParams...)},
}

// Kinds lists every kind with its fields (the read-only switch included).
func Kinds() []Kind {
	out := make([]Kind, len(kinds))
	for i, k := range kinds {
		k.Params = append(append([]Param{}, k.Params...), common...)
		out[i] = k
	}
	return out
}

func kindOf(name string) (Kind, bool) {
	for _, k := range Kinds() {
		if k.Name == name {
			return k, true
		}
	}
	return Kind{}, false
}

// Config is one mount's settings.
type Config struct {
	Kind   string            `json:"kind"`
	Params map[string]string `json:"params"`
	Secret map[string]string `json:"-"`
}

// Options are what the caller decides, not the mount.
type Options struct {
	// LocalRoots are the server folders an admin allowed mounts in; a
	// "local" mount outside all of them is refused. Empty: no local mounts.
	LocalRoots []string
	// SaveSecret stores a secret the provider replaced (a rotated OAuth
	// refresh token), sealed, for the mount being opened.
	SaveSecret func(name, value string) error
	// Dialer, when set, makes every connection to a server the mount
	// names (S3, SMB, SFTP, FTP, WebDAV, a file server): OwnDialer for
	// storage a person set up for themselves. Nil is the system's dialer,
	// which reaches the local network too: the admins' mounts. The cloud
	// drives call their provider's fixed addresses and do not use it.
	Dialer *net.Dialer
}

// OwnDialer is the one rule for storage a person names for themselves
// (their own mounts, their personal backups' targets): it reaches the
// open internet only (netguard.Internet), judged at every connection, so
// neither a name that resolves into Hearth's own network nor a redirect
// into it gets anywhere. Storage on the local network (a NAS) is mounted
// by an administrator, for everyone or for a group. allowPrivate
// (EXTERNAL_OWN_ALLOW_PRIVATE) lifts the rule for tests on one machine.
func OwnDialer(allowPrivate bool) *net.Dialer {
	return netguard.InternetDialer(10*time.Second, allowPrivate)
}

// NotOnInternet is what a check answers when OwnDialer refused the
// address.
const NotOnInternet = "This address is not on the internet. Storage on the local network is mounted by an administrator."

// CheckFailure words a failed check of a mount or a backup target for
// the person who made it.
func CheckFailure(err error) string {
	if errors.Is(err, netguard.ErrPrivate) {
		return NotOnInternet
	}
	return err.Error()
}

func (c Config) get(name string) string {
	if v, ok := c.Secret[name]; ok {
		return v
	}
	return strings.TrimSpace(c.Params[name])
}

func (c Config) flag(name string) bool { b, _ := strconv.ParseBool(c.get(name)); return b }

func (c Config) num(name string) int { n, _ := strconv.Atoi(c.get(name)); return n }

// Validate checks the kind, that every required field is there, that
// numbers and switches parse, that secrets are not in Params (and plain
// values not in Secret), and the kind's own rules. Every mistake is named.
func (c Config) Validate(opts Options) error {
	k, ok := kindOf(c.Kind)
	if !ok {
		return fmt.Errorf("external storage: unknown kind %q", c.Kind)
	}
	var errs []error
	known := map[string]Param{}
	for _, pr := range k.Params {
		known[pr.Name] = pr
		v := c.get(pr.Name)
		if pr.Required && v == "" && !(k.OAuth && pr.Name == "refresh_token") {
			errs = append(errs, fmt.Errorf("%s is required", pr.Label))
		}
		if v == "" {
			continue
		}
		switch pr.Type {
		case Number:
			if n, err := strconv.Atoi(v); err != nil || n < 1 || n > 65535 {
				errs = append(errs, fmt.Errorf("%s must be a port number", pr.Label))
			}
		case Bool:
			if _, err := strconv.ParseBool(v); err != nil {
				errs = append(errs, fmt.Errorf("%s must be true or false", pr.Label))
			}
		}
	}
	for name := range c.Params {
		if pr, ok := known[name]; !ok {
			errs = append(errs, fmt.Errorf("unknown field %q", name))
		} else if pr.Secret {
			errs = append(errs, fmt.Errorf("%s must be stored as a secret", pr.Label))
		}
	}
	for name := range c.Secret {
		if pr, ok := known[name]; !ok || !pr.Secret {
			errs = append(errs, fmt.Errorf("unknown secret %q", name))
		}
	}
	switch c.Kind {
	case "local":
		if err := allowedLocal(c.get("path"), opts.LocalRoots); err != nil {
			errs = append(errs, err)
		}
	case "smb", "ftp":
		if c.get("password") == "" {
			errs = append(errs, errors.New("password is required"))
		}
	case "sftp":
		if c.get("password") == "" && c.get("private_key") == "" {
			errs = append(errs, errors.New("a password or a private key is required"))
		}
		if c.get("host_key") == "" && !c.flag("insecure_host_key") {
			errs = append(errs, errors.New("the host key fingerprint is required (or accept any host key)"))
		}
	}
	return errors.Join(errs...)
}

// allowedLocal accepts an absolute folder inside one of the allowed roots.
func allowedLocal(dir string, roots []string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("the server folder must be an absolute path")
	}
	clean := filepath.Clean(dir)
	for _, r := range roots {
		r = filepath.Clean(r)
		if clean == r || strings.HasPrefix(clean, r+string(filepath.Separator)) {
			return nil
		}
	}
	return fmt.Errorf("%s is not inside a folder allowed for server folder mounts", clean)
}

// Open validates cfg and builds its backend. It does not connect: the
// first operation does (backends with a Check method can be checked).
func Open(ctx context.Context, cfg Config, opts Options) (storage.Backend, error) {
	if err := cfg.Validate(opts); err != nil {
		return nil, err
	}
	b, err := build(ctx, cfg, opts)
	if err != nil {
		return nil, err
	}
	if cfg.flag("read_only") {
		b = storage.ReadOnly(b)
	}
	return b, nil
}

func build(ctx context.Context, c Config, opts Options) (storage.Backend, error) {
	oauth := func() oauthtoken.Config {
		save := func(v string) error {
			if opts.SaveSecret == nil {
				return nil
			}
			return opts.SaveSecret("refresh_token", v)
		}
		return oauthtoken.Config{ClientID: c.get("client_id"), ClientSecret: c.get("client_secret"),
			RefreshToken: c.get("refresh_token"), Save: save}
	}
	switch c.Kind {
	case "local":
		return local.New(filepath.Clean(c.get("path")))
	case "s3":
		return s3.New(s3.Config{Endpoint: c.get("endpoint"), Region: c.get("region"), Bucket: c.get("bucket"),
			Prefix: c.get("prefix"), AccessKey: c.get("access_key"), SecretKey: c.get("secret_key"),
			UseSSL: c.get("use_ssl") == "" || c.flag("use_ssl"), PathStyle: c.get("path_style") == "" || c.flag("path_style"),
			Dialer: opts.Dialer})
	case "smb":
		return smb.New(smb.Config{Host: c.get("host"), Port: c.num("port"), Share: c.get("share"), Root: c.get("root"),
			Domain: c.get("domain"), Username: c.get("username"), Password: c.get("password"), Dialer: opts.Dialer})
	case "sftp":
		return sftp.New(sftp.Config{Host: c.get("host"), Port: c.num("port"), Root: c.get("root"), Username: c.get("username"),
			Password: c.get("password"), PrivateKey: c.get("private_key"), Passphrase: c.get("passphrase"),
			HostKey: c.get("host_key"), InsecureHostKey: c.flag("insecure_host_key"), Dialer: opts.Dialer})
	case "ftp":
		return ftp.New(ftp.Config{Host: c.get("host"), Port: c.num("port"), Root: c.get("root"), Username: c.get("username"),
			Password: c.get("password"), TLS: c.flag("tls"), InsecureTLS: c.flag("insecure_tls"), Dialer: opts.Dialer})
	case "webdav":
		return webdav.New(webdav.Config{URL: c.get("url"), Username: c.get("username"), Password: c.get("password"),
			InsecureTLS: c.flag("insecure_tls"), Dialer: opts.Dialer})
	case KindFileServer:
		return webdav.NewFileServer(c.get("url"), c.get("username"), c.get("app_password"), c.get("root"), c.flag("insecure_tls"), opts.Dialer)
	case "gdrive":
		return gdrive.New(ctx, gdrive.Config{OAuth: oauth(), Root: c.get("root")})
	case "onedrive":
		return onedrive.New(ctx, onedrive.Config{OAuth: oauth(), Root: c.get("root"), DriveID: c.get("drive_id")})
	case "dropbox":
		return dropbox.New(ctx, dropbox.Config{OAuth: oauth(), Root: c.get("root")})
	}
	return nil, fmt.Errorf("external storage: unknown kind %q", c.Kind)
}

// OAuthEndpoints gives the provider's consent and token addresses and the
// scopes to ask for, for Hearth's "connect" flow of an OAuth kind.
func OAuthEndpoints(kind string) (authURL, tokenURL string, scopes []string, ok bool) {
	switch kind {
	case "gdrive":
		return gdrive.Production.AuthURL, gdrive.Production.TokenURL, gdrive.Scopes, true
	case "onedrive":
		return onedrive.Production.AuthURL, onedrive.Production.TokenURL, onedrive.Scopes, true
	case "dropbox":
		// token_access_type=offline is what gets a refresh token from
		// Dropbox; the flow adds it to the consent address.
		return dropbox.Production.AuthURL, dropbox.Production.TokenURL, nil, true
	}
	return "", "", nil, false
}

// Names lists the kinds' names, sorted (for messages and tests).
func Names() []string {
	out := make([]string, 0, len(kinds))
	for _, k := range kinds {
		out = append(out, k.Name)
	}
	sort.Strings(out)
	return out
}
