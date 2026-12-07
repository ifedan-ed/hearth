//go:build kerberos_interop

package httpapi_test

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jcmturner/gokrb5/v8/credentials"
	"github.com/jcmturner/gokrb5/v8/keytab"
	"github.com/jcmturner/gokrb5/v8/messages"

	"hearth/internal/kerberos/kdctest"
)

// Kerberos sign-in against the directories people run (Maintainer,
// 2026-12-07: "prove" them), beyond the MIT KDC of TestKerberosRealKDC:
// Active Directory (a Samba AD DC: AD's own Kerberos, a PAC in every
// ticket, the SPN and keytab made as setspn and ktpass make them) and
// FreeIPA (its own server image, ipa service-add and ipa-getkeytab). In
// each, a user of the directory signs in to Hearth, from a computer
// joined to it (MIT's client, the directory's KDC), with curl --negotiate,
// the session cookie opens /auth/me, and MIT's GSS-API library accepts
// Hearth's mutual-authentication answer. Built only with
// -tags kerberos_interop (kerberos_interop_skip_test.go says so
// elsewhere): the directories take minutes and gigabytes, so they run on
// the test machine, not in every suite.

// signInFrom runs the joined computer's side (kdctest.Computer) after
// kinit (the script's start): curl --negotiate signs in,
// the cookie opens /auth/me, mutual.py checks the AP-REP; then it hands
// back the credential cache, whose ticket for Hearth the caller may read.
func signInFrom(t *testing.T, d *kdctest.Domain, kinit, base string) (out string, ccache []byte) {
	t.Helper()
	url := base + "/api/v1/auth/kerberos"
	out = string(d.Sh(t, `export KRB5CCNAME=FILE:/tmp/hearth-test-cc
`+kinit+`
echo "--- head"; curl -sS --negotiate -u : -X POST -c /tmp/jar -D - -o /tmp/body `+url+`
echo "--- body"; cat /tmp/body; echo
echo "--- me"; curl -sS -b /tmp/jar `+base+`/api/v1/auth/me; echo
echo "--- mutual"; python3 - `+url+`
echo "--- ccache"; base64 -w0 /tmp/hearth-test-cc; echo
`, kdctest.MutualPy()))
	cc, err := base64.StdEncoding.DecodeString(strings.TrimSpace(section(out, "ccache")))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the exchange:\n%s", strings.Split(out, "--- ccache")[0])
	head := section(out, "head")
	if !strings.Contains(head, "HTTP/1.1 200") || !strings.Contains(strings.ToLower(head), "www-authenticate: negotiate ") ||
		!strings.Contains(strings.ToLower(head), "set-cookie: hearth=") {
		t.Fatalf("curl --negotiate was not signed in:\n%s", head)
	}
	if b := section(out, "body"); !strings.Contains(b, `"signedIn":true`) || !strings.Contains(b, `"username":"alice"`) {
		t.Fatalf("not signed in as alice: %s", b)
	}
	if me := section(out, "me"); !strings.Contains(me, `"username":"alice"`) {
		t.Fatalf("the session does not open /auth/me: %s", me)
	}
	if m := section(out, "mutual"); !strings.Contains(m, "status: 200") || !strings.Contains(m, "mutual: ok") {
		t.Fatalf("MIT's GSS-API did not accept Hearth's mutual authentication:\n%s", m)
	}
	return out, cc
}

// throwawayPassword is a directory account's password for one run, made
// now (never written in the code): random, with the upper and lower case
// letter, digit and sign AD's and FreeIPA's complexity rules ask for.
func throwawayPassword() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "Tw-" + hex.EncodeToString(b) + "-9Z"
}

// port is the test's Hearth's port on 127.0.0.1.
func port(e *env) string {
	_, p, _ := strings.Cut(strings.TrimPrefix(e.base, "http://"), ":")
	return p
}

// serviceTicket reads Hearth's ticket from a credential cache and opens
// it with the keytab, as Hearth did: whether it carries a PAC, and
// whether the PAC is sound (its signature by the keytab's key checked).
func serviceTicket(t *testing.T, ccache, kt []byte, host string) (pac bool, err error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cc")
	if err := os.WriteFile(path, ccache, 0o600); err != nil {
		t.Fatal(err)
	}
	cc, err := credentials.LoadCCache(path)
	if err != nil {
		t.Fatal(err)
	}
	k := keytab.New()
	if err := k.Unmarshal(kt); err != nil {
		t.Fatal(err)
	}
	for _, c := range cc.GetEntries() {
		if c.Server.PrincipalName.PrincipalNameString() != "HTTP/"+host {
			continue
		}
		var tkt messages.Ticket
		if err := tkt.Unmarshal(c.Ticket); err != nil {
			t.Fatal(err)
		}
		if err := tkt.DecryptEncPart(k, nil); err != nil {
			t.Fatalf("the keytab does not open the directory's ticket: %v", err)
		}
		pac, _, err := tkt.GetPACType(k, nil, log.New(io.Discard, "", 0))
		return pac, err
	}
	t.Fatalf("no ticket for HTTP/%s in the cache", host)
	return false, nil
}

