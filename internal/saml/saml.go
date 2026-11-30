// Package saml is Hearth as a SAML 2.0 service provider
// (docs/plans/organisations.md, section 16): signing people in through an
// organisation's SAML identity provider (Active Directory Federation
// Services, Microsoft Entra ID, Okta, Keycloak, Shibboleth). Hearth is
// never an identity provider.
//
// The protocol is github.com/crewjam/saml (decisions.md, "SAML sign-in as
// a service provider": the library chosen, and why). This package is the
// one place that speaks it: it turns the saved settings into a service
// provider, reads an identity provider's metadata, makes the requests
// Hearth sends and checks what comes back. What a sign-in then does with
// the person (accounts, links, groups, sessions) is internal/sso's, the
// same for SAML as for OpenID Connect.
//
// The rules held here, on top of the library's own checks (signatures,
// audience, destination, times, replay):
//
//   - an assertion must carry its own valid signature by the provider; a
//     signature on the response around it alone is refused;
//   - an encrypted assertion is read with Hearth's own key, and the
//     settings may refuse every assertion that is not encrypted;
//   - a transient NameID is refused: it changes at every sign-in and so
//     cannot name a person (accounts are linked by issuer and subject);
//   - a response nobody asked for (a sign-in started at the provider) is
//     accepted only when the settings allow it;
//   - single logout messages must be signed by the provider.
package saml

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/beevik/etree"
	csaml "github.com/crewjam/saml"
	"github.com/crewjam/saml/samlsp"
	dsig "github.com/russellhaering/goxmldsig"
)

// The service provider's addresses, under Hearth's API. MetadataPath is
// also the entity ID (the SAML convention, and what providers expect to
// import from).
const (
	MetadataPath = "/api/v1/auth/saml/metadata"
	ACSPath      = "/api/v1/auth/saml/acs"
	SLOPath      = "/api/v1/auth/saml/slo"
)

// Config is what a service provider is made from.
type Config struct {
	// Origin is Hearth's public origin.
	Origin string
	// Key and Cert are Hearth's own: they sign requests and decrypt
	// assertions (KeyPair).
	Key  *rsa.PrivateKey
	Cert *x509.Certificate
	// IdP is the identity provider's metadata (nil: only the service
	// provider's own metadata can be given, nothing else works).
	IdP *csaml.EntityDescriptor
	// Encrypted: refuse an assertion that was not encrypted.
	Encrypted bool
	// IdPInitiated: accept a response nobody asked for.
	IdPInitiated bool
	// Replay remembers the assertions and logout requests used.
	Replay csaml.AssertionReplayCache
}

// SP is one service provider, made from settings that do not change
// while it is in use (a saved change makes a new one).
type SP struct {
	sp  *csaml.ServiceProvider
	cfg Config
}

// New makes the service provider.
func New(cfg Config) (*SP, error) {
	if cfg.Key == nil || cfg.Cert == nil {
		return nil, errors.New("saml: no service provider key")
	}
	md, err := url.Parse(cfg.Origin + MetadataPath)
	if err != nil {
		return nil, err
	}
	acs, _ := url.Parse(cfg.Origin + ACSPath)
	slo, _ := url.Parse(cfg.Origin + SLOPath)
	sp := &csaml.ServiceProvider{
		EntityID: md.String(), Key: cfg.Key, Certificate: cfg.Cert, MetadataURL: *md, AcsURL: *acs, SloURL: *slo,
		IDPMetadata: cfg.IdP,
		// A person is a stable subject: persistent, never transient.
		AuthnNameIDFormat: csaml.PersistentNameIDFormat,
		// Every request Hearth sends is signed (providers that require
		// signed requests, Keycloak's default, accept them; the others
		// ignore the signature).
		SignatureMethod: dsig.RSASHA256SignatureMethod,
		// The POST binding only: the artifact binding would need a
		// back channel to the provider for every sign-in.
		AssertionConsumerServiceBindings: []string{csaml.HTTPPostBinding},
		LogoutBindings:                   []string{csaml.HTTPRedirectBinding, csaml.HTTPPostBinding},
		AllowIDPInitiated:                cfg.IdPInitiated,
		RejectSHA1Signatures:             true,
		RequireSignedResponseForCBC:      true,
		ReplayCache:                      cfg.Replay,
		LimitRelayStateLength:            true,
		MetadataValidDuration:            7 * 24 * time.Hour,
	}
	return &SP{sp: sp, cfg: cfg}, nil
}

