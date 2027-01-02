package config

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/telemetry"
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

// The public address is compared with what browsers send as Origin.
func TestPublicURLAsBrowsersWriteIt(t *testing.T) {
	for in, want := range map[string]string{
		"https://Hearth.Example.org": "https://hearth.example.org", "https://hearth.example.org:443/": "https://hearth.example.org",
		"https://hearth.example.org:8443": "https://hearth.example.org:8443", "http://localhost:80": "http://localhost",
	} {
		m := base()
		m["PUBLIC_URL"] = in
		c, err := load(env(m), files(key))
		if err != nil || c.Origin() != want {
			t.Errorf("%s: %v %v", in, c, err)
		}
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

func TestTelemetry(t *testing.T) {
	for _, c := range []struct {
		set  map[string]string
		want telemetry.Signals
		bad  string
	}{
		{nil, telemetry.Signals{}, ""},
		{map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://collector:4318"}, telemetry.Signals{Traces: true, Logs: true, Metrics: true}, ""},
		{map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://tempo:4318", "OTEL_LOGS_EXPORTER": "none", "OTEL_METRICS_EXPORTER": "none"}, telemetry.Signals{Traces: true}, ""},
		{map[string]string{"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT": "http://loki:3100/otlp/v1/logs"}, telemetry.Signals{Logs: true}, ""},
		{map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "collector:4318"}, telemetry.Signals{}, "OTEL_EXPORTER_OTLP_ENDPOINT"},
		{map[string]string{"OTEL_TRACES_EXPORTER": "zipkin"}, telemetry.Signals{}, "OTEL_TRACES_EXPORTER"},
	} {
		m := base()
		maps.Copy(m, c.set)
		got, err := load(env(m), files(key))
		switch {
		case c.bad != "":
			if err == nil || !strings.Contains(err.Error(), c.bad) {
				t.Errorf("%v: %v", c.set, err)
			}
		case err != nil || got.Telemetry != c.want:
			t.Errorf("%v: %+v %v, want %+v", c.set, got, err, c.want)
		}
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
	if err != nil || !c.Mail.Enabled() || c.Mail.Password != "secret-token" || c.Mail.FromName != "Hearth Suite" {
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

// OCR_PROVIDER: local by default; google-vision needs its key file (read,
// never printed), mistral the LiteLLM proxy; anything else, or one
// missing what it needs, stops the start with the setting named.
func TestOCRProvider(t *testing.T) {
	c, err := load(env(base()), files(key))
	if err != nil || c.OCR.Provider != OCRLocal {
		t.Fatalf("default: %q, %v", c.OCR.Provider, err)
	}
	m := base()
	m["OCR_PROVIDER"] = "google-vision"
	if _, err := load(env(m), files(key)); err == nil || !strings.Contains(err.Error(), "GOOGLE_VISION_API_KEY_FILE") {
		t.Fatalf("google-vision without a key: %v", err)
	}
	m["GOOGLE_VISION_API_KEY_FILE"] = "/gv"
	if _, err := load(env(m), files(key)); err == nil || !strings.Contains(err.Error(), "GOOGLE_VISION_API_KEY_FILE") {
		t.Fatalf("google-vision with its key file missing: %v", err)
	}
	c, err = load(env(m), files(map[string]string{"/k": key["/k"], "/gv": "AIza-secret\n"}))
	if err != nil || c.OCR.Provider != OCRGoogleVision || c.OCR.GoogleVisionKey != "AIza-secret" {
		t.Fatalf("google-vision: %q, %v", c.OCR.Provider, err)
	}
	m = base()
	m["OCR_PROVIDER"] = "mistral"
	if _, err := load(env(m), files(key)); err == nil || !strings.Contains(err.Error(), "LITELLM_URL") {
		t.Fatalf("mistral without the proxy: %v", err)
	}
	m["LITELLM_URL"], m["LITELLM_KEY_FILE"] = "http://litellm:4000", "/llm"
	if c, err := load(env(m), files(map[string]string{"/k": key["/k"], "/llm": "sk-1\n"})); err != nil || c.OCR.Provider != OCRMistral {
		t.Fatalf("mistral: %q, %v", c.OCR.Provider, err)
	}
	m = base()
	m["OCR_PROVIDER"] = "tesseract"
	if _, err := load(env(m), files(key)); err == nil || !strings.Contains(err.Error(), "OCR_PROVIDER") {
		t.Fatalf("an unknown provider: %v", err)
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

// TestRestoreGuardPlaces (SYNC_RESTORE_GUARD): folder is the default and
// needs SYNC_LINEAGE_DIR; kubernetes needs a ConfigMap's name; each
// refuses the other's setting, so the value never has two places.
func TestRestoreGuardPlaces(t *testing.T) {
	cases := []struct {
		name       string
		set        map[string]string
		mode, dir  string
		configMap  string
		wantErrors []string
	}{
		{name: "folder by default", set: map[string]string{}, mode: "folder", dir: "/lineage"},
		{name: "folder named", set: map[string]string{"SYNC_RESTORE_GUARD": "folder"}, mode: "folder", dir: "/lineage"},
		{name: "folder without its folder", set: map[string]string{"SYNC_RESTORE_GUARD": "folder", "SYNC_LINEAGE_DIR": ""},
			wantErrors: []string{"SYNC_LINEAGE_DIR must be set"}},
		{name: "folder with a ConfigMap", set: map[string]string{"SYNC_RESTORE_GUARD_CONFIGMAP": "hearth-sync-guard"},
			wantErrors: []string{"SYNC_RESTORE_GUARD_CONFIGMAP is set but SYNC_RESTORE_GUARD is folder"}},
		{name: "kubernetes", set: map[string]string{"SYNC_RESTORE_GUARD": "kubernetes", "SYNC_LINEAGE_DIR": "", "SYNC_RESTORE_GUARD_CONFIGMAP": "hearth-sync-guard"},
			mode: "kubernetes", configMap: "hearth-sync-guard"},
		{name: "kubernetes with a folder too", set: map[string]string{"SYNC_RESTORE_GUARD": "kubernetes", "SYNC_RESTORE_GUARD_CONFIGMAP": "hearth-sync-guard"},
			wantErrors: []string{"SYNC_LINEAGE_DIR is set but SYNC_RESTORE_GUARD is kubernetes"}},
		{name: "kubernetes without a name", set: map[string]string{"SYNC_RESTORE_GUARD": "kubernetes", "SYNC_LINEAGE_DIR": ""},
			wantErrors: []string{"SYNC_RESTORE_GUARD_CONFIGMAP must be set"}},
		{name: "kubernetes with a bad name", set: map[string]string{"SYNC_RESTORE_GUARD": "kubernetes", "SYNC_LINEAGE_DIR": "", "SYNC_RESTORE_GUARD_CONFIGMAP": "Hearth_Guard"},
			wantErrors: []string{"not a Kubernetes object name"}},
		{name: "kubernetes with both wrong", set: map[string]string{"SYNC_RESTORE_GUARD": "kubernetes"},
			wantErrors: []string{"SYNC_LINEAGE_DIR is set", "SYNC_RESTORE_GUARD_CONFIGMAP must be set"}},
		{name: "an unknown place", set: map[string]string{"SYNC_RESTORE_GUARD": "nfs"},
			wantErrors: []string{"SYNC_RESTORE_GUARD must be one of folder, kubernetes"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := base()
			for k, v := range tc.set {
				m[k] = v
			}
			c, err := load(env(m), files(key))
			if len(tc.wantErrors) > 0 {
				for _, want := range tc.wantErrors {
					if err == nil || !strings.Contains(err.Error(), want) {
						t.Errorf("want %q in %v", want, err)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if f := c.Files; f.SyncRestoreGuard != tc.mode || f.SyncLineageDir != tc.dir || f.SyncRestoreGuardConfigMap != tc.configMap {
				t.Fatalf("got %q %q %q", f.SyncRestoreGuard, f.SyncLineageDir, f.SyncRestoreGuardConfigMap)
			}
		})
	}
}

// The channel to Hearth Mail: its listener and key together or not at
// all, the key long enough, and never the public listener's address.
func TestMailChannel(t *testing.T) {
	m := base()
	c, err := load(env(m), files(key))
	if err != nil || c.MailChannel.Enabled() {
		t.Fatalf("unset: %+v %v", c.MailChannel, err)
	}
	long := strings.Repeat("k", 32)
	sec := map[string]string{"/k": key["/k"], "/mk": long + "\n", "/short": strings.Repeat("k", 31), "/empty": "\n"}
	set := func() map[string]string {
		mm := base()
		mm["INTERNAL_LISTEN"], mm["MAIL_SERVICE_KEY_FILE"] = "172.31.187.2:8081", "/mk"
		return mm
	}
	if c, err = load(env(set()), files(sec)); err != nil || c.MailChannel != (MailChannel{Listen: "172.31.187.2:8081", Key: long}) {
		t.Fatalf("set: %+v %v", c.MailChannel, err)
	}
	for name, tc := range map[string]struct {
		change func(map[string]string)
		says   string
	}{
		"no key":          {func(m map[string]string) { delete(m, "MAIL_SERVICE_KEY_FILE") }, "INTERNAL_LISTEN is set without MAIL_SERVICE_KEY_FILE"},
		"no listener":     {func(m map[string]string) { delete(m, "INTERNAL_LISTEN") }, "MAIL_SERVICE_KEY_FILE is set without INTERNAL_LISTEN"},
		"short key":       {func(m map[string]string) { m["MAIL_SERVICE_KEY_FILE"] = "/short" }, "shorter than 32"},
		"empty key":       {func(m map[string]string) { m["MAIL_SERVICE_KEY_FILE"] = "/empty" }, "MAIL_SERVICE_KEY_FILE"},
		"missing file":    {func(m map[string]string) { m["MAIL_SERVICE_KEY_FILE"] = "/none" }, "MAIL_SERVICE_KEY_FILE"},
		"not an address":  {func(m map[string]string) { m["INTERNAL_LISTEN"] = "8081" }, "INTERNAL_LISTEN must be"},
		"public listener": {func(m map[string]string) { m["LISTEN"], m["INTERNAL_LISTEN"] = "10.0.0.2:8080", "10.0.0.2:8080" }, "address of its own"},
		"metrics listener": {func(m map[string]string) {
			m["METRICS_LISTEN"], m["INTERNAL_LISTEN"] = "10.0.0.2:9090", "10.0.0.2:9090"
		}, "address of its own"},
		// All interfaces, however written, and a name: refused, never served quietly.
		"no host":     {func(m map[string]string) { m["INTERNAL_LISTEN"] = ":8081" }, "not a name and not all interfaces"},
		"any IPv4":    {func(m map[string]string) { m["INTERNAL_LISTEN"] = "0.0.0.0:8081" }, "not a name and not all interfaces"},
		"any IPv6":    {func(m map[string]string) { m["INTERNAL_LISTEN"] = "[::]:8081" }, "not a name and not all interfaces"},
		"any, mapped": {func(m map[string]string) { m["INTERNAL_LISTEN"] = "[::ffff:0.0.0.0]:8081" }, "not a name and not all interfaces"},
		"any, zoned":  {func(m map[string]string) { m["INTERNAL_LISTEN"] = "[::%eth0]:8081" }, "not a name and not all interfaces"},
		"a host name": {func(m map[string]string) { m["INTERNAL_LISTEN"] = "hearth:8081" }, "not a name and not all interfaces"},
	} {
		mm := set()
		tc.change(mm)
		if _, err := load(env(mm), files(sec)); err == nil || !strings.Contains(err.Error(), tc.says) {
			t.Fatalf("%s: %v", name, err)
		}
		// The key itself is never in a message.
		if _, err := load(env(mm), files(sec)); err != nil && strings.Contains(err.Error(), "kkkk") {
			t.Fatalf("%s: the key is in the message: %v", name, err)
		}
	}
}

// SCRATCH_DIR is swept of "hearth-*" at each start, so it is refused when
// it is a data folder, inside one or holds one; a folder apart is taken.
func TestScratchDirApartFromData(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"files", "files/tmp", "lineage", "scratch", "backups"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	at := func(p string) string { return filepath.Join(root, p) }
	for _, c := range []struct {
		scratch, refused string
	}{
		{at("files"), "STORAGE_DIR"},
		{at("files/tmp"), "STORAGE_DIR"},
		{root, "STORAGE_DIR"},
		{at("lineage"), "SYNC_LINEAGE_DIR"},
		{at("backups"), "BACKUP_LOCAL_ROOTS[0]"},
		{at("scratch"), ""},
		{"scratch", "absolute"},
	} {
		m := base()
		m["STORAGE_DIR"], m["SYNC_LINEAGE_DIR"], m["BACKUP_LOCAL_ROOTS"] = at("files"), at("lineage"), at("backups")
		m["SCRATCH_DIR"] = c.scratch
		_, err := load(env(m), files(key))
		switch {
		case c.refused == "" && err != nil:
			t.Errorf("%s refused: %v", c.scratch, err)
		case c.refused != "" && (err == nil || !strings.Contains(err.Error(), c.refused)):
			t.Errorf("%s: want refused naming %s, got %v", c.scratch, c.refused, err)
		}
	}
}

// APPS_OFF names apps by their ids; one Hearth does not know, or Files,
// which every app stands on, stops the start.
func TestAppsOff(t *testing.T) {
	m := base()
	m["APPS_OFF"] = " deck, forms ,"
	c, err := load(env(m), files(key))
	if err != nil || !slices.Equal(c.AppsOff, []string{"deck", "forms"}) {
		t.Fatalf("%v %v", c, err)
	}
	for _, id := range []string{"files", "chess"} {
		m["APPS_OFF"] = "deck," + id
		if _, err := load(env(m), files(key)); err == nil || !strings.Contains(err.Error(), `APPS_OFF: "`+id+`"`) {
			t.Errorf("%s: %v", id, err)
		}
	}
}
