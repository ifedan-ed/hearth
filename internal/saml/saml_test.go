package saml_test

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	csaml "github.com/crewjam/saml"

	"hearth/internal/saml"
	"hearth/internal/saml/samltest"
)

// memReplay is a replay cache in memory.
type memReplay map[string]bool

func (m memReplay) Consume(id string, _ time.Time) error {
	if m[id] {
		return csaml.ErrAssertionReplayed
	}
	m[id] = true
	return nil
}

// newPair is a service provider at a test server's origin (serving its
// metadata) and an identity provider that trusts it; cfg's switches are
// applied.
func newPair(t *testing.T, cfg saml.Config) (*saml.SP, *samltest.Provider) {
	t.Helper()
	var sp *saml.SP
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		md, err := sp.Metadata()
		if err != nil {
			t.Error(err)
		}
		_, _ = w.Write(md)
	}))
	t.Cleanup(srv.Close)
	keyDER, certDER, err := saml.NewKey(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Key, cfg.Cert, err = saml.ParseKey(keyDER, certDER)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Origin = srv.URL
	if cfg.Replay == nil {
		cfg.Replay = memReplay{}
	}
	idp := samltest.New(t, srv.URL+saml.MetadataPath)
	if cfg.IdP, err = saml.ParseMetadata(idp.Metadata()); err != nil {
		t.Fatal(err)
	}
	if sp, err = saml.New(cfg); err != nil {
		t.Fatal(err)
	}
	return sp, idp
}

// answer is the provider's answer to a request of sp's, and its ID.
func answer(t *testing.T, sp *saml.SP, idp *samltest.Provider) (string, string) {
	t.Helper()
	to, id, err := sp.AuthnRequest("relay", false)
	if err != nil {
		t.Fatal(err)
	}
	_, form := idp.Answer(to)
	return form.Get("SAMLResponse"), id
}

func TestResponse(t *testing.T) {
	sp, idp := newPair(t, saml.Config{})
	idp.SignInAs(samltest.Person{NameID: "p-1", ClassRef: "https://refeds.org/profile/mfa",
		Attributes: map[string][]string{"mail": {"a@x.org"}, "groups": {"g1", "g2"}}})
	resp, reqID := answer(t, sp, idp)
	id, err := sp.Response(resp, []string{reqID})
	if err != nil {
		t.Fatal(err)
	}
	if id.Subject != "p-1" || id.Issuer != idp.EntityID() || id.SessionIndex == "" || !id.MFA() || id.Unsolicited {
		t.Fatalf("identity: %+v", id)
	}
	if got := id.Attributes["groups"]; len(got) != 2 || id.Attributes["mail"][0] != "a@x.org" {
		t.Fatalf("attributes: %v", id.Attributes)
	}
	// Once only, and only for the request it answers.
	if _, err := sp.Response(resp, []string{reqID}); err == nil {
		t.Fatal("replayed response accepted")
	}
	resp, _ = answer(t, sp, idp)
	if _, err := sp.Response(resp, []string{"id-other"}); err == nil {
		t.Fatal("answer to another request accepted")
	}
	// Unsolicited: refused unless allowed.
	_, form := idp.Unsolicited("")
	if _, err := sp.Response(form.Get("SAMLResponse"), nil); err == nil {
		t.Fatal("unsolicited response accepted")
	}
}

