package signer

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/digitorus/pkcs7"
	"software.sslmate.com/src/go-pkcs12"

	"hearth/internal/mobileconfig"
	"hearth/internal/signer/api"
)

const domain = "hearth.test"

// --------------------------------------------------------------- fixtures --

// pki is a test root, an intermediate under it and certificates issued by
// the intermediate, as a public authority's chain is laid out.
type pki struct {
	t        *testing.T
	root     *x509.Certificate
	rootKey  crypto.Signer
	inter    *x509.Certificate
	interKey crypto.Signer
	roots    *x509.CertPool
}

func newKey(t *testing.T) *ecdsa.PrivateKey {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

var serial int64 = 1

func issue(t *testing.T, tmpl *x509.Certificate, parent *x509.Certificate, pub crypto.PublicKey, signer crypto.Signer) *x509.Certificate {
	serial++
	tmpl.SerialNumber = big.NewInt(serial)
	if parent == nil {
		parent = tmpl
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, pub, signer)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func newPKI(t *testing.T) *pki {
	now := time.Now()
	rk, ik := newKey(t), newKey(t)
	root := issue(t, &x509.Certificate{Subject: pkix.Name{CommonName: "Test Root"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}, nil, rk.Public(), rk)
	inter := issue(t, &x509.Certificate{Subject: pkix.Name{CommonName: "Test Intermediate"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}, root, ik.Public(), rk)
	roots := x509.NewCertPool()
	roots.AddCert(root)
	return &pki{t: t, root: root, rootKey: rk, inter: inter, interKey: ik, roots: roots}
}

// leaf is a TLS server certificate for host, as Let's Encrypt issues
// (server authentication only), valid from notBefore to notAfter.
func (p *pki) leaf(host string, notBefore, notAfter time.Time) (*x509.Certificate, *ecdsa.PrivateKey) {
	k := newKey(p.t)
	c := issue(p.t, &x509.Certificate{Subject: pkix.Name{CommonName: host}, DNSNames: []string{host}, NotBefore: notBefore, NotAfter: notAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}, p.inter, k.Public(), p.interKey)
	return c, k
}

func certPEM(cs ...*x509.Certificate) []byte {
	var b bytes.Buffer
	for _, c := range cs {
		_ = pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
	}
	return b.Bytes()
}

func keyPEM(t *testing.T, k *ecdsa.PrivateKey) []byte {
	der, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
}

// writeFiles writes a chain and key as a proxy keeps them, with a fresh
// modification time so a stamp sees the change.
func writeFiles(t *testing.T, dir string, chain, key []byte) Files {
	f := Files{Cert: filepath.Join(dir, "fullchain.pem"), Key: filepath.Join(dir, "privkey.pem")}
	at := time.Now().Add(time.Duration(serial) * time.Second)
	for path, b := range map[string][]byte{f.Cert: chain, f.Key: key} {
		if b == nil {
			continue
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// hearthProfile is the profile Hearth makes (internal/mobileconfig).
func hearthProfile(t *testing.T) []byte {
	b, err := mobileconfig.DAV(mobileconfig.DAVProfile{Origin: &url.URL{Scheme: "https", Host: domain}, Name: "Hearth",
		Username: "ada", Password: "s3cret-app-password", AppPasswordID: 7})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// newSigner starts a signer with the domain's certificate in files under
// the test PKI, and its audit lines in logs.
func newSigner(t *testing.T, p *pki, src Source) (*Signer, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	s, err := New(Config{Domain: domain, Source: src, StateDir: t.TempDir(), Roots: p.roots,
		Log: slog.New(slog.NewJSONHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	return s, &logs
}

// verified opens a signed profile and checks its signature and chain
// against the test root; it answers the profile inside and the signing
// certificate.
func verified(t *testing.T, signed []byte, roots *x509.CertPool) ([]byte, *x509.Certificate) {
	t.Helper()
	p7, err := pkcs7.Parse(signed)
	if err != nil {
		t.Fatal(err)
	}
	if err := p7.VerifyWithChain(roots); err != nil {
		t.Fatalf("verify: %v", err)
	}
	return p7.Content, p7.GetOnlySigner()
}

// ----------------------------------------------------------------- tests --

// Hearth's own profile is what the signer is for.
func TestCheckProfileAcceptsHearthsProfile(t *testing.T) {
	p, err := CheckProfile(hearthProfile(t), domain)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(p.Payloads, " ") != cardDAV+" "+calDAV {
		t.Fatalf("payloads: %v", p.Payloads)
	}
	// One account alone is a profile too; the host is matched without case.
	one := strings.Replace(string(hearthProfile(t)), "hearth.test", "Hearth.Test", -1)
	if _, err := CheckProfile([]byte(one), domain); err != nil {
		t.Fatalf("host case: %v", err)
	}
}

// Everything that is not a contacts or calendar account for this server
// over TLS, in a plain XML property list, is refused.
func TestCheckProfileRefuses(t *testing.T) {
	good := string(hearthProfile(t))
	// payload is the profile with its accounts replaced by one payload
	// of typ; extra adds that payload beside them.
	one := func(typ, body string) string {
		return "\t\t<dict>\n\t\t\t<key>PayloadType</key>\n\t\t\t<string>" + typ + "</string>\n" + body +
			"\t\t\t<key>PayloadVersion</key>\n\t\t\t<integer>1</integer>\n\t\t\t<key>PayloadIdentifier</key>\n\t\t\t<string>x</string>\n\t\t\t<key>PayloadUUID</key>\n\t\t\t<string>u</string>\n\t\t</dict>\n"
	}
	const open, end = "<key>PayloadContent</key>\n\t<array>\n", "\t</array>\n"
	a := strings.Index(good, open) + len(open)
	b := a + strings.Index(good[a:], end)
	payload := func(typ, body string) string { return good[:a] + one(typ, body) + good[b:] }
	extra := func(typ string) string { return good[:a] + one(typ, "") + good[a:] }
	mustContain := func(s, sub string) string {
		if !strings.Contains(s, sub) {
			t.Fatalf("fixture: %q not in the profile", sub)
		}
		return s
	}
	cases := map[string]string{
		"a root certificate":      payload("com.apple.security.root", "\t\t\t<key>PayloadContent</key>\n\t\t\t<data>MIIB</data>\n"),
		"a PEM certificate":       payload("com.apple.security.pem", ""),
		"MDM enrolment":           payload("com.apple.mdm", "\t\t\t<key>ServerURL</key>\n\t\t\t<string>https://evil.example/mdm</string>\n"),
		"a VPN":                   payload("com.apple.vpn.managed", ""),
		"restrictions":            payload("com.apple.applicationaccess", "\t\t\t<key>allowCamera</key>\n\t\t\t<false/>\n"),
		"Wi-Fi":                   payload("com.apple.wifi.managed", ""),
		"a third payload":         extra(calDAV),
		"another server":          strings.Replace(good, "<string>hearth.test</string>", "<string>evil.example</string>", 1),
		"no TLS":                  mustContain(strings.Replace(good, "<key>CardDAVUseSSL</key>\n\t\t\t<true/>", "<key>CardDAVUseSSL</key>\n\t\t\t<false/>", 1), "<key>CardDAVUseSSL</key>"),
		"not removable":           strings.Replace(good, "<key>PayloadRemovalDisallowed</key>\n\t<false/>", "<key>PayloadRemovalDisallowed</key>\n\t<true/>", 1),
		"an unknown key":          strings.Replace(good, "<key>PayloadVersion</key>\n\t<integer>1</integer>\n\t<key>PayloadRemovalDisallowed</key>", "<key>PayloadScope</key>\n\t<string>System</string>\n\t<key>PayloadVersion</key>\n\t<integer>1</integer>\n\t<key>PayloadRemovalDisallowed</key>", 1),
		"an unknown account key":  strings.Replace(good, "<key>CardDAVPort</key>", "<key>CardDAVProxy</key>\n\t\t\t<string>x</string>\n\t\t\t<key>CardDAVPort</key>", 1),
		"a key twice":             strings.Replace(good, "<key>PayloadType</key>\n\t<string>Configuration</string>", "<key>PayloadType</key>\n\t<string>Configuration</string>\n\t<key>PayloadType</key>\n\t<string>Configuration</string>", 1),
		"not a configuration":     strings.Replace(good, "<string>Configuration</string>", "<string>Other</string>", 1),
		"another version":         strings.Replace(good, "<key>PayloadVersion</key>\n\t<integer>1</integer>\n\t<key>PayloadRemovalDisallowed</key>", "<key>PayloadVersion</key>\n\t<integer>2</integer>\n\t<key>PayloadRemovalDisallowed</key>", 1),
		"a port out of range":     strings.Replace(good, "<integer>443</integer>", "<integer>70000</integer>", 1),
		"a principal elsewhere":   strings.Replace(good, "<string>/remote.php/dav/principals/users/ada/</string>", "<string>//evil.example/</string>", 1),
		"a comment":               strings.Replace(good, "<plist version=\"1.0\">", "<plist version=\"1.0\"><!-- hi -->", 1),
		"an entity":               strings.Replace(strings.Replace(good, "<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">", "<!DOCTYPE plist [<!ENTITY x \"y\">]>", 1), "<string>Hearth</string>", "<string>&x;</string>", 1),
		"another document type":   strings.Replace(good, "PropertyList-1.0.dtd", "evil.dtd", 1),
		"an undeclared entity":    strings.Replace(good, "<string>Hearth</string>", "<string>&x;</string>", 1),
		"a date":                  strings.Replace(good, "<string>Hearth</string>", "<date>2026-01-01T00:00:00Z</date>", 1),
		"text between values":     strings.Replace(good, "<key>PayloadContent</key>", "stray<key>PayloadContent</key>", 1),
		"content after the plist": good + "<plist/>",
		"markup in a string":      strings.Replace(good, "<string>Hearth</string>", "<string><b>x</b></string>", 1),
		"a binary plist":          "bplist00" + good,
		"not XML":                 "{\"PayloadType\": \"Configuration\"}",
		"too large":               strings.Replace(good, "<string>Hearth</string>", "<string>"+strings.Repeat("a", api.MaxProfile)+"</string>", 1),
		"empty":                   "",
		"a top-level array":       "<?xml version=\"1.0\"?><plist version=\"1.0\"><array/></plist>",
		"unclosed":                good[:len(good)/2],
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if body == good {
				t.Fatal("fixture did not change the profile")
			}
			_, err := CheckProfile([]byte(body), domain)
			var r *Refusal
			if !errors.As(err, &r) {
				t.Fatalf("not refused: %v", err)
			}
			if strings.Contains(err.Error(), "s3cret") {
				t.Fatalf("the refusal shows a value: %v", err)
			}
		})
	}
}

// The domain's certificate signs Hearth's profile: CMS signed-data with
// the profile inside, the chain included, verifiable against the root;
// openssl's own cms -verify agrees. Each signing is one audit line with
// the profile's hash and never its contents.
func TestSignWithDomainCertificate(t *testing.T) {
	p := newPKI(t)
	leaf, key := p.leaf(domain, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	src := writeFiles(t, t.TempDir(), certPEM(leaf, p.inter), keyPEM(t, key))
	s, logs := newSigner(t, p, src)
	st := s.Status()
	if st.Mode != api.ModeDomain || st.Active != api.ModeDomain || !st.Domain.Usable || !st.Domain.Trusted || st.Domain.Subject != domain {
		t.Fatalf("status: %+v", st)
	}
	profile := hearthProfile(t)
	signed, err := s.Sign(profile)
	if err != nil {
		t.Fatal(err)
	}
	content, by := verified(t, signed, p.roots)
	if !bytes.Equal(content, profile) || !by.Equal(leaf) {
		t.Fatal("the signed content or signer is not the profile's")
	}
	if p7, _ := pkcs7.Parse(signed); len(p7.Certificates) != 2 {
		t.Fatalf("chain: %d certificates, want the leaf and the intermediate", len(p7.Certificates))
	}
	if !strings.Contains(logs.String(), `"msg":"signed"`) || !strings.Contains(logs.String(), `"profile_sha256":"`) {
		t.Fatalf("no audit line: %s", logs)
	}
	if strings.Contains(logs.String(), "s3cret") || strings.Contains(logs.String(), "ada") {
		t.Fatalf("the audit line carries the profile's contents: %s", logs)
	}

	openssl, err := exec.LookPath("openssl")
	if err != nil {
		t.Skip("openssl is not installed")
	}
	dir := t.TempDir()
	in, ca := filepath.Join(dir, "p.der"), filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(in, signed, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ca, certPEM(p.root), 0o600); err != nil {
		t.Fatal(err)
	}
	// -purpose any: the leaf is a TLS certificate, as in the domain mode.
	out, err := exec.Command(openssl, "cms", "-verify", "-inform", "DER", "-in", in, "-CAfile", ca, "-purpose", "any").Output()
	if err != nil {
		t.Fatalf("openssl cms -verify: %v", err)
	}
	if !bytes.Equal(out, profile) {
		t.Fatal("openssl's verified content is not the profile")
	}
}

// A refused profile is never signed, and the refusal is in the audit.
func TestSignRefuses(t *testing.T) {
	p := newPKI(t)
	leaf, key := p.leaf(domain, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	s, logs := newSigner(t, p, writeFiles(t, t.TempDir(), certPEM(leaf, p.inter), keyPEM(t, key)))
	evil := strings.Replace(string(hearthProfile(t)), "com.apple.carddav.account", "com.apple.mdm", 1)
	if _, err := s.Sign([]byte(evil)); err == nil {
		t.Fatal("an MDM payload was signed")
	}
	if !strings.Contains(logs.String(), `"msg":"signing refused"`) {
		t.Fatalf("no refusal line: %s", logs)
	}
}

// A LAN server's self-signed certificate, one for another name, an
// expired one or no source at all: nothing signs, Hearth serves the
// profile unsigned, and Status says why.
func TestDomainCertificateNotUsable(t *testing.T) {
	p := newPKI(t)
	now := time.Now()
	k := newKey(t)
	self := issue(t, &x509.Certificate{Subject: pkix.Name{CommonName: domain}, DNSNames: []string{domain}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour)}, nil, k.Public(), k)
	other, otherKey := p.leaf("other.test", now.Add(-time.Hour), now.Add(time.Hour))
	old, oldKey := p.leaf(domain, now.Add(-2*time.Hour), now.Add(-time.Hour))
	cases := map[string]Source{
		"self-signed":  writeFiles(t, t.TempDir(), certPEM(self), keyPEM(t, k)),
		"another name": writeFiles(t, t.TempDir(), certPEM(other, p.inter), keyPEM(t, otherKey)),
		"expired":      writeFiles(t, t.TempDir(), certPEM(old, p.inter), keyPEM(t, oldKey)),
		"missing":      Files{Cert: "/nonexistent/fullchain.pem", Key: "/nonexistent/privkey.pem"},
		"no source":    nil,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			s, _ := newSigner(t, p, src)
			st := s.Status()
			if st.Active != "" || st.Domain.Usable || st.Domain.Problem == "" {
				t.Fatalf("status: %+v", st)
			}
			if _, err := s.Sign(hearthProfile(t)); !errors.Is(err, ErrUnsigned) {
				t.Fatalf("sign: %v", err)
			}
		})
	}
}

// A renewal is picked up by Refresh: the next profile is signed with the
// new certificate. Caught halfway (the new chain beside the old key), the
// old certificate keeps signing until the key arrives.
func TestRefreshAfterRenewal(t *testing.T) {
	p := newPKI(t)
	now := time.Now()
	dir := t.TempDir()
	a, aKey := p.leaf(domain, now.Add(-time.Hour), now.Add(time.Hour))
	src := writeFiles(t, dir, certPEM(a, p.inter), keyPEM(t, aKey))
	s, _ := newSigner(t, p, src)
	signer := func() *x509.Certificate {
		t.Helper()
		out, err := s.Sign(hearthProfile(t))
		if err != nil {
			t.Fatal(err)
		}
		_, by := verified(t, out, p.roots)
		return by
	}
	if !signer().Equal(a) {
		t.Fatal("not signed with the first certificate")
	}
	b, bKey := p.leaf(domain, now.Add(-time.Minute), now.Add(2*time.Hour))
	writeFiles(t, dir, certPEM(b, p.inter), nil)
	s.Refresh()
	if !signer().Equal(a) {
		t.Fatal("halfway through a renewal the old certificate should still sign")
	}
	writeFiles(t, dir, nil, keyPEM(t, bKey))
	s.Refresh()
	if !signer().Equal(b) {
		t.Fatal("not signed with the renewed certificate")
	}
	if st := s.Status(); !st.Domain.NotAfter.Equal(b.NotAfter) {
		t.Fatalf("status shows %v", st.Domain.NotAfter)
	}
}

// An uploaded certificate (a .p12 as Keychain Access exports it) is kept
// in the state folder, becomes the mode, survives a restart, and its
// removal brings back the domain's.
func TestUploadedCertificate(t *testing.T) {
	p := newPKI(t)
	now := time.Now()
	leaf, key := p.leaf(domain, now.Add(-time.Hour), now.Add(time.Hour))
	state := t.TempDir()
	cfg := Config{Domain: domain, Source: writeFiles(t, t.TempDir(), certPEM(leaf, p.inter), keyPEM(t, key)), StateDir: state, Roots: p.roots,
		Log: slog.New(slog.DiscardHandler)}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetMode(api.ModeUploaded); err == nil {
		t.Fatal("uploaded chosen with nothing uploaded")
	}
	codeKey := newKey(t)
	code := issue(t, &x509.Certificate{Subject: pkix.Name{CommonName: "Apple Distribution: Test"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}}, p.inter, codeKey.Public(), p.interKey)
	p12, err := pkcs12.Modern.Encode(codeKey, code, []*x509.Certificate{p.inter, p.root}, "pw")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Upload(p12, "wrong"); err == nil || !errors.As(err, new(errUpload)) {
		t.Fatalf("a wrong password: %v", err)
	}
	if err := s.Upload(p12, "pw"); err != nil {
		t.Fatal(err)
	}
	st := s.Status()
	if st.Mode != api.ModeUploaded || st.Active != api.ModeUploaded || st.Uploaded.Subject != "Apple Distribution: Test" || !st.Uploaded.Usable {
		t.Fatalf("status: %+v", st)
	}
	out, err := s.Sign(hearthProfile(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, by := verified(t, out, p.roots); !by.Equal(code) {
		t.Fatal("not signed with the uploaded certificate")
	}
	if fi, err := os.Stat(filepath.Join(state, uploadedFile)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("kept as %v %v", fi, err)
	}
	// A restart reads both back.
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if st := s2.Status(); st.Mode != api.ModeUploaded || st.Active != api.ModeUploaded {
		t.Fatalf("after a restart: %+v", st)
	}
	if err := s2.RemoveUploaded(); err != nil {
		t.Fatal(err)
	}
	if st := s2.Status(); st.Mode != api.ModeDomain || st.Uploaded.Present || st.Active != api.ModeDomain {
		t.Fatalf("after removal: %+v", st)
	}
	// Off signs nothing.
	if err := s2.SetMode(api.ModeOff); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Sign(hearthProfile(t)); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("off: %v", err)
	}
	// An expired upload and PEM without a key are refused.
	old, oldKey := p.leaf(domain, now.Add(-2*time.Hour), now.Add(-time.Hour))
	if err := s2.Upload(append(certPEM(old), keyPEM(t, oldKey)...), ""); err == nil {
		t.Fatal("an expired certificate was kept")
	}
	if err := s2.Upload(certPEM(leaf), ""); err == nil {
		t.Fatal("a certificate without its key was kept")
	}
	// PEM with its key and chain is kept as a .p12 is.
	if err := s2.Upload(append(certPEM(leaf, p.inter), keyPEM(t, key)...), ""); err != nil {
		t.Fatal(err)
	}
}

// Caddy's and Traefik's own storage layouts are read as they are.
func TestProxySources(t *testing.T) {
	p := newPKI(t)
	leaf, key := p.leaf(domain, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	chain, k := certPEM(leaf, p.inter), keyPEM(t, key)

	caddy := t.TempDir()
	dir := filepath.Join(caddy, "certificates", "acme-v02.api.letsencrypt.org-directory", domain)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, domain+".crt"), chain, 0o600)
	_ = os.WriteFile(filepath.Join(dir, domain+".key"), k, 0o600)

	acme := filepath.Join(t.TempDir(), "acme.json")
	store := map[string]any{"le": map[string]any{"Certificates": []any{
		map[string]any{"domain": map[string]any{"main": "other.test"}, "certificate": base64.StdEncoding.EncodeToString(chain), "key": "eA=="},
		map[string]any{"domain": map[string]any{"main": "example.test", "sans": []string{domain}}, "certificate": base64.StdEncoding.EncodeToString(chain), "key": base64.StdEncoding.EncodeToString(k)},
	}}}
	b, _ := json.Marshal(store)
	_ = os.WriteFile(acme, b, 0o600)

	for _, src := range []Source{Caddy{Dir: caddy, Domain: domain}, Traefik{File: acme, Domain: domain}} {
		t.Run(src.Name(), func(t *testing.T) {
			s, _ := newSigner(t, p, src)
			if st := s.Status(); !st.Domain.Usable {
				t.Fatalf("status: %+v", st)
			}
		})
	}
	if _, err := (Caddy{Dir: caddy, Domain: "../" + domain}).Load(); err == nil {
		t.Fatal("a domain with a separator was looked up")
	}
}

// The HTTP side: the secret, the codes Hearth acts on, the rate limit.
func TestHandler(t *testing.T) {
	p := newPKI(t)
	leaf, key := p.leaf(domain, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	s, _ := newSigner(t, p, writeFiles(t, t.TempDir(), certPEM(leaf, p.inter), keyPEM(t, key)))
	secret := []byte(strings.Repeat("k", 40))
	srv := httptest.NewServer(Handler(s, secret, slog.New(slog.DiscardHandler)))
	defer srv.Close()
	do := func(method, path, auth string, body []byte) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, bytes.NewReader(body))
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}
	code := func(resp *http.Response) string {
		var e api.Error
		_ = json.NewDecoder(resp.Body).Decode(&e)
		return e.Code
	}
	if r := do("GET", api.PathHealth, "", nil); r.StatusCode != 200 {
		t.Fatalf("health: %d", r.StatusCode)
	}
	for _, auth := range []string{"", "wrong", string(secret) + "x"} {
		if r := do("POST", api.PathSign, auth, hearthProfile(t)); r.StatusCode != 401 || code(r) != api.CodeUnauthorized {
			t.Fatalf("secret %q: %d", auth, r.StatusCode)
		}
	}
	r := do("POST", api.PathSign, string(secret), hearthProfile(t))
	if r.StatusCode != 200 || r.Header.Get("Content-Type") != api.MediaSigned {
		t.Fatalf("sign: %d", r.StatusCode)
	}
	if r := do("POST", api.PathSign, string(secret), []byte("<plist/>")); r.StatusCode != 422 || code(r) != api.CodeRefused {
		t.Fatalf("refused: %d", r.StatusCode)
	}
	if r := do("POST", api.PathSign, string(secret), bytes.Repeat([]byte("a"), api.MaxProfile+10)); r.StatusCode != 422 {
		t.Fatalf("too large: %d", r.StatusCode)
	}
	if r := do("PUT", api.PathMode, string(secret), []byte(`{"mode":"off"}`)); r.StatusCode != 200 {
		t.Fatalf("mode: %d", r.StatusCode)
	}
	if r := do("POST", api.PathSign, string(secret), hearthProfile(t)); r.StatusCode != 409 || code(r) != api.CodeUnsigned {
		t.Fatalf("off: %d", r.StatusCode)
	}
	if r := do("PUT", api.PathMode, string(secret), []byte(`{"mode":"uploaded"}`)); r.StatusCode != 400 {
		t.Fatalf("uploaded with none: %d", r.StatusCode)
	}
	if r := do("PUT", api.PathMode, string(secret), []byte(`{"mode":"domain"}`)); r.StatusCode != 200 {
		t.Fatalf("mode: %d", r.StatusCode)
	}
	busy := false
	for range signBurst + 5 {
		if do("POST", api.PathSign, string(secret), hearthProfile(t)).StatusCode == 429 {
			busy = true
			break
		}
	}
	if !busy {
		t.Fatal("no rate limit")
	}
	up, _ := json.Marshal(api.UploadRequest{File: append(certPEM(leaf, p.inter), keyPEM(t, key)...)})
	if r := do("PUT", api.PathUploaded, string(secret), up); r.StatusCode != 200 {
		t.Fatalf("upload: %d", r.StatusCode)
	}
	if r := do("PUT", api.PathUploaded, string(secret), []byte(`{"file":"eA=="}`)); r.StatusCode != 400 || code(r) != api.CodeInvalid {
		t.Fatalf("bad upload: %d", r.StatusCode)
	}
	r = do("DELETE", api.PathUploaded, string(secret), nil)
	var st api.Status
	if err := json.NewDecoder(r.Body).Decode(&st); err != nil || st.Uploaded.Present || st.Mode != api.ModeDomain {
		t.Fatalf("remove: %+v %v", st, err)
	}
}

// With SIGNER_TEST_CADDY_DIR and SIGNER_TEST_DOMAIN naming a real
// server's Caddy data and its name, a profile signed with that server's
// public certificate verifies with openssl against the system's own trust
// store, as an iPhone checks it. The key is read where Caddy keeps it and
// never copied.
func TestSignWithRealCertificate(t *testing.T) {
	dir, host := os.Getenv("SIGNER_TEST_CADDY_DIR"), os.Getenv("SIGNER_TEST_DOMAIN")
	if dir == "" || host == "" {
		t.Skip("SIGNER_TEST_CADDY_DIR and SIGNER_TEST_DOMAIN are not set")
	}
	s, err := New(Config{Domain: host, Source: Caddy{Dir: dir, Domain: host}, StateDir: t.TempDir(), Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	if st := s.Status(); !st.Domain.Usable {
		t.Fatalf("status: %+v", st)
	}
	profile, err := mobileconfig.DAV(mobileconfig.DAVProfile{Origin: &url.URL{Scheme: "https", Host: host}, Name: "Hearth", Username: "test", Password: "x", AppPasswordID: 1})
	if err != nil {
		t.Fatal(err)
	}
	signed, err := s.Sign(profile)
	if err != nil {
		t.Fatal(err)
	}
	in := filepath.Join(t.TempDir(), "p.der")
	_ = os.WriteFile(in, signed, 0o600)
	out, err := exec.Command("openssl", "cms", "-verify", "-inform", "DER", "-in", in, "-purpose", "any").Output()
	if err != nil {
		t.Fatalf("openssl cms -verify with the system's roots: %v", err)
	}
	if !bytes.Equal(out, profile) {
		t.Fatal("verified content differs")
	}
}
