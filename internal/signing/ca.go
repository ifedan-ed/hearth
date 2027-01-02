package signing

// Hearth's signing certificate authority.
//
// One self-signed root, made on first use, its key sealed with the master
// key. It issues three kinds of certificate (signing_certs.kind):
// personal (a person asks for one in Certificates and signs with it),
// signer (made for one signer of one request, naming them, so the
// signature itself says who signed) and seal (Hearth's own, for the
// completion certificates). Every certificate it issues names Hearth's
// published revocation list and authority certificate
// (/api/v1/signing/ca.crl, ca.crt); a fresh list is put into each signed
// document's validation data, so the document carries its own proof.
//
// A signature made this way is trusted only where Hearth's root is
// installed: the screens say so. People who need wider trust bring their
// own certificate (Office's per-person certificate store).

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
	pkcs12 "software.sslmate.com/src/go-pkcs12"

	"hearth/internal/db/store"
	"hearth/internal/secretbox"
)

// CA is the loaded authority.
type CA struct {
	Cert *x509.Certificate
	key  crypto.Signer
}

// caName is the authority's name: the instance's host, so two Hearths'
// authorities are told apart.
func (s *Service) caName() string {
	host := s.d.Origin
	if u, err := url.Parse(s.d.Origin); err == nil && u.Host != "" {
		host = u.Host
	}
	return "Hearth Document Signing CA (" + host + ")"
}

// CRLURL and CertURL are where the authority publishes itself.
func (s *Service) CRLURL() string  { return s.d.Origin + "/api/v1/signing/ca.crl" }
func (s *Service) CertURL() string { return s.d.Origin + "/api/v1/signing/ca.crt" }

// ca loads the authority, making it the first time.
func (s *Service) ca(ctx context.Context) (*CA, error) {
	row, err := s.q.GetSigningCA(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		row, err = s.makeCA(ctx)
	}
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(row.CertDer)
	if err != nil {
		return nil, err
	}
	der, err := s.box.Open(row.KeySealed, caContext)
	if err != nil {
		return nil, err
	}
	key, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, err
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return nil, errors.New("signing: the authority's key cannot sign")
	}
	return &CA{Cert: cert, key: signer}, nil
}

// makeCA creates the root. Two instances racing both make one; the first
// insert wins and the other reads it back.
func (s *Service) makeCA(ctx context.Context) (store.SigningCa, error) {
	key, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		return store.SigningCa{}, err
	}
	now := s.now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: randomSerial(), Subject: pkix.Name{CommonName: s.caName(), Organization: []string{"Hearth"}},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(20, 0, 0),
		IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return store.SigningCa{}, err
	}
	pk, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return store.SigningCa{}, err
	}
	sealed, err := s.box.Seal(pk, caContext)
	if err != nil {
		return store.SigningCa{}, err
	}
	row, err := s.q.CreateSigningCA(ctx, store.CreateSigningCAParams{CertDer: der, KeySealed: sealed})
	if errors.Is(err, pgx.ErrNoRows) {
		return s.q.GetSigningCA(ctx)
	}
	return row, err
}

func randomSerial() *big.Int {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[0] &= 0x7f
	return new(big.Int).SetBytes(b)
}

// issued is a certificate the authority made, with its key.
type issued struct {
	cert *x509.Certificate
	key  crypto.Signer
}

// serial is the certificate's number as it is recorded.
func (is *issued) serial() string { return hex.EncodeToString(is.cert.SerialNumber.Bytes()) }

// issue makes and records a certificate of kind for name and email.
func (s *Service) issue(ctx context.Context, kind string, userID *int64, name, email string, valid time.Duration) (*issued, error) {
	ca, err := s.ca(ctx)
	if err != nil {
		return nil, err
	}
	is, err := s.newCert(ca, name, email, valid)
	if err != nil {
		return nil, err
	}
	pk, err := x509.MarshalPKCS8PrivateKey(is.key)
	if err != nil {
		return nil, err
	}
	sealed, err := s.box.Seal(pk, certContext(is.serial()))
	if err != nil {
		return nil, err
	}
	return is, s.keepCert(ctx, s.q, is, kind, userID, email, sealed)
}

// keepCert records a certificate the authority made, with its key sealed
// (empty: one that signs once, whose key is not kept).
func (s *Service) keepCert(ctx context.Context, q *store.Queries, is *issued, kind string, userID *int64, email string, sealed []byte) error {
	_, err := q.AddSigningCert(ctx, store.AddSigningCertParams{Kind: kind, UserID: userID, Email: email, Serial: is.serial(),
		CertDer: is.cert.Raw, KeySealed: sealed, NotAfter: is.cert.NotAfter})
	return err
}