// kerberosOn saves Kerberos sign-in for the directory's realm and keytab
// and links alice's account to the realm's alice.
func kerberosOn(t *testing.T, admin *client, realm, host string, kt []byte) {
	t.Helper()
	saved := must(t, admin.do("PUT", "/api/v1/admin/kerberos", map[string]any{"enabled": true, "realm": realm, "spn": "HTTP/" + host + "@" + realm,
		"mapping": "username", "unknown": "refuse", "strong": false, "silent": false, "keytab": base64.StdEncoding.EncodeToString(kt)}), 200)
	if st := saved.body["status"].(map[string]any); st["loads"] != true || st["holdsSpn"] != true {
		t.Fatalf("the directory's keytab: %s", saved.raw)
	}
	// alice's account was not made by Kerberos: it is reached through its
	// link (TestKerberosNeedsLink).
	must(t, kerberosLink(t, admin, "alice", "alice@"+realm), 200)
}

// TestKerberosActiveDirectory: an Active Directory domain (Samba AD DC),
// its service account with the SPN HTTP/hearth.samdom.test and the keytab
// exported for it; alice, a domain user, signs in from a joined computer.
// Her ticket for Hearth carries a PAC, whose signatures check with the
// keytab; Hearth reads past it.
func TestKerberosActiveDirectory(t *testing.T) {
	e := newEnv(t)
	e.user("root", true, "user")
	e.user("alice", false, "user")
	const host = "hearth.samdom.test"
	alicePw := throwawayPassword()
	d := kdctest.StartSamba(t, "SAMDOM.TEST", "SAMDOM", host, kdctest.User{Name: "alice", Password: alicePw})
	pc := kdctest.Computer(t, d)
	kt := d.File(t, "/srv/http.keytab")
	admin := e.client()
	must(t, admin.signin("root", pw), 200)
	kerberosOn(t, admin, "SAMDOM.TEST", host, kt)
	_, cc := signInFrom(t, pc, "echo '"+alicePw+"' | kinit alice >/dev/null; klist -e", "http://"+host+":"+port(e))
	pac, err := serviceTicket(t, cc, kt, host)
	if !pac || err != nil {
		t.Fatalf("Active Directory's ticket: PAC %v, %v", pac, err)
	}
}

// TestKerberosFreeIPA: a FreeIPA server (its own image, installed
// unattended), Hearth's host and service added with ipa host-add and
// ipa service-add and its keytab fetched with ipa-getkeytab; alice, an
// IPA user, signs in from the server's own enrolled shell.
func TestKerberosFreeIPA(t *testing.T) {
	e := newEnv(t)
	e.user("root", true, "user")
	e.user("alice", false, "user")
	const host, realm = "hearth.ipa.test", "IPA.TEST"
	admin := throwawayPassword()
	d := kdctest.StartFreeIPA(t, realm, "ipa.test", host, admin)
	d.Sh(t, `export KRB5CCNAME=FILE:/tmp/admin-cc
echo `+admin+` | kinit admin >/dev/null
ipa host-add `+host+` --force >/dev/null
ipa service-add HTTP/`+host+` --force >/dev/null
ipa-getkeytab -s ipa.ipa.test -p HTTP/`+host+` -k /tmp/http.keytab >/dev/null
chmod 644 /tmp/http.keytab
ipa user-add alice --first Alice --last Test >/dev/null
ipa-getkeytab -s ipa.ipa.test -p alice -k /tmp/alice.keytab >/dev/null
kdestroy
`, nil)
	kt := d.File(t, "/tmp/http.keytab")
	a := e.client()
	must(t, a.signin("root", pw), 200)
	kerberosOn(t, a, realm, host, kt)
	pc := kdctest.Computer(t, d)
	pc.Sh(t, "base64 -d > /tmp/alice.keytab", []byte(base64.StdEncoding.EncodeToString(d.File(t, "/tmp/alice.keytab"))))
	_, cc := signInFrom(t, pc, "kinit -kt /tmp/alice.keytab alice; klist -e", "http://"+host+":"+port(e))
	// FreeIPA puts a PAC in the ticket too. Hearth does not read PACs;
	// gokrb5's own PAC check refuses FreeIPA's (its service checksum,
	// 2026-12-07), which is one reason it stays unread.
	pac, err := serviceTicket(t, cc, kt, host)
	t.Logf("FreeIPA's ticket for Hearth: PAC %v (gokrb5's check: %v)", pac, err)
	if !pac {
		t.Fatal("FreeIPA's ticket carries no PAC: the test no longer shows Hearth reads past one")
	}
}
