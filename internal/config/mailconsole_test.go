package config

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"
)

// consoleKey is a fresh Ed25519 private key in PEM, as openssl writes it.
func consoleKey(t *testing.T) string {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// notEd25519 is a PEM private key of another kind, made for the run.
func notEd25519(t *testing.T) string {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// TestMailConsole: MAIL_CONSOLE_* all three or none, each checked at
// start, and none leaves the console off.
func TestMailConsole(t *testing.T) {
	fs := map[string]string{"/k": key["/k"], "/console.pem": consoleKey(t), "/rsa.pem": notEd25519(t)}
	c, err := load(env(base()), files(fs))
	if err != nil || c.MailConsole.On() {
		t.Fatalf("off by default: %v %+v", err, c.MailConsole)
	}

	m := base()
	m["MAIL_CONSOLE_URL"] = "https://mail-admin.example.org/"
	m["MAIL_CONSOLE_ACCOUNT"] = "admin@example.org"
	m["MAIL_CONSOLE_SIGNING_KEY_FILE"] = "/console.pem"
	c, err = load(env(m), files(fs))
	if err != nil {
		t.Fatal(err)
	}
	if !c.MailConsole.On() || c.MailConsole.Origin() != "https://mail-admin.example.org" || c.MailConsole.Account != "admin@example.org" || len(c.MailConsole.Key) != ed25519.PrivateKeySize {
		t.Fatalf("not read: %+v", c.MailConsole)
	}

	// Another port of Hearth's own host: Hearth starts, the console is off.
	for _, u := range []string{"https://hearth.example.com:8443", "https://Hearth.example.com"} {
		m["MAIL_CONSOLE_URL"] = u
		c, err = load(env(m), files(fs))
		if err != nil || c.MailConsole.On() || !c.MailConsole.OnHearthsHost {
			t.Errorf("%s: %v %+v", u, err, c.MailConsole)
		}
	}
	m["MAIL_CONSOLE_URL"] = "https://mail-admin.example.org/"

	for name, change := range map[string]map[string]string{
		"one missing":        {"MAIL_CONSOLE_ACCOUNT": ""},
		"http":               {"MAIL_CONSOLE_URL": "http://mail-admin.example.org"},
		"a path":             {"MAIL_CONSOLE_URL": "https://example.org/console"},
		"no domain":          {"MAIL_CONSOLE_ACCOUNT": "admin"},
		"a master user":      {"MAIL_CONSOLE_ACCOUNT": "ann%admin@example.org"},
		"Hearth's own host":  {"MAIL_CONSOLE_URL": "https://hearth.example.com"},
		"no key file":        {"MAIL_CONSOLE_SIGNING_KEY_FILE": "/missing.pem"},
		"not an Ed25519 key": {"MAIL_CONSOLE_SIGNING_KEY_FILE": "/rsa.pem"},
	} {
		bad := map[string]string{}
		for k, v := range m {
			bad[k] = v
		}
		for k, v := range change {
			bad[k] = v
		}
		_, err := load(env(bad), files(fs))
		if err == nil || !strings.Contains(err.Error(), "MAIL_CONSOLE_") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
