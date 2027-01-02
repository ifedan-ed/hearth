package config

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"net/url"
	"strings"
)

// MailConsole is Hearth Mail's admin console signed in through Hearth
// (internal/mailconsole): Hearth's admins open the console from
// Administration with their Hearth sign-in, and the console signs in to
// the mail server with a short signed assertion instead of a second
// password. All three settings or none; none: Hearth has nothing to do
// with the console and shows no button for it.
type MailConsole struct {
	// MAIL_CONSOLE_URL: the console's address (its origin, such as
	// https://mail-admin.example.org; a host of its own, never Hearth's).
	// The gate's cookie is set for this host, the console's sign-in must
	// return here, and it is the assertion's audience.
	URL *url.URL
	// MAIL_CONSOLE_ACCOUNT: the mail server's admin account a Hearth
	// admin signs in to the console as, by its address
	// (admin@example.org). The mail server checks it exists and is an
	// admin.
	Account string
	// MAIL_CONSOLE_SIGNING_KEY_FILE: a file holding Hearth's Ed25519
	// private key (PEM, PKCS #8: `openssl genpkey -algorithm ed25519`).
	// The mail server is given the matching public key.
	Key ed25519.PrivateKey
	// OnHearthsHost: the settings are complete, but MAIL_CONSOLE_URL is
	// another port of Hearth's own host, so the console stays off
	// (internal/app says so in the log).
	OnHearthsHost bool
}

// On says whether the console signs in through Hearth.
func (m MailConsole) On() bool { return m.URL != nil }

// Origin is the console's origin, as the assertion's audience names it.
func (m MailConsole) Origin() string { return m.URL.Scheme + "://" + m.URL.Host }

// mailConsole reads MAIL_CONSOLE_*: all three or none, each checked here
// so a mistake stops the start rather than a sign-in. hearth is Hearth's
// own address (PUBLIC_URL).
func (r *reader) mailConsole(hearth *url.URL) MailConsole {
	keys := []string{"MAIL_CONSOLE_URL", "MAIL_CONSOLE_ACCOUNT", "MAIL_CONSOLE_SIGNING_KEY_FILE"}
	set := 0
	for _, k := range keys {
		if r.str(k, "") != "" {
			set++
		}
	}
	if set == 0 {
		return MailConsole{}
	}
	if set != len(keys) {
		r.fail("MAIL_CONSOLE_URL, MAIL_CONSOLE_ACCOUNT and MAIL_CONSOLE_SIGNING_KEY_FILE go together: all three or none")
		return MailConsole{}
	}
	m := MailConsole{Account: r.str("MAIL_CONSOLE_ACCOUNT", "")}

	raw := strings.TrimRight(r.str("MAIL_CONSOLE_URL", ""), "/")
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" ||
		// http only on this machine itself: the tests' console.
		!(u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")) {
		r.fail("MAIL_CONSOLE_URL must be the console's address like https://mail-admin.example.org (https, no path)")
	} else {
		m.URL = u
	}

	// An address the mail server knows as an account: one line, no
	// spaces, no master-user form ("%"), one "@" with a domain after it.
	local, domain, ok := strings.Cut(m.Account, "@")
	if !ok || local == "" || !hostName.MatchString(strings.ToLower(domain)) || strings.ContainsAny(m.Account, " \t\r\n%<>") || len(m.Account) > 254 {
		r.fail("MAIL_CONSOLE_ACCOUNT must be the mail server admin account's address, like admin@example.org")
	}

	// The gate's cookie and Hearth's own must never share a host, and
	// cookies know no ports. Another port was allowed once: a server set up
	// so starts, without the console.
	if m.URL != nil && hearth != nil {
		if m.URL.Host == hearth.Host {
			r.fail("MAIL_CONSOLE_URL is Hearth's own address; the console has a host of its own")
		}
		m.OnHearthsHost = strings.EqualFold(strings.TrimSuffix(m.URL.Hostname(), "."), strings.TrimSuffix(hearth.Hostname(), "."))
	}

	m.Key = r.ed25519Key("MAIL_CONSOLE_SIGNING_KEY_FILE")
	if m.Key == nil || m.OnHearthsHost {
		// Off, not half on.
		m.URL = nil
	}
	return m
}

// ed25519Key reads an Ed25519 private key in PEM (PKCS #8) from the file
// the setting names. Never a key in an error message.
func (r *reader) ed25519Key(key string) ed25519.PrivateKey {
	v := r.secretFile(key)
	if v == "" {
		return nil
	}
	block, _ := pem.Decode([]byte(v))
	if block == nil || block.Type != "PRIVATE KEY" {
		r.fail("%s: not a PEM private key (make one with openssl genpkey -algorithm ed25519)", key)
		return nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	k, ok := parsed.(ed25519.PrivateKey)
	if err != nil || !ok {
		r.fail("%s: not an Ed25519 private key", key)
		return nil
	}
	return k
}