// EntityID is the service provider's entity ID.
func (s *SP) EntityID() string { return s.sp.EntityID }

// Metadata is the service provider's metadata, signed, to give to the
// identity provider (by address or as a file).
func (s *SP) Metadata() ([]byte, error) {
	el, err := s.sp.SignedMetadata()
	if err != nil {
		return nil, err
	}
	doc := etree.NewDocument()
	doc.SetRoot(el)
	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	if _, err := doc.WriteTo(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ErrNoProvider: the identity provider's metadata is not there.
var ErrNoProvider = errors.New("saml: no identity provider")

// AuthnRequest is the address that sends the browser to the provider to
// sign in (the redirect binding), with relay carried through, and the
// request's ID that its answer must name. fresh asks the provider to sign
// the person in again even when it has a session (ForceAuthn), for a
// confirmation.
func (s *SP) AuthnRequest(relay string, fresh bool) (to, id string, err error) {
	if s.cfg.IdP == nil {
		return "", "", ErrNoProvider
	}
	sp := *s.sp
	if fresh {
		t := true
		sp.ForceAuthn = &t
	}
	loc := sp.GetSSOBindingLocation(csaml.HTTPRedirectBinding)
	if loc == "" {
		return "", "", errors.New("saml: the provider offers no redirect sign-in")
	}
	req, err := sp.MakeAuthenticationRequest(loc, csaml.HTTPRedirectBinding, csaml.HTTPPostBinding)
	if err != nil {
		return "", "", err
	}
	u, err := req.Redirect(relay, &sp)
	if err != nil {
		return "", "", err
	}
	return u.String(), req.ID, nil
}

// Identity is what a provider's assertion says about the person.
type Identity struct {
	// Issuer is the provider's entity ID; Subject the NameID's value
	// (with its Format), the person's stable name there.
	Issuer, Subject, Format string
	// SessionIndex names the provider's session (for single logout).
	SessionIndex string
	// AuthnInstant is when the provider signed the person in.
	AuthnInstant time.Time
	// Attributes by Name, and by FriendlyName where it has one.
	Attributes map[string][]string
	// ClassRefs are the authentication context classes (how the person
	// signed in there).
	ClassRefs []string
	// Unsolicited: no request of Hearth's asked for it.
	Unsolicited bool
}

// Refusals of a response that the sign-in page tells apart from a plain
// failure.
var (
	// ErrUnsigned: the assertion carries no signature of its own.
	ErrUnsigned = errors.New("saml: the assertion is not signed")
	// ErrPlain: the settings want encrypted assertions only.
	ErrPlain = errors.New("saml: the assertion is not encrypted")
	// ErrTransient: the NameID is transient (or missing).
	ErrTransient = errors.New("saml: no persistent subject")
)

// Response checks a SAMLResponse posted to the ACS: requestIDs are the
// requests it may answer (none for one nobody asked for, accepted only
// with IdPInitiated).
func (s *SP) Response(samlResponse string, requestIDs []string) (*Identity, error) {
	if s.cfg.IdP == nil {
		return nil, ErrNoProvider
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(samlResponse))
	if err != nil {
		return nil, fmt.Errorf("saml: the response is not base64: %w", err)
	}
	a, err := s.sp.ParseXMLResponse(raw, requestIDs, s.sp.AcsURL)
	if err != nil {
		return nil, describe(err)
	}
	if a.Signature == nil {
		return nil, ErrUnsigned
	}
	if s.cfg.Encrypted && !encrypted(raw) {
		return nil, ErrPlain
	}
	if a.Subject == nil || a.Subject.NameID == nil || strings.TrimSpace(a.Subject.NameID.Value) == "" ||
		a.Subject.NameID.Format == string(csaml.TransientNameIDFormat) {
		return nil, ErrTransient
	}
	id := &Identity{Issuer: s.cfg.IdP.EntityID, Subject: strings.TrimSpace(a.Subject.NameID.Value), Format: a.Subject.NameID.Format,
		Attributes: map[string][]string{}, Unsolicited: len(requestIDs) == 0}
	for _, st := range a.AuthnStatements {
		if id.SessionIndex == "" {
			id.SessionIndex = st.SessionIndex
		}
		if st.AuthnInstant.After(id.AuthnInstant) {
			id.AuthnInstant = st.AuthnInstant
		}
		if st.AuthnContext.AuthnContextClassRef != nil {
			id.ClassRefs = append(id.ClassRefs, strings.TrimSpace(st.AuthnContext.AuthnContextClassRef.Value))
		}
	}
	for _, st := range a.AttributeStatements {
		for _, at := range st.Attributes {
			var vals []string
			for _, v := range at.Values {
				if t := strings.TrimSpace(v.Value); t != "" {
					vals = append(vals, t)
				}
			}
			id.Attributes[at.Name] = append(id.Attributes[at.Name], vals...)
			if at.FriendlyName != "" && at.FriendlyName != at.Name {
				id.Attributes[at.FriendlyName] = append(id.Attributes[at.FriendlyName], vals...)
			}
		}
	}
	return id, nil
}

// describe keeps the library's private reason (what failed) in the error
// for the log; the person is only told it failed.
func describe(err error) error {
	var ire *csaml.InvalidResponseError
	if errors.As(err, &ire) && ire.PrivateErr != nil {
		return fmt.Errorf("saml: response refused: %w", ire.PrivateErr)
	}
	return fmt.Errorf("saml: response refused: %w", err)
}

// encrypted says whether the response carried its assertion encrypted
// (an EncryptedAssertion, and no plain Assertion beside it). Read after
// the library accepted the response, so the bytes are well formed.
func encrypted(raw []byte) bool {
	doc := etree.NewDocument()
	if err := doc.ReadFromBytes(raw); err != nil || doc.Root() == nil {
		return false
	}
	enc := false
	for _, el := range doc.Root().ChildElements() {
		switch el.Tag {
		case "Assertion":
			return false
		case "EncryptedAssertion":
			enc = true
		}
	}
	return enc
}

// mfaClasses are the authentication context classes and methods that say
// the provider asked a second step: the REFEDS MFA profile, Microsoft's
// (Entra ID, AD FS), and SAML's own two-factor classes.
var mfaClasses = []string{
	"https://refeds.org/profile/mfa",
	"http://schemas.microsoft.com/claims/multipleauthn",
	"urn:oasis:names:tc:SAML:2.0:ac:classes:MobileTwoFactorContract",
	"urn:oasis:names:tc:SAML:2.0:ac:classes:MobileTwoFactorUnregistered",
	"urn:oasis:names:tc:SAML:2.0:ac:classes:TimeSyncToken",
}

// methodsAttribute is where Entra ID and AD FS list the ways used.
const methodsAttribute = "http://schemas.microsoft.com/claims/authnmethodsreferences"

// MFA says whether the provider says it asked for a second step.
func (id *Identity) MFA() bool {
	for _, c := range append(slices.Clone(id.ClassRefs), id.Attributes[methodsAttribute]...) {
		if slices.Contains(mfaClasses, c) {
			return true
		}
	}
	return false
}

// LogoutRequest is the address that signs the person out at the provider
// too (Hearth's sign-out), and the request's ID its answer names. "" when
// the provider offers no redirect sign-out.
func (s *SP) LogoutRequest(subject, sessionIndex, relay string) (to, id string, err error) {
	if s.cfg.IdP == nil {
		return "", "", ErrNoProvider
	}
	loc := s.sp.GetSLOBindingLocation(csaml.HTTPRedirectBinding)
	if loc == "" {
		return "", "", nil
	}
	var opts []csaml.LogoutRequestOption
	if sessionIndex != "" {
		opts = append(opts, csaml.WithSessionIndex(sessionIndex))
	}
	req, err := s.sp.MakeLogoutRequest(loc, subject, opts...)
	if err != nil {
		return "", "", err
	}
	u, err := s.sp.RedirectLogoutRequestURL(req, relay)
	if err != nil {
		return "", "", err
	}
	return u.String(), req.ID, nil
}

// LogoutNotice is a provider's signed request to end a person's sessions
// (its single logout, started there or by another service).
type LogoutNotice struct {
	ID             string
	Subject        string
	SessionIndexes []string
}

// LogoutNotice checks a LogoutRequest (the redirect or the POST binding;
// signed by the provider, or refused).
func (s *SP) LogoutNotice(r *http.Request) (*LogoutNotice, error) {
	if s.cfg.IdP == nil {
		return nil, ErrNoProvider
	}
	req, err := s.sp.ValidateLogoutRequest(r)
	if err != nil {
		return nil, describe(err)
	}
	n := &LogoutNotice{ID: req.ID}
	if req.NameID != nil {
		n.Subject = strings.TrimSpace(req.NameID.Value)
	}
	for _, si := range req.AllSessionIndexes() {
		if v := strings.TrimSpace(si.Value); v != "" {
			n.SessionIndexes = append(n.SessionIndexes, v)
		}
	}
	return n, nil
}

// LogoutAnswer is the address that tells the provider its logout request
// was carried out (a signed LogoutResponse, the redirect binding); "" when
// the provider offers no redirect sign-out to answer at.
func (s *SP) LogoutAnswer(requestID, relay string) (string, error) {
	if s.sp.GetSLOBindingLocation(csaml.HTTPRedirectBinding) == "" {
		return "", nil
	}
	u, err := s.sp.MakeRedirectLogoutResponse(requestID, relay)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

// LogoutDone checks the provider's answer to Hearth's own logout request
// (requestIDs: the ones it may answer).
func (s *SP) LogoutDone(r *http.Request, requestIDs []string) error {
	if s.cfg.IdP == nil {
		return ErrNoProvider
	}
	_, err := s.sp.ParseLogoutResponse(r, requestIDs)
	if err != nil {
		return describe(err)
	}
	return nil
}

// ParseMetadata reads an identity provider's metadata (an EntityDescriptor,
// or an EntitiesDescriptor holding exactly one provider): it must offer
// sign-in by redirect and a signing certificate.
func ParseMetadata(data []byte) (*csaml.EntityDescriptor, error) {
	ed, err := samlsp.ParseMetadata(data)
	if err != nil {
		return nil, fmt.Errorf("saml: not a provider's metadata: %w", err)
	}
	if ed.EntityID == "" || len(ed.IDPSSODescriptors) == 0 {
		return nil, errors.New("saml: the metadata describes no identity provider")
	}
	sp := csaml.ServiceProvider{IDPMetadata: ed}
	if sp.GetSSOBindingLocation(csaml.HTTPRedirectBinding) == "" {
		return nil, errors.New("saml: the provider offers no redirect sign-in")
	}
	signing := false
	for _, d := range ed.IDPSSODescriptors {
		for _, k := range d.KeyDescriptors {
			if (k.Use == "" || k.Use == "signing") && len(k.KeyInfo.X509Data.X509Certificates) > 0 {
				signing = true
			}
		}
	}
	if !signing {
		return nil, errors.New("saml: the metadata names no signing certificate")
	}
	return ed, nil
}

// MaxMetadata is the largest metadata document read.
const MaxMetadata = 1 << 20

// CheckURL accepts a metadata address: https, or http on this machine
// only (the tests' throwaway provider).
func CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return errors.New("saml: the metadata address must be a plain https URL")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if ip := net.ParseIP(host); (ip != nil && ip.IsLoopback()) || host == "localhost" {
			return nil
		}
	}
	return errors.New("saml: the metadata address must be a plain https URL")
}

// fetchClient fetches metadata: a short wait, no redirects to elsewhere
// than https.
var fetchClient = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
	if len(via) >= 3 || CheckURL(r.URL.String()) != nil {
		return errors.New("saml: redirect refused")
	}
	return nil
}}