// newCert makes a certificate for name and email under ca, with a new key.
func (s *Service) newCert(ca *CA, name, email string, valid time.Duration) (*issued, error) {
	// ECDSA P-256: recommended by ETSI TS 119 312 V2.1.1 with no end date
	// of its own, where RSA under 3000 bits may not be certified after
	// 2026; and quick to make, one per signer.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	subject := pkix.Name{CommonName: name, Organization: []string{"Signed through Hearth"}}
	tmpl := &x509.Certificate{
		SerialNumber: randomSerial(), Subject: subject,
		NotBefore: now.Add(-5 * time.Minute), NotAfter: now.Add(valid),
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageContentCommitment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection},
		CRLDistributionPoints: []string{s.CRLURL()},
		IssuingCertificateURL: []string{s.CertURL()},
	}
	if email != "" {
		tmpl.EmailAddresses = []string{email}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.Cert, key.Public(), ca.key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	return &issued{cert: cert, key: key}, err
}

// open turns a stored certificate row back into a usable one.
func (s *Service) open(row store.SigningCert) (*issued, error) {
	cert, err := x509.ParseCertificate(row.CertDer)
	if err != nil {
		return nil, err
	}
	der, err := s.box.Open(row.KeySealed, certContext(row.Serial))
	if err != nil {
		return nil, err
	}
	k, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, err
	}
	key, ok := k.(crypto.Signer)
	if !ok {
		return nil, errors.New("signing: unexpected key type")
	}
	return &issued{cert: cert, key: key}, nil
}

// seal is Hearth's own certificate for completion certificates, made the
// first time and again a month before it ends.
func (s *Service) seal(ctx context.Context) (*issued, error) {
	row, err := s.q.SealSigningCert(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.issue(ctx, "seal", nil, "Hearth signing service ("+hostOf(s.d.Origin)+")", "", 3*365*24*time.Hour)
	}
	if err != nil {
		return nil, err
	}
	return s.open(row)
}

func hostOf(origin string) string {
	if u, err := url.Parse(origin); err == nil && u.Host != "" {
		return u.Host
	}
	return origin
}

// p12 is a certificate, its key and the authority as the engine takes
// identities.
func (s *Service) p12(ctx context.Context, is *issued) ([]byte, string, error) {
	ca, err := s.ca(ctx)
	if err != nil {
		return nil, "", err
	}
	return ca.p12(is)
}

// p12 packs a certificate, its key and the authority into PKCS#12 under
// a one-time password.
func (ca *CA) p12(is *issued) ([]byte, string, error) {
	pw := hex.EncodeToString(randomSerial().Bytes())
	data, err := pkcs12.Modern.Encode(is.key, is.cert, []*x509.Certificate{ca.Cert}, pw)
	return data, pw, err
}

// CRL is a revocation list issued now, valid a week, listing every
// certificate the authority revoked.
func (s *Service) CRL(ctx context.Context) ([]byte, error) {
	ca, err := s.ca(ctx)
	if err != nil {
		return nil, err
	}
	n, err := s.q.NextCRLNumber(ctx)
	if err != nil {
		return nil, err
	}
	revoked, err := s.q.RevokedSigningCerts(ctx)
	if err != nil {
		return nil, err
	}
	entries := make([]x509.RevocationListEntry, 0, len(revoked))
	for _, r := range revoked {
		b, err := hex.DecodeString(r.Serial)
		if err != nil || r.RevokedAt == nil {
			continue
		}
		entries = append(entries, x509.RevocationListEntry{SerialNumber: new(big.Int).SetBytes(b), RevocationTime: r.RevokedAt.UTC()})
	}
	now := s.now().UTC()
	return x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
		Number: big.NewInt(n), ThisUpdate: now, NextUpdate: now.Add(7 * 24 * time.Hour), RevokedCertificateEntries: entries,
	}, ca.Cert, ca.key)
}

// CACert is the authority's certificate (DER).
func (s *Service) CACert(ctx context.Context) ([]byte, error) {
	ca, err := s.ca(ctx)
	if err != nil {
		return nil, err
	}
	return ca.Cert.Raw, nil
}

// SigningCertificates is what a person can sign with.
type SigningCertificates struct {
	// Own: the person's own certificate (kept with Office's settings).
	Own *SigningCertInfo `json:"own,omitempty"`
	// Hearth: a certificate Hearth issued them.
	Hearth *SigningCertInfo `json:"hearth,omitempty"`
	// Authority is Hearth's authority, to install where its signatures
	// should be trusted.
	Authority SigningCertInfo `json:"authority"`
	// AuthorityURL is where its certificate can be downloaded.
	AuthorityURL string `json:"authorityUrl"`
	// Timestamps: signatures get a timestamp (and long-term validation).
	Timestamps bool `json:"timestamps"`
}

