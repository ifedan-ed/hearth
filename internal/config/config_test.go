package config

import (
	"io/fs"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func files(m map[string]string) func(string) ([]byte, error) {
	return func(p string) ([]byte, error) {
		if v, ok := m[p]; ok {
			return []byte(v), nil
		}
		return nil, &fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist}
	}
}

func base() map[string]string {
	return map[string]string{
		"PUBLIC_URL": "https://hearth.example.com", "DATABASE_URL": "postgres://x", "VALKEY_URL": "redis://v",
		"MASTER_KEY_FILE": "/k", "STORAGE": "local", "STORAGE_DIR": "/data", "SYNC_LINEAGE_DIR": "/lineage",
	}
}

var key = map[string]string{"/k": strings.Repeat("ab", 32) + "\n"}

func TestDefaults(t *testing.T) {
	c, err := load(env(base()), files(key))
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != ":8080" || c.Sessions.Idle != 168*time.Hour || c.Signin.PerNetwork != 300 || !c.Secure() ||
		c.Origin() != "https://hearth.example.com" || len(c.MasterKey) != 32 || c.Errors.Environment != "production" {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestEveryMistakeNamedAtOnce(t *testing.T) {
	m := base()
	delete(m, "DATABASE_URL")
	delete(m, "SYNC_LINEAGE_DIR")
	m["PUBLIC_URL"] = "http://hearth.example.com"
	m["SIGNIN_FAILURES_PER_IP"] = "0"
	m["STORAGE"] = "ftp"
	m["TRUSTED_PROXIES"] = "10.0.0.0/8, nonsense"
	_, err := load(env(m), files(map[string]string{"/k": "short"}))
	if err == nil {
		t.Fatal("expected errors")
	}
	for _, want := range []string{"DATABASE_URL", "PUBLIC_URL", "SIGNIN_FAILURES_PER_IP", "STORAGE", "TRUSTED_PROXIES", "MASTER_KEY_FILE", "SYNC_LINEAGE_DIR"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not name %s: %v", want, err)
		}
	}
}

func TestLocalhostMayBeHTTP(t *testing.T) {
	m := base()
	m["PUBLIC_URL"] = "http://localhost:8080"
	c, err := load(env(m), files(key))
	if err != nil || c.Secure() {
		t.Fatalf("err=%v secure=%v", err, c != nil && c.Secure())
	}
}

func TestS3NeedsItsSettingsAndNeverPrintsTheSecret(t *testing.T) {
	m := base()
	m["STORAGE"] = "s3"
	_, err := load(env(m), files(key))
	for _, want := range []string{"S3_ENDPOINT", "S3_BUCKET", "S3_ACCESS_KEY", "S3_SECRET_KEY_FILE"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("missing %s not named: %v", want, err)
		}
	}
	m["S3_ENDPOINT"], m["S3_BUCKET"], m["S3_ACCESS_KEY"], m["S3_SECRET_KEY_FILE"] = "minio:9000", "b", "ak", "/s"
	f := files(map[string]string{"/k": key["/k"], "/s": "topsecret"})
	c, err := load(env(m), f)
	if err != nil || c.Storage.S3SecretKey != "topsecret" || !c.Storage.S3PathStyle {
		t.Fatalf("err=%v storage=%+v", err, c.Storage)
	}
	m["MASTER_KEY_FILE"] = "/s" // not a key: the message must not quote the file
	_, err = load(env(m), f)
	if err == nil || strings.Contains(err.Error(), "topsecret") {
		t.Fatalf("secret leaked or not refused: %v", err)
	}
}

func TestTrustedProxies(t *testing.T) {
	m := base()
	m["TRUSTED_PROXIES"] = "172.16.0.0/12, 127.0.0.1"
	c, err := load(env(m), files(key))
	if err != nil || len(c.TrustedProxies) != 2 || c.TrustedProxies[1].Bits() != 32 {
		t.Fatalf("err=%v proxies=%v", err, c.TrustedProxies)
	}
}

func TestMediaScanMailOffByDefault(t *testing.T) {
	c, err := load(env(base()), files(key))
	if err != nil {
		t.Fatal(err)
	}
	if c.Media.FFmpegPath != "" || c.Scan.Address != "" || c.Mail.Enabled() || c.Scan.Timeout != 120*time.Second || c.Scan.RetryFor != 60*time.Second {
		t.Fatalf("not off by default: %+v %+v %+v", c.Media, c.Scan, c.Mail)
	}
}

