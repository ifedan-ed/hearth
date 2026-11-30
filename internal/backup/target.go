package backup

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"hearth/internal/backup/restic"
	"hearth/internal/backup/restserver"
	"hearth/internal/storage"
	"hearth/internal/storage/external"
	"hearth/internal/storage/sftp"
)

// Where a backup can go. No Cloudflare R2 preset: Maintainer keeps backups off
// Cloudflare. Backblaze B2 and Scaleway are S3 with their addresses filled
// in (restic's own advice for B2 is its S3 interface).
var targetKinds = []external.Kind{
	{Name: "local", Label: "Folder on this server", Params: []external.Param{
		{Name: "path", Label: "Folder", Type: external.Text, Required: true}}},
	{Name: "s3", Label: "S3-compatible (MinIO and others)", Params: []external.Param{
		{Name: "endpoint", Label: "Endpoint", Type: external.Text, Required: true},
		{Name: "region", Label: "Region", Type: external.Text},
		{Name: "bucket", Label: "Bucket", Type: external.Text, Required: true},
		{Name: "prefix", Label: "Folder in the bucket", Type: external.Text},
		{Name: "access_key", Label: "Access key", Type: external.Text, Required: true},
		{Name: "secret_key", Label: "Secret key", Type: external.Password, Required: true, Secret: true},
		{Name: "use_ssl", Label: "HTTPS", Type: external.Bool, Default: "false"}}},
	{Name: "b2", Label: "Backblaze B2", Params: []external.Param{
		{Name: "region", Label: "Region (us-east-005)", Type: external.Text, Required: true},
		{Name: "bucket", Label: "Bucket", Type: external.Text, Required: true},
		{Name: "prefix", Label: "Folder in the bucket", Type: external.Text},
		{Name: "access_key", Label: "Key ID", Type: external.Text, Required: true},
		{Name: "secret_key", Label: "Application key", Type: external.Password, Required: true, Secret: true}}},
	{Name: "scaleway", Label: "Scaleway Object Storage", Params: []external.Param{
		{Name: "region", Label: "Region (fr-par)", Type: external.Text, Required: true},
		{Name: "bucket", Label: "Bucket", Type: external.Text, Required: true},
		{Name: "prefix", Label: "Folder in the bucket", Type: external.Text},
		{Name: "access_key", Label: "Access key", Type: external.Text, Required: true},
		{Name: "secret_key", Label: "Secret key", Type: external.Password, Required: true, Secret: true}}},
	{Name: "sftp", Label: "SFTP", Params: []external.Param{
		{Name: "host", Label: "Host", Type: external.Text, Required: true},
		{Name: "port", Label: "Port", Type: external.Number},
		{Name: "root", Label: "Folder", Type: external.Text},
		{Name: "username", Label: "Username", Type: external.Text, Required: true},
		{Name: "password", Label: "Password", Type: external.Password, Secret: true},
		{Name: "private_key", Label: "Private key", Type: external.LongText, Secret: true},
		{Name: "passphrase", Label: "Key passphrase", Type: external.Password, Secret: true},
		{Name: "host_key", Label: "Host key fingerprint (SHA256)", Type: external.Text, Required: true}}},
}

// TargetKinds lists where a backup can go, with each kind's fields.
func TargetKinds() []external.Kind { return targetKinds }

func targetKind(name string) (external.Kind, bool) {
	for _, k := range targetKinds {
		if k.Name == name {
			return k, true
		}
	}
	return external.Kind{}, false
}

// Target is a backup's place: its kind, plain settings and secrets.
type Target struct {
	Kind   string            `json:"kind"`
	Params map[string]string `json:"params"`
	Secret map[string]string `json:"secret,omitempty"`
}

func (t Target) get(name string) string {
	if v, ok := t.Secret[name]; ok {
		return v
	}
	return strings.TrimSpace(t.Params[name])
}

// validate names every mistake in t at once.
func (t Target) validate(localRoots []string) error {
	k, ok := targetKind(t.Kind)
	if !ok {
		return fmt.Errorf("unknown kind %q", t.Kind)
	}
	var errs []error
	known := map[string]external.Param{}
	for _, p := range k.Params {
		known[p.Name] = p
		v := t.get(p.Name)
		if p.Required && v == "" {
			errs = append(errs, fmt.Errorf("%s is required", p.Label))
		}
		if v != "" && p.Type == external.Number {
			if n, err := strconv.Atoi(v); err != nil || n < 1 || n > 65535 {
				errs = append(errs, fmt.Errorf("%s must be a port number", p.Label))
			}
		}
		if v != "" && p.Type == external.Bool {
			if _, err := strconv.ParseBool(v); err != nil {
				errs = append(errs, fmt.Errorf("%s must be true or false", p.Label))
			}
		}
	}
	for name := range t.Params {
		if p, ok := known[name]; !ok {
			errs = append(errs, fmt.Errorf("unknown field %q", name))
		} else if p.Secret {
			errs = append(errs, fmt.Errorf("%s must be sent as a secret", p.Label))
		}
	}
	for name := range t.Secret {
		if p, ok := known[name]; !ok || !p.Secret {
			errs = append(errs, fmt.Errorf("unknown secret %q", name))
		}
	}
	switch t.Kind {
	case "local":
		if err := insideRoots(t.get("path"), localRoots); err != nil {
			errs = append(errs, err)
		}
	case "sftp":
		if t.get("password") == "" && t.get("private_key") == "" {
			errs = append(errs, errors.New("a password or a private key is required"))
		}
	case "s3":
		if strings.Contains(t.get("endpoint"), "/") {
			errs = append(errs, errors.New("the endpoint is a host name and port, without https://"))
		}
	}
	for _, f := range []string{"bucket", "prefix", "region"} {
		if strings.ContainsAny(t.get(f), " \\?#") {
			errs = append(errs, fmt.Errorf("%s holds a character it cannot", f))
		}
	}
	return errors.Join(errs...)
}