func TestResponseRules(t *testing.T) {
	sp, idp := newPair(t, saml.Config{Encrypted: true, IdPInitiated: true})
	idp.SignInAs(samltest.Person{NameID: "p-1"})
	// Encrypted (Hearth's metadata offers its key): accepted.
	resp, reqID := answer(t, sp, idp)
	if _, err := sp.Response(resp, []string{reqID}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mustDecode(t, resp)), "EncryptedAssertion") {
		t.Fatal("the test provider did not encrypt")
	}
	// Plain: refused under Encrypted.
	idp.Plain = true
	resp, reqID = answer(t, sp, idp)
	if _, err := sp.Response(resp, []string{reqID}); err != saml.ErrPlain {
		t.Fatalf("plain: %v", err)
	}
	// Signed only around the assertion: refused.
	idp.Unsigned = true
	sp2, idp2 := newPair(t, saml.Config{})
	idp2.Plain, idp2.Unsigned = true, true
	idp2.SignInAs(samltest.Person{NameID: "p-1"})
	resp, reqID = answer(t, sp2, idp2)
	if _, err := sp2.Response(resp, []string{reqID}); err != saml.ErrUnsigned {
		t.Fatalf("unsigned assertion: %v", err)
	}
	// A transient subject: refused.
	idp2.Unsigned = false
	idp2.SignInAs(samltest.Person{NameID: "t", Format: string(csaml.TransientNameIDFormat)})
	resp, reqID = answer(t, sp2, idp2)
	if _, err := sp2.Response(resp, []string{reqID}); err != saml.ErrTransient {
		t.Fatalf("transient: %v", err)
	}
	// Unsolicited, allowed.
	idp.Plain, idp.Unsigned = false, false
	_, form := idp.Unsolicited("")
	if id, err := sp.Response(form.Get("SAMLResponse"), nil); err != nil || !id.Unsolicited {
		t.Fatalf("unsolicited: %v %v", id, err)
	}
}

func TestLogout(t *testing.T) {
	sp, idp := newPair(t, saml.Config{})
	slo := strings.TrimSuffix(sp.EntityID(), saml.MetadataPath) + saml.SLOPath
	// The provider's signed request, by the POST binding.
	form := idp.LogoutRequest(slo, "p-1", "idx-1", false)
	r := httptest.NewRequest("POST", slo, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	n, err := sp.LogoutNotice(r)
	if err != nil || n.Subject != "p-1" || len(n.SessionIndexes) != 1 || n.SessionIndexes[0] != "idx-1" {
		t.Fatalf("notice: %+v %v", n, err)
	}
	ans, err := sp.LogoutAnswer(n.ID, "")
	if err != nil || !strings.Contains(ans, "SAMLResponse=") || !strings.Contains(ans, "Signature=") {
		t.Fatalf("answer: %s %v", ans, err)
	}
	// Unsigned: refused.
	form = idp.LogoutRequest(slo, "p-1", "", true)
	r = httptest.NewRequest("POST", slo, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, err := sp.LogoutNotice(r); err == nil {
		t.Fatal("unsigned logout request accepted")
	}
	// Hearth's own request and the provider's answer.
	to, id, err := sp.LogoutRequest("p-1", "idx-1", "rs")
	if err != nil || to == "" {
		t.Fatal(to, err)
	}
	back := idp.LogoutAnswer(to)
	r = httptest.NewRequest("GET", back, nil)
	if err := sp.LogoutDone(r, []string{id}); err != nil {
		t.Fatal(err)
	}
	if err := sp.LogoutDone(httptest.NewRequest("GET", back, nil), []string{"id-other"}); err == nil {
		t.Fatal("an answer to another request accepted")
	}
}

func TestMetadataAndURLs(t *testing.T) {
	for _, bad := range []string{"<x/>", "", `<EntityDescriptor xmlns="urn:oasis:names:tc:SAML:2.0:metadata" entityID="e"/>`} {
		if _, err := saml.ParseMetadata([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for u, ok := range map[string]bool{"https://id.example/md": true, "http://127.0.0.1:8080/md": true, "http://localhost/md": true,
		"http://id.example/md": false, "ftp://id.example/": false, "https://u:p@id.example/": false} {
		if (saml.CheckURL(u) == nil) != ok {
			t.Errorf("CheckURL(%s)", u)
		}
	}
	id := saml.Identity{ClassRefs: []string{"urn:oasis:names:tc:SAML:2.0:ac:classes:PasswordProtectedTransport"}}
	if id.MFA() {
		t.Error("a password is not two-factor")
	}
	id.Attributes = map[string][]string{"http://schemas.microsoft.com/claims/authnmethodsreferences": {"http://schemas.microsoft.com/claims/multipleauthn"}}
	if !id.MFA() {
		t.Error("Entra's multipleauthn is two-factor")
	}
}

func mustDecode(t *testing.T, b64 string) []byte {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