func TestMailAllOrNothing(t *testing.T) {
	m := base()
	m["MAIL_FROM"] = "maintainer@example.org"
	_, err := load(env(m), files(key))
	for _, want := range []string{"MAIL_SMTP_HOST", "MAIL_SMTP_PORT", "MAIL_SMTP_TLS"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("half a mail setup: %s not named: %v", want, err)
		}
	}
	m["MAIL_SMTP_HOST"], m["MAIL_SMTP_PORT"], m["MAIL_SMTP_TLS"] = "smtp.mx.cloudflare.net", "465", "tls"
	m["MAIL_SMTP_USERNAME"], m["MAIL_SMTP_PASSWORD_FILE"] = "api_token", "/tok"
	f := files(map[string]string{"/k": key["/k"], "/tok": "secret-token\n"})
	c, err := load(env(m), f)
	if err != nil || !c.Mail.Enabled() || c.Mail.Password != "secret-token" || c.Mail.FromName != "Hearth" {
		t.Fatalf("%+v %v", c.Mail, err)
	}
	m["MAIL_SMTP_TLS"] = "none"
	if _, err := load(env(m), f); err == nil || !strings.Contains(err.Error(), "localhost") {
		t.Fatalf("unencrypted to a remote relay accepted: %v", err)
	}
	m["MAIL_SMTP_HOST"] = "localhost"
	if _, err := load(env(m), f); err != nil {
		t.Fatalf("local relay refused: %v", err)
	}
	m["MAIL_FROM"] = "Hearth <maintainer@example.org>"
	if _, err := load(env(m), f); err == nil {
		t.Fatal("a sender with a display part accepted")
	}
}

func TestClamAVAddress(t *testing.T) {
	m := base()
	m["CLAMAV_ADDRESS"] = "hearth-clamav:3310"
	m["FFMPEG_PATH"] = "/usr/local/bin/ffmpeg"
	c, err := load(env(m), files(key))
	if err != nil || c.Scan.Address != "hearth-clamav:3310" || c.Media.FFmpegPath == "" {
		t.Fatalf("%+v %v", c.Scan, err)
	}
	m["CLAMAV_RETRY_SECONDS"] = "0"
	if c, err := load(env(m), files(key)); err != nil || c.Scan.RetryFor != 0 {
		t.Fatalf("no wait: %v %v", c.Scan.RetryFor, err)
	}
	m["CLAMAV_RETRY_SECONDS"] = "601"
	if _, err := load(env(m), files(key)); err == nil || !strings.Contains(err.Error(), "CLAMAV_RETRY_SECONDS") {
		t.Fatalf("a wait over ten minutes accepted: %v", err)
	}
	delete(m, "CLAMAV_RETRY_SECONDS")
	m["CLAMAV_ADDRESS"] = "clamav"
	if _, err := load(env(m), files(key)); err == nil || !strings.Contains(err.Error(), "CLAMAV_ADDRESS") {
		t.Fatalf("bad address accepted: %v", err)
	}
}