// Fetch reads a provider's metadata from its address, and checks it.
func Fetch(ctx context.Context, address string) ([]byte, *csaml.EntityDescriptor, error) {
	if err := CheckURL(address); err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Accept", "application/samlmetadata+xml, application/xml, text/xml")
	res, err := fetchClient.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("saml: metadata not read: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("saml: metadata answered %d", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, MaxMetadata+1))
	if err != nil {
		return nil, nil, err
	}
	if len(b) > MaxMetadata {
		return nil, nil, errors.New("saml: the metadata is too large")
	}
	ed, err := ParseMetadata(b)
	return b, ed, err
}

// NewKey makes Hearth's service provider key and its self-signed
// certificate (RSA, so providers can encrypt to it; ten years, as
// metadata certificates are trusted by being in the metadata, not by
// their dates).
func NewKey(origin string) (keyDER, certDER []byte, err error) {
	key, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, nil, err
	}
	host := origin
	if u, err := url.Parse(origin); err == nil && u.Host != "" {
		host = u.Hostname()
	}
	now := time.Now()
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: host}, NotBefore: now.Add(-time.Hour),
		NotAfter: now.AddDate(10, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment}
	certDER, err = x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	return x509.MarshalPKCS1PrivateKey(key), certDER, nil
}

// ParseKey reads a key and certificate NewKey made.
func ParseKey(keyDER, certDER []byte) (*rsa.PrivateKey, *x509.Certificate, error) {
	key, err := x509.ParsePKCS1PrivateKey(keyDER)
	if err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(certDER)
	if err != nil {
		return nil, nil, err
	}
	return key, cert, nil
}
