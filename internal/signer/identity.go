package signer

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"time"

	"software.sslmate.com/src/go-pkcs12"

	"hearth/internal/signer/api"
)

// Identity is a certificate the signer signs with: the end certificate,
// its chain up to (not including) a self-signed root, and its key.
type Identity struct {
	Leaf    *x509.Certificate
	Parents []*x509.Certificate
	Key     crypto.Signer
}

// Fingerprint is the end certificate's SHA-256, for the audit lines.
func (id *Identity) Fingerprint() string {
	h := sha256.Sum256(id.Leaf.Raw)
	return hex.EncodeToString(h[:])
}

// identityFromPEM reads PEM text holding one or more certificates and one
// private key (PKCS #8, SEC 1 or PKCS #1), in any order: what Caddy,
// certbot (fullchain.pem and privkey.pem together), Traefik and most
// exports write.
func identityFromPEM(b []byte) (*Identity, error) {
	var certs []*x509.Certificate
	var key crypto.Signer
	for {
		var blk *pem.Block
		blk, b = pem.Decode(b)
		if blk == nil {
			break
		}
		switch blk.Type {
		case "CERTIFICATE":
			c, err := x509.ParseCertificate(blk.Bytes)
			if err != nil {
				return nil, fmt.Errorf("a certificate that cannot be read: %w", err)
			}
			certs = append(certs, c)
		case "PRIVATE KEY", "EC PRIVATE KEY", "RSA PRIVATE KEY":
			if key != nil {
				return nil, errors.New("more than one private key")
			}
			k, err := parseKey(blk)
			if err != nil {
				return nil, err
			}
			key = k
		case "ENCRYPTED PRIVATE KEY":
			return nil, errors.New("the private key is encrypted: export it without a password, or upload a .p12 file")
		}
	}
	if len(certs) == 0 {
		return nil, errors.New("no certificate")
	}
	if key == nil {
		return nil, errors.New("no private key")
	}
	return assemble(certs, key)
}

// identityFromPKCS12 opens a .p12 or .pfx file (an Apple distribution
// certificate exported from Keychain Access, say).
func identityFromPKCS12(b []byte, password string) (*Identity, error) {
	key, leaf, chain, err := pkcs12.DecodeChain(b, password)
	if err != nil {
		if errors.Is(err, pkcs12.ErrIncorrectPassword) {
			return nil, errors.New("the password does not open the file")
		}
		return nil, fmt.Errorf("not a PKCS #12 file that can be read: %w", err)
	}
	s, ok := key.(crypto.Signer)
	if !ok {
		return nil, errors.New("the key cannot sign")
	}
	return assemble(append([]*x509.Certificate{leaf}, chain...), s)
}

// parseKey reads one PEM private key.
func parseKey(blk *pem.Block) (crypto.Signer, error) {
	var k any
	var err error
	switch blk.Type {
	case "EC PRIVATE KEY":
		k, err = x509.ParseECPrivateKey(blk.Bytes)
	case "RSA PRIVATE KEY":
		k, err = x509.ParsePKCS1PrivateKey(blk.Bytes)
	default:
		k, err = x509.ParsePKCS8PrivateKey(blk.Bytes)
	}
	if err != nil {
		return nil, fmt.Errorf("a private key that cannot be read: %w", err)
	}
	switch s := k.(type) {
	case *ecdsa.PrivateKey, *rsa.PrivateKey, ed25519.PrivateKey:
		return s.(crypto.Signer), nil
	}
	return nil, fmt.Errorf("a %T key", k)
}

// assemble finds the certificate the key belongs to and orders the
// others from it upward, issuer by issuer; certificates off that path
// and a self-signed root at its top are left out (a device has its
// roots).
func assemble(certs []*x509.Certificate, key crypto.Signer) (*Identity, error) {
	type pub interface{ Equal(crypto.PublicKey) bool }
	var leaf *x509.Certificate
	for _, c := range certs {
		if p, ok := c.PublicKey.(pub); ok && p.Equal(key.Public()) {
			leaf = c
			break
		}
	}
	if leaf == nil {
		return nil, errors.New("the private key belongs to none of the certificates")
	}
	id := &Identity{Leaf: leaf, Key: key}
	cur := leaf
	for len(id.Parents) < len(certs) {
		var next *x509.Certificate
		for _, c := range certs {
			if c != cur && bytes.Equal(c.RawSubject, cur.RawIssuer) && cur.CheckSignatureFrom(c) == nil {
				next = c
				break
			}
		}
		if next == nil || selfSigned(next) {
			break
		}
		id.Parents = append(id.Parents, next)
		cur = next
	}
	return id, nil
}

// selfSigned says whether c is a root (issued by itself).
func selfSigned(c *x509.Certificate) bool {
	return bytes.Equal(c.RawSubject, c.RawIssuer) && c.CheckSignatureFrom(c) == nil
}

// describe fills what Status says of a certificate; usable and problem
// are the caller's judgement.
func describe(id *Identity, roots *x509.CertPool, now time.Time) api.Certificate {
	na := id.Leaf.NotAfter
	return api.Certificate{
		Present:  true,
		Subject:  nameOf(id.Leaf.Subject.CommonName, id.Leaf.Subject.String()),
		Issuer:   nameOf(id.Leaf.Issuer.CommonName, id.Leaf.Issuer.String()),
		NotAfter: &na,
		Trusted:  verify(id, roots, "", now) == nil,
	}
}

func nameOf(cn, full string) string {
	if cn != "" {
		return cn
	}
	return full
}

// verify checks id's chain against roots (nil: the system's) at now, and
// that it names host when host is not empty. Any extended key usage is
// accepted: iOS checks a profile's signature, not that its certificate is
// meant for code signing, and a TLS certificate is what the domain mode
// uses.
func verify(id *Identity, roots *x509.CertPool, host string, now time.Time) error {
	inter := x509.NewCertPool()
	for _, p := range id.Parents {
		inter.AddCert(p)
	}
	_, err := id.Leaf.Verify(x509.VerifyOptions{
		DNSName:       host,
		Roots:         roots,
		Intermediates: inter,
		CurrentTime:   now,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
	})
	return err
}

// withinDates refuses a certificate not yet valid or expired at now.
func withinDates(c *x509.Certificate, now time.Time) error {
	if now.Before(c.NotBefore) {
		return errors.New("not valid yet")
	}
	if now.After(c.NotAfter) {
		return errors.New("expired")
	}
	return nil
}

// marshalPEM writes id as PEM: the chain from the end certificate up, then
// the key as PKCS #8. It is how an uploaded certificate is kept.
func marshalPEM(id *Identity) ([]byte, error) {
	var b bytes.Buffer
	for _, c := range append([]*x509.Certificate{id.Leaf}, id.Parents...) {
		if err := pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: c.Raw}); err != nil {
			return nil, err
		}
	}
	der, err := x509.MarshalPKCS8PrivateKey(id.Key)
	if err != nil {
		return nil, err
	}
	if err := pem.Encode(&b, &pem.Block{Type: "PRIVATE KEY", Bytes: der}); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