// SigningCertInfo describes one certificate.
type SigningCertInfo struct {
	Subject     string    `json:"subject"`
	Issuer      string    `json:"issuer"`
	NotAfter    time.Time `json:"notAfter"`
	Fingerprint string    `json:"fingerprint"`
}

func certInfo(c *x509.Certificate) *SigningCertInfo {
	sum := sha256Hex(c.Raw)
	return &SigningCertInfo{Subject: c.Subject.String(), Issuer: c.Issuer.String(), NotAfter: c.NotAfter, Fingerprint: sum}
}

// CertificatesOf lists what u can sign with.
func (s *Service) CertificatesOf(ctx context.Context, u User) (SigningCertificates, error) {
	ca, err := s.ca(ctx)
	if err != nil {
		return SigningCertificates{}, err
	}
	out := SigningCertificates{Authority: *certInfo(ca.Cert), AuthorityURL: s.CertURL(), Timestamps: s.d.Engine.TSA() != ""}
	if certPEM, _, _, err := s.d.Office.SigningMaterial(ctx, u.ID); err != nil {
		return out, err
	} else if certPEM != "" {
		if b, _ := pem.Decode([]byte(certPEM)); b != nil {
			if c, err := x509.ParseCertificate(b.Bytes); err == nil {
				out.Own = certInfo(c)
			}
		}
	}
	row, err := s.q.PersonalSigningCert(ctx, &u.ID)
	switch {
	case err == nil:
		if c, err := x509.ParseCertificate(row.CertDer); err == nil {
			out.Hearth = certInfo(c)
		}
	case !errors.Is(err, pgx.ErrNoRows):
		return out, err
	}
	return out, nil
}

// IssuePersonal gives u a Hearth certificate (two years), replacing (and
// revoking) one they had.
func (s *Service) IssuePersonal(ctx context.Context, u User) (SigningCertificates, error) {
	if _, err := s.q.RevokePersonalSigningCerts(ctx, &u.ID); err != nil {
		return SigningCertificates{}, err
	}
	if _, err := s.issue(ctx, "personal", &u.ID, u.name(), u.Email, 2*365*24*time.Hour); err != nil {
		return SigningCertificates{}, err
	}
	return s.CertificatesOf(ctx, u)
}

// RevokePersonal revokes u's Hearth certificate.
func (s *Service) RevokePersonal(ctx context.Context, u User) (SigningCertificates, error) {
	if _, err := s.q.RevokePersonalSigningCerts(ctx, &u.ID); err != nil {
		return SigningCertificates{}, err
	}
	return s.CertificatesOf(ctx, u)
}

// ImportOwn stores a PKCS#12 file as the person's own certificate, in
// Office's store (one source of truth). An empty file removes it.
func (s *Service) ImportOwn(ctx context.Context, u User, p12 []byte, password string) (SigningCertificates, error) {
	if len(p12) == 0 {
		if err := s.d.Office.SetSigningMaterial(ctx, u.ID, "", "", ""); err != nil {
			return SigningCertificates{}, err
		}
		return s.CertificatesOf(ctx, u)
	}
	key, cert, chain, err := pkcs12.DecodeChain(p12, password)
	if err != nil {
		return SigningCertificates{}, faultInvalid("bad_certificate", "Not a PKCS#12 file, or the password is wrong")
	}
	if cert.NotAfter.Before(s.now()) {
		return SigningCertificates{}, faultInvalid("bad_certificate", "This certificate has expired")
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return SigningCertificates{}, faultInvalid("bad_certificate", fmt.Sprintf("Its key cannot be used: %v", err))
	}
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	var chainPEM string
	for _, c := range chain {
		chainPEM += string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw}))
	}
	if err := s.d.Office.SetSigningMaterial(ctx, u.ID, certPEM, keyPEM, chainPEM); err != nil {
		return SigningCertificates{}, err
	}
	return s.CertificatesOf(ctx, u)
}

// ForgetUser revokes the certificates an account held (users.OnDelete).
func (s *Service) ForgetUser(ctx context.Context, userID int64) error {
	return s.q.RevokeUserSigningCerts(ctx, &userID)
}

// SealedColumns are signing's private keys and the QTSP secret, sealed
// with the master key (internal/reseal).
var SealedColumns = []secretbox.Column{
	{Table: "signing_ca", Column: "key_sealed", Context: secretbox.Fixed(caContext)},
	{Table: "signing_certs", Column: "key_sealed", Fields: []string{"serial"},
		Context: func(f []string) (string, error) { return certContext(f[0]), nil }},
	{Table: "signing_settings", Column: "qtsp_secret_sealed", Context: secretbox.Fixed(qtspContext)},
}

// The contexts signing's sealed values are bound to: the CA's key, one
// issued certificate's key by its serial, and the QTSP secret.
const (
	caContext   = "signing:ca"
	qtspContext = "signing:qtsp"
)

func certContext(serial string) string { return "signing:cert:" + serial }
