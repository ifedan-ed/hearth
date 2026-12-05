package httpapi_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/digitorus/pkcs7"

	"hearth/internal/config"
	"hearth/internal/signer"
	"hearth/internal/signer/api"
)

var signerSecret = strings.Repeat("s", 40)

// testSignerCert is a self-signed certificate and key for the stand-in.
func testSignerCert(t *testing.T) (*x509.Certificate, *ecdsa.PrivateKey) {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature},
		&x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"}}, k.Public(), k)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	return c, k
}

// standInSigner answers the signer's sign path as answer says: "sign"
// signs what it got (CMS, as the real signer), "unsigned" is the 409 for
// "nothing signs now", "refuse" a 422, "fail" a 500. It records the
// profiles it was sent and refuses a wrong secret as the real one does.
type standInSigner struct {
	mu       sync.Mutex
	answer   string
	received [][]byte
}

func (s *standInSigner) handler(t *testing.T) http.Handler {
	cert, key := testSignerCert(t)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+signerSecret || r.URL.Path != api.PathSign || r.Method != http.MethodPost {
			http.Error(w, `{"code":"unauthorized"}`, 401)
			return
		}
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.received = append(s.received, body)
		answer := s.answer
		s.mu.Unlock()
		switch answer {
		case "sign":
			sd, _ := pkcs7.NewSignedData(body)
			sd.SetDigestAlgorithm(pkcs7.OIDDigestAlgorithmSHA256)
			if err := sd.AddSigner(cert, key, pkcs7.SignerInfoConfig{}); err != nil {
				t.Error(err)
			}
			out, _ := sd.Finish()
			w.Header().Set("Content-Type", api.MediaSigned)
			_, _ = w.Write(out)
		case "unsigned":
			w.WriteHeader(409)
			_, _ = io.WriteString(w, `{"code":"unsigned","message":"no usable certificate in this mode"}`)
		case "refuse":
			w.WriteHeader(422)
			_, _ = io.WriteString(w, `{"code":"refused","message":"no"}`)
		default:
			w.WriteHeader(500)
		}
	})
}

func withSigner(url string) func(*config.Config) {
	return func(c *config.Config) { c.ProfileSigner = config.ProfileSigner{URL: url, Secret: signerSecret} }
}

// newProfileLink signs dan in on the app and makes a profile link.
func newProfileLink(t *testing.T, e *env, a *client) string {
	r := must(t, a.do("POST", "/api/v1/native/dav-profile", map[string]string{"device": "iPhone"}), 201)
	return r.body["url"].(string)
}

// With a signer that signs, the profile downloads as CMS signed-data
// holding exactly the profile Hearth made (the one sent to the signer).
// When the signer signs nothing now (the admins' choice, shown in
// Administration) the profile goes out unsigned. When it refuses the
// profile, fails or is down, the download fails with a page saying so,
// never the profile unsigned, and the link's app password is revoked.
func TestDavProfileSigned(t *testing.T) {
	stand := &standInSigner{answer: "sign"}
	srv := httptest.NewServer(stand.handler(t))
	defer srv.Close()
	e := newEnv(t, withSigner(srv.URL))
	e.user("dan", false, "user")
	a := e.appClient()
	must(t, a.signin("dan", pw), 200)

	res, body := profileGet(t, newProfileLink(t, e, a))
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/x-apple-aspen-config" || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("download: %d %v", res.StatusCode, res.Header)
	}
	p7, err := pkcs7.Parse([]byte(body))
	if err != nil {
		t.Fatalf("not signed-data: %v", err)
	}
	if err := p7.Verify(); err != nil {
		t.Fatalf("signature: %v", err)
	}
	if len(stand.received) != 1 || string(p7.Content) != string(stand.received[0]) || !strings.Contains(string(p7.Content), "com.apple.carddav.account") {
		t.Fatal("the signed content is not the profile Hearth sent")
	}

	setAnswer := func(answer string) {
		stand.mu.Lock()
		stand.answer = answer
		stand.mu.Unlock()
	}
	setAnswer("unsigned")
	if res, body := profileGet(t, newProfileLink(t, e, a)); res.StatusCode != 200 || !strings.HasPrefix(body, "<?xml") || !strings.Contains(body, "com.apple.caldav.account") {
		t.Fatalf("unsigned: %d %.60q", res.StatusCode, body)
	}

	// notSigned downloads a new link and wants the failure: 502, the page,
	// no profile, and the link's app password gone.
	notSigned := func(what string) {
		t.Helper()
		r := must(t, a.do("POST", "/api/v1/native/dav-profile", map[string]string{"device": "iPhone"}), 201)
		apID := itoa(int64(r.body["id"].(float64)))
		res, body := profileGet(t, r.body["url"].(string))
		if res.StatusCode != http.StatusBadGateway || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") ||
			!strings.Contains(body, "The profile could not be signed") || strings.Contains(body, "plist") || strings.Contains(body, "Password") {
			t.Fatalf("%s: served %d %.80q", what, res.StatusCode, body)
		}
		must(t, a.do("GET", "/api/v1/native/dav-accounts/"+apID, nil), 404)
	}
	for _, answer := range []string{"refuse", "fail"} {
		setAnswer(answer)
		notSigned(answer)
	}
	srv.Close()
	notSigned("signer down")
}

