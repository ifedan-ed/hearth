// Package samltest is a SAML identity provider inside a test, for
// Hearth's SAML sign-in (internal/saml, internal/sso): it signs people in
// without a page of its own, answers Hearth's requests with signed (and,
// when Hearth's metadata offers a key, encrypted) assertions, starts
// sign-ins and logouts of its own, and can be told to break a rule
// Hearth must refuse (an assertion without its own signature, a
// transient subject). It is built on the same library's identity
// provider, so its messages are real SAML; the real provider's tests
// (Keycloak) are internal/httpapi's TestSAMLRealProvider.
package samltest

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/beevik/etree"
	csaml "github.com/crewjam/saml"
	"github.com/crewjam/saml/samlsp"
	dsig "github.com/russellhaering/goxmldsig"
)

// Person is who the provider signs in next.
type Person struct {
	// NameID is the subject (persistent unless Format says otherwise).
	NameID, Format string
	// Attributes are sent by these names.
	Attributes map[string][]string
	// ClassRef is the authentication context class ("" for password).
	ClassRef string
}

// Provider is one identity provider in a test.
type Provider struct {
	// Plain: answer with unencrypted assertions even when Hearth offers
	// a key. Unsigned: sign only the response around the assertion.
	Plain, Unsigned bool

	t    testing.TB
	srv  *httptest.Server
	idp  *csaml.IdentityProvider
	key  *rsa.PrivateKey
	cert *x509.Certificate
	sp   string

	mu      sync.Mutex
	person  Person
	session int
}

// New starts a provider that serves Hearth's metadata from spMetadata
// (Hearth's own address for it, read when a request comes).
func New(t testing.TB, spMetadata string) *Provider {
	t.Helper()
	p := &Provider{t: t, sp: spMetadata}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "idp.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	p.key = key
	p.cert, _ = x509.ParseCertificate(der)
	p.srv = httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(p.srv.Close)
	base, _ := url.Parse(p.srv.URL)
	md, sso, slo := *base, *base, *base
	md.Path, sso.Path, slo.Path = "/metadata", "/sso", "/slo"
	p.idp = &csaml.IdentityProvider{Key: key, Certificate: p.cert, MetadataURL: md, SSOURL: sso, LogoutURL: slo,
		SignatureMethod: dsig.RSASHA256SignatureMethod, ServiceProviderProvider: p, SessionProvider: p,
		NameIDFormats: []csaml.NameIDFormat{csaml.PersistentNameIDFormat}}
	p.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/metadata" {
			w.Header().Set("Content-Type", "application/samlmetadata+xml")
			_, _ = w.Write(p.Metadata())
			return
		}
		http.NotFound(w, r)
	})
	return p
}

// MetadataURL is where the provider's metadata is served.
func (p *Provider) MetadataURL() string { return p.srv.URL + "/metadata" }

// EntityID is the provider's entity ID.
func (p *Provider) EntityID() string { return p.idp.MetadataURL.String() }

// Metadata is the provider's metadata document.
func (p *Provider) Metadata() []byte {
	b, err := xml.Marshal(p.idp.Metadata())
	if err != nil {
		p.t.Fatal(err)
	}
	return b
}

// SignInAs sets who the provider signs in next.
func (p *Provider) SignInAs(who Person) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.person = who
}

// GetServiceProvider reads Hearth's metadata (the provider trusts the one
// service provider it was made for).
func (p *Provider) GetServiceProvider(_ *http.Request, id string) (*csaml.EntityDescriptor, error) {
	if id != p.sp {
		return nil, fmt.Errorf("samltest: unknown service provider %q", id)
	}
	res, err := http.Get(p.sp)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(res.Body); err != nil {
		return nil, err
	}
	return samlsp.ParseMetadata(buf.Bytes())
}

// GetSession is the person set by SignInAs, in a new provider session.
func (p *Provider) GetSession(http.ResponseWriter, *http.Request, *csaml.IdpAuthnRequest) *csaml.Session {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.session++
	s := &csaml.Session{ID: fmt.Sprintf("s%d", p.session), Index: fmt.Sprintf("idx-%d", p.session), CreateTime: time.Now(),
		ExpireTime: time.Now().Add(time.Hour), NameID: p.person.NameID, NameIDFormat: p.person.Format, AuthnContextClassRef: p.person.ClassRef}
	if s.NameIDFormat == "" {
		s.NameIDFormat = string(csaml.PersistentNameIDFormat)
	}
	for name, vals := range p.person.Attributes {
		a := csaml.Attribute{Name: name, NameFormat: "urn:oasis:names:tc:SAML:2.0:attrname-format:basic"}
		for _, v := range vals {
			a.Values = append(a.Values, csaml.AttributeValue{Type: "xs:string", Value: v})
		}
		s.CustomAttributes = append(s.CustomAttributes, a)
	}
	return s
}