// LiteLLM stands on its own (Dictate needs only it); search by meaning
// needs it as well as its own settings.
func TestLiteLLM(t *testing.T) {
	m := base()
	m["LITELLM_URL"], m["LITELLM_KEY_FILE"] = "http://litellm:4000/", "/llm"
	c, err := load(env(m), files(map[string]string{"/k": key["/k"], "/llm": "sk-1\n"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.LiteLLM.URL != "http://litellm:4000" || c.LiteLLM.Key != "sk-1" || !c.LiteLLM.Enabled() {
		t.Fatalf("litellm: %+v", c.LiteLLM)
	}
}

// The profile signer: both settings or neither, an http address and a
// secret long enough.
func TestProfileSigner(t *testing.T) {
	m := base()
	c, err := load(env(m), files(key))
	if err != nil || c.ProfileSigner != (ProfileSigner{}) {
		t.Fatalf("unset: %+v %v", c.ProfileSigner, err)
	}
	sec := map[string]string{"/k": key["/k"], "/s": strings.Repeat("s", 40) + "\n", "/short": "abc"}
	m["SIGNER_URL"], m["SIGNER_SECRET_FILE"] = "http://hearth-signer:8090/", "/s"
	if c, err = load(env(m), files(sec)); err != nil || c.ProfileSigner.URL != "http://hearth-signer:8090" || c.ProfileSigner.Secret != strings.Repeat("s", 40) {
		t.Fatalf("set: %+v %v", c.ProfileSigner, err)
	}
	for name, change := range map[string]func(map[string]string){
		"no secret":    func(m map[string]string) { delete(m, "SIGNER_SECRET_FILE") },
		"no address":   func(m map[string]string) { delete(m, "SIGNER_URL") },
		"short secret": func(m map[string]string) { m["SIGNER_SECRET_FILE"] = "/short" },
		"not http":     func(m map[string]string) { m["SIGNER_URL"] = "hearth-signer:8090" },
	} {
		mm := base()
		mm["SIGNER_URL"], mm["SIGNER_SECRET_FILE"] = "http://hearth-signer:8090", "/s"
		change(mm)
		if _, err := load(env(mm), files(sec)); err == nil || !strings.Contains(err.Error(), "SIGNER_") {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// Bitwarden's apps reach Vaultwarden at an https address; http only on
// localhost (the tests' Vaultwarden, where the browser adds security keys).
func TestVaultwardenPublicURL(t *testing.T) {
	m := base()
	m["VAULTWARDEN_URL"], m["VAULTWARDEN_ADMIN_TOKEN_FILE"], m["VAULTWARDEN_EMAIL_DOMAIN"] = "http://hearth-vaultwarden", "/vw", "vault.example.com"
	tok := map[string]string{"/k": key["/k"], "/vw": strings.Repeat("t", 40)}
	for raw, want := range map[string]string{"https://vault.example.com/": "https://vault.example.com", "http://localhost:8186": "http://localhost:8186"} {
		m["VAULTWARDEN_PUBLIC_URL"] = raw
		if c, err := load(env(m), files(tok)); err != nil || c.Passwords.PublicURL != want {
			t.Fatalf("%s: %+v %v", raw, c, err)
		}
	}
	for _, raw := range []string{"http://vault.example.com", "https://vault.example.com/path"} {
		m["VAULTWARDEN_PUBLIC_URL"] = raw
		if _, err := load(env(m), files(tok)); err == nil || !strings.Contains(err.Error(), "VAULTWARDEN_PUBLIC_URL") {
			t.Fatalf("%s accepted: %v", raw, err)
		}
	}
}

// MAIL_ADMIN_URL: empty by default (no console link), an http(s) address
// as given, anything else refused by name.
func TestMailAdminURL(t *testing.T) {
	m := base()
	if c, err := load(env(m), files(key)); err != nil || c.Mailboxes.AdminURL != "" {
		t.Fatalf("default: %+v %v", c, err)
	}
	m["MAIL_ADMIN_URL"] = "https://mail.example.org/admin"
	if c, err := load(env(m), files(key)); err != nil || c.Mailboxes.AdminURL != "https://mail.example.org/admin" {
		t.Fatalf("set: %+v %v", c, err)
	}
	for _, raw := range []string{"mail.example.org", "ftp://mail.example.org", "https://"} {
		m["MAIL_ADMIN_URL"] = raw
		if _, err := load(env(m), files(key)); err == nil || !strings.Contains(err.Error(), "MAIL_ADMIN_URL") {
			t.Fatalf("%s accepted: %v", raw, err)
		}
	}
}

// HEARTH_ROLE: all by default (tests, small installs), web or jobs for
// the two containers of a split deploy, and nothing else.
func TestRole(t *testing.T) {
	for _, tc := range []struct {
		set       string
		want      Role
		web, jobs bool
	}{{"", RoleAll, true, true}, {"all", RoleAll, true, true}, {"web", RoleWeb, true, false}, {"jobs", RoleJobs, false, true}} {
		m := base()
		m["HEARTH_ROLE"] = tc.set
		c, err := load(env(m), files(key))
		if err != nil {
			t.Fatal(tc.set, err)
		}
		if c.Role != tc.want || c.Role.Web() != tc.web || c.Role.Jobs() != tc.jobs {
			t.Errorf("HEARTH_ROLE=%q: %q web %v jobs %v", tc.set, c.Role, c.Role.Web(), c.Role.Jobs())
		}
	}
	m := base()
	m["HEARTH_ROLE"] = "worker"
	if _, err := load(env(m), files(key)); err == nil || !strings.Contains(err.Error(), "HEARTH_ROLE") {
		t.Fatalf("an unknown role: %v", err)
	}
}

// The native apps' minimum builds are optional: none set is no minimum,
// and a value that is not a whole number of zero or more stops the start.
func TestNativeMinBuilds(t *testing.T) {
	c, err := load(env(base()), files(key))
	if err != nil {
		t.Fatal(err)
	}
	if c.NativeMinBuilds.IOS != 0 || c.NativeMinBuilds.MacOS != 0 || c.NativeMinBuilds.Android != 0 {
		t.Fatalf("defaults: %+v", c.NativeMinBuilds)
	}
	m := base()
	m["NATIVE_MIN_BUILD_IOS"], m["NATIVE_MIN_BUILD_MACOS"], m["NATIVE_MIN_BUILD_ANDROID"] = "12", "0", "300"
	c, err = load(env(m), files(key))
	if err != nil {
		t.Fatal(err)
	}
	if c.NativeMinBuilds.IOS != 12 || c.NativeMinBuilds.MacOS != 0 || c.NativeMinBuilds.Android != 300 {
		t.Fatalf("read: %+v", c.NativeMinBuilds)
	}
	m["NATIVE_MIN_BUILD_ANDROID"] = "-1"
	if _, err := load(env(m), files(key)); err == nil || !strings.Contains(err.Error(), "NATIVE_MIN_BUILD_ANDROID") {
		t.Fatalf("a negative minimum: %v", err)
	}
}

// The app releases folder is optional (none: nothing served) and, when
// set, an absolute path.
func TestAppReleasesDir(t *testing.T) {
	c, err := load(env(base()), files(key))
	if err != nil || c.AppReleasesDir != "" {
		t.Fatalf("unset: %q %v", c.AppReleasesDir, err)
	}
	m := base()
	m["APP_RELEASES_DIR"] = "/data/app-releases"
	if c, err = load(env(m), files(key)); err != nil || c.AppReleasesDir != "/data/app-releases" {
		t.Fatalf("set: %q %v", c.AppReleasesDir, err)
	}
	m["APP_RELEASES_DIR"] = "data/app-releases"
	if _, err := load(env(m), files(key)); err == nil || !strings.Contains(err.Error(), "APP_RELEASES_DIR") {
		t.Fatalf("a relative path: %v", err)
	}
}