// Administration, Profile signing, against the real signer: no signer
// says so; the status, the mode, an upload and its removal go through to
// the signer (Hearth keeps none of it) and into the audit log; a bad
// upload is the signer's refusal in words; members get 403.
func TestAdminProfileSigning(t *testing.T) {
	// Without a signer.
	e := newEnv(t)
	e.user("root", true, "user")
	c := e.client()
	must(t, c.signin("root", pw), 200)
	if r := must(t, c.do("GET", "/api/v1/admin/profile-signing", nil), 200); r.body["configured"] != false {
		t.Fatalf("no signer: %s", r.raw)
	}
	if r := must(t, c.do("PUT", "/api/v1/admin/profile-signing/mode", map[string]string{"mode": "off"}), 409); r.code() != "no_signer" {
		t.Fatalf("no signer, mode: %s", r.raw)
	}

	s, err := signer.New(signer.Config{Domain: "localhost", StateDir: t.TempDir(), Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(signer.Handler(s, []byte(signerSecret), slog.New(slog.DiscardHandler)))
	defer srv.Close()
	e = newEnv(t, withSigner(srv.URL))
	e.user("root", true, "user")
	e.user("dan", false, "user")
	c = e.client()
	must(t, c.signin("root", pw), 200)
	r := must(t, c.do("GET", "/api/v1/admin/profile-signing", nil), 200)
	dom, _ := r.body["domain"].(map[string]any)
	if r.body["configured"] != true || r.body["reachable"] != true || r.body["mode"] != "domain" || r.body["active"] != nil || dom["usable"] != false || dom["problem"] == "" {
		t.Fatalf("status: %s", r.raw)
	}
	if r := must(t, c.do("PUT", "/api/v1/admin/profile-signing/mode", map[string]string{"mode": "uploaded"}), 422); r.code() != "signer_refused" {
		t.Fatalf("uploaded with none: %s", r.raw)
	}
	if r := must(t, c.do("PUT", "/api/v1/admin/profile-signing/certificate", map[string]any{"file": []byte("not a certificate"), "password": "x"}), 422); !strings.Contains(string(r.raw), "PKCS #12") {
		t.Fatalf("bad upload: %s", r.raw)
	}
	cert, key := testSignerCert(t)
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	file := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})...)
	r = must(t, c.do("PUT", "/api/v1/admin/profile-signing/certificate", map[string]any{"file": file}), 200)
	up, _ := r.body["uploaded"].(map[string]any)
	if r.body["mode"] != "uploaded" || r.body["active"] != "uploaded" || up["subject"] != "localhost" || up["usable"] != true {
		t.Fatalf("uploaded: %s", r.raw)
	}
	if st := s.Status(); st.Mode != api.ModeUploaded {
		t.Fatalf("the signer has %+v", st)
	}
	must(t, c.do("PUT", "/api/v1/admin/profile-signing/mode", map[string]string{"mode": "off"}), 200)
	r = must(t, c.do("DELETE", "/api/v1/admin/profile-signing/certificate", nil), 200)
	if r.body["mode"] != "off" || r.body["uploaded"].(map[string]any)["present"] != false {
		t.Fatalf("removed: %s", r.raw)
	}
	var n int
	if err := e.app.Pool.QueryRow(t.Context(), `select count(*) from audit_log where action like 'profile_signing.%'`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("audit entries: %d %v", n, err)
	}
	m := e.client()
	must(t, m.signin("dan", pw), 200)
	must(t, m.do("GET", "/api/v1/admin/profile-signing", nil), 403)

	// The signer gone: the section says it does not answer.
	srv.Close()
	if r := must(t, c.do("GET", "/api/v1/admin/profile-signing", nil), 200); r.body["configured"] != true || r.body["reachable"] != false {
		t.Fatalf("unreachable: %s", r.raw)
	}
}
