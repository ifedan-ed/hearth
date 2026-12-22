package config

import (
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPlugNmeetConfiguration(t *testing.T) {
	envs := base()
	read := files(map[string]string{"/k": key["/k"], "/api": "provider-key\n", "/secret": strings.Repeat("x", 32) + "\n", "/short": "short-secret"})
	c, err := load(env(envs), read)
	if err != nil || c.PlugNmeet != (PlugNmeet{}) {
		t.Fatal("default connector must be off", err)
	}
	envs["PLUGNMEET_API_KEY_FILE"] = "/api"
	if _, err := load(env(envs), read); err == nil || !strings.Contains(err.Error(), "PLUGNMEET_URL") ||
		!strings.Contains(err.Error(), "PLUGNMEET_API_SECRET_FILE") {
		t.Fatal("incomplete provider was not refused", err)
	}
	envs["PLUGNMEET_API_SECRET_FILE"] = "/secret"
	for _, raw := range []string{"http://meet.example.org", "https://hearth.example.com:9443",
		"https://HEARTH.example.com.", "https://guest:password@meet.example.org",
		"https://meet.example.org/api", "https://meet.example.org/?token=test", "https://meet.example.org/#test"} {
		envs["PLUGNMEET_URL"] = raw
		if _, err := load(env(envs), read); err == nil || !strings.Contains(err.Error(), "PLUGNMEET_URL") ||
			strings.Contains(err.Error(), raw) || strings.Contains(err.Error(), "provider-key") {
			t.Fatalf("invalid origin %q accepted or exposed", raw)
		}
	}
	envs["PLUGNMEET_URL"] = "https://meet.example.org"
	envs["PLUGNMEET_API_SECRET_FILE"] = "/short"
	if _, err := load(env(envs), read); err == nil || strings.Contains(err.Error(), "short-secret") {
		t.Fatal("weak secret accepted or printed")
	}
	envs["PLUGNMEET_API_SECRET_FILE"] = "/secret"
	c, err = load(env(envs), read)
	if err != nil || c.Talk.Enabled || c.PlugNmeet.URL != "https://meet.example.org" ||
		c.PlugNmeet.Key != "provider-key" || c.PlugNmeet.Secret != strings.Repeat("x", 32) || c.PlugNmeet.RootCAs != nil {
		t.Fatal("meeting service was coupled to chat or not configured", err)
	}
	if c.PlugNmeet.Recording {
		t.Fatal("recording must be off by default")
	}
	envs["PLUGNMEET_RECORDING"] = "true"
	if c, err = load(env(envs), read); err != nil || !c.PlugNmeet.Recording {
		t.Fatal("recording was not turned on", err)
	}
}

func TestPlugNmeetCAFile(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	cert := srv.Certificate()
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
	data := map[string]string{"/k": key["/k"], "/api": "provider-key", "/secret": strings.Repeat("x", 32)}
	envs := base()
	envs["PLUGNMEET_CA_FILE"] = "/ca"
	if _, err := load(env(envs), files(data)); err == nil || !strings.Contains(err.Error(), "PLUGNMEET_URL") {
		t.Fatal("a CA alone must not enable the connector")
	}
	envs["PLUGNMEET_URL"] = "https://meet.example.org"
	envs["PLUGNMEET_API_KEY_FILE"] = "/api"
	envs["PLUGNMEET_API_SECRET_FILE"] = "/secret"
	if _, err := load(env(envs), files(data)); err == nil || !strings.Contains(err.Error(), "PLUGNMEET_CA_FILE") {
		t.Fatal("an unreadable CA file was accepted")
	}
	for _, invalid := range []string{"", "wrong-file", "-----BEGIN CERTIFICATE-----\nbroken\n" + ca,
		"-----BEGIN CERTIFICATE-----\nAQID\n-----END CERTIFICATE-----\n", ca + "-----BEGIN PRIVATE KEY-----\nwrong-file"} {
		data["/ca"] = invalid
		if _, err := load(env(envs), files(data)); err == nil || !strings.Contains(err.Error(), "PLUGNMEET_CA_FILE") ||
			strings.Contains(err.Error(), "wrong-file") || strings.Contains(err.Error(), "BEGIN") {
			t.Fatal("an invalid CA was accepted or its contents printed")
		}
	}
	data["/ca"] = "\n" + ca + "\n" + ca
	cfg, err := load(env(envs), files(data))
	want := x509.NewCertPool()
	want.AddCert(cert)
	if err != nil || cfg.PlugNmeet.RootCAs == nil || !cfg.PlugNmeet.RootCAs.Equal(want) {
		t.Fatal("the configured CA bundle must be the entire trust pool", err)
	}
}