// insideRoots accepts an absolute folder inside one of the allowed roots.
func insideRoots(dir string, roots []string) error {
	if len(roots) == 0 {
		return errors.New("backups to this server's own disks are not set up (BACKUP_LOCAL_ROOTS)")
	}
	if !filepath.IsAbs(dir) {
		return errors.New("the folder must be an absolute path")
	}
	clean := filepath.Clean(dir)
	for _, r := range roots {
		r = filepath.Clean(r)
		if clean == r || strings.HasPrefix(clean, r+string(filepath.Separator)) {
			return nil
		}
	}
	return fmt.Errorf("%s is not inside a folder allowed for backups (BACKUP_LOCAL_ROOTS)", clean)
}

// Repository names: the backup's own, and the one the master key's
// encrypted copy is kept in, side by side at the target.
const (
	repoData = "data"
	repoKeys = "keys"
)

// opened is a repository ready for restic, and what to close after (the
// SFTP bridge).
type opened struct {
	repo  restic.Repo
	close func()
}

// open makes the restic repository named sub ("data" or "keys") at t,
// unlocked with password.
func (s *Service) open(t Target, sub, password string) (opened, error) {
	r := restic.Repo{Bin: s.d.Config.Restic, Password: password, Cache: filepath.Join(s.d.Config.WorkDir, "cache"),
		Threads: s.d.Config.Threads}
	done := func() {}
	switch t.Kind {
	case "local":
		r.URL = filepath.Join(filepath.Clean(t.get("path")), sub)
	case "s3", "b2", "scaleway":
		endpoint, scheme := t.get("endpoint"), "https"
		switch t.Kind {
		case "b2":
			endpoint = "s3." + t.get("region") + ".backblazeb2.com"
		case "scaleway":
			endpoint = "s3." + t.get("region") + ".scw.cloud"
		case "s3":
			// HTTPS as the form's box shows it: ticked is https, left
			// unticked (a MinIO on a private network) is http.
			if on, _ := strconv.ParseBool(t.get("use_ssl")); !on {
				scheme = "http"
			}
		}
		u := url.URL{Scheme: scheme, Host: endpoint, Path: "/" + path.Join(t.get("bucket"), t.get("prefix"), sub)}
		r.URL = "s3:" + u.String()
		r.Env = []string{"AWS_ACCESS_KEY_ID=" + t.get("access_key"), "AWS_SECRET_ACCESS_KEY=" + t.get("secret_key")}
		if reg := t.get("region"); reg != "" {
			r.Env = append(r.Env, "AWS_DEFAULT_REGION="+reg)
		}
	case "sftp":
		port, _ := strconv.Atoi(t.get("port"))
		// The backend is opened at "/" (or the login folder) and the
		// folder named inside it, so a folder that is not there yet is made
		// with its parents.
		root, inner := "", strings.Trim(t.get("root"), "/")
		if strings.HasPrefix(t.get("root"), "/") {
			root = "/"
		}
		sub = path.Join(inner, sub)
		b, err := sftp.New(sftp.Config{Host: t.get("host"), Port: port, Root: root, Username: t.get("username"),
			Password: t.get("password"), PrivateKey: t.get("private_key"), Passphrase: t.get("passphrase"), HostKey: t.get("host_key")})
		if err != nil {
			return opened{}, err
		}
		srv, err := restserver.Start(storage.NewSub(b, sub))
		if err != nil {
			closeBackend(b)
			return opened{}, err
		}
		r.URL = srv.URL
		done = func() { _ = srv.Close(); closeBackend(b) }
		// The bridge makes its folders when restic creates the repository;
		// the sub-folder itself must be there first.
		if err := b.MakeDir(context.Background(), sub); err != nil {
			done()
			return opened{}, fmt.Errorf("sftp: %w", err)
		}
	default:
		return opened{}, fmt.Errorf("backup: unknown target kind %q", t.Kind)
	}
	return opened{repo: r, close: done}, nil
}

// closeBackend closes a backend that holds a connection.
func closeBackend(b storage.Backend) {
	if c, ok := b.(interface{ Close() error }); ok {
		_ = c.Close()
	}
}