// Answer is the provider's answer to Hearth's request at authnURL (the
// redirect Hearth's start sent the browser to): the ACS address and the
// form the browser would post there.
func (p *Provider) Answer(authnURL string) (string, url.Values) {
	p.t.Helper()
	r, _ := http.NewRequest(http.MethodGet, authnURL, nil)
	req, err := csaml.NewIdpAuthnRequest(p.idp, r)
	if err != nil {
		p.t.Fatal(err)
	}
	if err := req.Validate(); err != nil {
		p.t.Fatalf("samltest: Hearth's request refused: %v", err)
	}
	return p.respond(req)
}

// Unsolicited is a sign-in started at the provider (no request of
// Hearth's), with relay as its RelayState.
func (p *Provider) Unsolicited(relay string) (string, url.Values) {
	p.t.Helper()
	r, _ := http.NewRequest(http.MethodGet, p.srv.URL+"/start", nil)
	req, err := p.idp.NewIdpInitiatedRequest(r, p.sp, relay)
	if err != nil {
		p.t.Fatal(err)
	}
	return p.respond(req)
}

// respond makes the assertion for the person and the signed response.
func (p *Provider) respond(req *csaml.IdpAuthnRequest) (string, url.Values) {
	p.t.Helper()
	if p.Plain {
		var keep []csaml.KeyDescriptor
		for _, k := range req.SPSSODescriptor.KeyDescriptors {
			if k.Use != "encryption" {
				keep = append(keep, k)
			}
		}
		req.SPSSODescriptor.KeyDescriptors = keep
	}
	if err := (csaml.DefaultAssertionMaker{}).MakeAssertion(req, p.GetSession(nil, nil, req)); err != nil {
		p.t.Fatal(err)
	}
	if p.Unsigned {
		req.AssertionEl = req.Assertion.Element()
	}
	form, err := req.PostBinding()
	if err != nil {
		p.t.Fatal(err)
	}
	return form.URL, url.Values{"SAMLResponse": {form.SAMLResponse}, "RelayState": {form.RelayState}}
}

// LastSessionIndex is the session index of the last sign-in.
func (p *Provider) LastSessionIndex() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return fmt.Sprintf("idx-%d", p.session)
}

// LogoutRequest is a signed LogoutRequest from the provider to Hearth's
// single logout address slo, for the subject and session index, as the
// POST binding's form; unsigned leaves the signature out (to be refused).
func (p *Provider) LogoutRequest(slo, subject, sessionIndex string, unsigned bool) url.Values {
	p.t.Helper()
	req := csaml.LogoutRequest{ID: fmt.Sprintf("id-%d", time.Now().UnixNano()), Version: "2.0", IssueInstant: time.Now().UTC(),
		Destination: slo, Issuer: &csaml.Issuer{Format: "urn:oasis:names:tc:SAML:2.0:nameid-format:entity", Value: p.EntityID()},
		NameID: &csaml.NameID{Format: string(csaml.PersistentNameIDFormat), Value: subject}}
	if sessionIndex != "" {
		req.SessionIndex = &csaml.SessionIndex{Value: sessionIndex}
	}
	el := req.Element()
	if !unsigned {
		ctx := dsig.NewDefaultSigningContext(dsig.TLSCertKeyStore{PrivateKey: p.key, Certificate: [][]byte{p.cert.Raw}})
		if err := ctx.SetSignatureMethod(dsig.RSASHA256SignatureMethod); err != nil {
			p.t.Fatal(err)
		}
		signed, err := ctx.SignEnveloped(el)
		if err != nil {
			p.t.Fatal(err)
		}
		// The signature goes after the Issuer (the schema's order): the
		// message's own Element places it.
		req.Signature = signed.ChildElements()[len(signed.ChildElements())-1]
		el = req.Element()
	}
	doc := etree.NewDocument()
	doc.SetRoot(el)
	b, err := doc.WriteToBytes()
	if err != nil {
		p.t.Fatal(err)
	}
	return url.Values{"SAMLRequest": {base64.StdEncoding.EncodeToString(b)}}
}

// LogoutAnswer is the provider's signed LogoutResponse to Hearth's own
// logout request (the redirect address Hearth's sign-out sent the
// browser to): the address back at Hearth.
func (p *Provider) LogoutAnswer(logoutURL string) string {
	p.t.Helper()
	r, _ := http.NewRequest(http.MethodGet, logoutURL, nil)
	req, err := csaml.NewIdpLogoutRequest(p.idp, r)
	if err != nil {
		p.t.Fatal(err)
	}
	if err := req.Validate(); err != nil {
		p.t.Fatalf("samltest: Hearth's logout request refused: %v", err)
	}
	w := httptest.NewRecorder()
	if err := req.WriteLogoutResponse(w, req.MakeLogoutResponse(csaml.StatusSuccess)); err != nil {
		p.t.Fatal(err)
	}
	if loc := w.Header().Get("Location"); loc != "" {
		return loc
	}
	p.t.Fatalf("samltest: no redirect answer: %d %.300s", w.Code, w.Body.String())
	return ""
}
