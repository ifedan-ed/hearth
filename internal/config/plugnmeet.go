package config

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"net/url"
	"strings"
)

// PlugNmeet is one installation's optional meeting connection. Neither
// credential is a browser setting. It does not configure Talk's calls.
type PlugNmeet struct {
	URL, Key, Secret string
	RootCAs          *x509.CertPool // nil uses system trust
	// Recording: the server has plugNmeet's recorder, so organisers may
	// allow recording (PLUGNMEET_RECORDING).
	Recording bool
}

// Keep the key and secret out of anything that prints the settings.
func (PlugNmeet) String() string   { return "plugNmeet settings" }
func (PlugNmeet) GoString() string { return "plugNmeet settings" }

// plugNmeet reads the provider settings together. Reject Hearth's own host
// even on another port because session cookies are shared across ports.
func (r *reader) plugNmeet(public *url.URL) PlugNmeet {
	caFile := r.str("PLUGNMEET_CA_FILE", "")
	if caFile == "" && r.str("PLUGNMEET_URL", "") == "" && r.str("PLUGNMEET_API_KEY_FILE", "") == "" && r.str("PLUGNMEET_API_SECRET_FILE", "") == "" {
		return PlugNmeet{}
	}
	p := PlugNmeet{
		URL:       r.required("PLUGNMEET_URL"),
		Key:       r.secretFile("PLUGNMEET_API_KEY_FILE"),
		Secret:    r.secretFile("PLUGNMEET_API_SECRET_FILE"),
		Recording: r.bool("PLUGNMEET_RECORDING", false),
	}
	u, err := url.Parse(p.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		(u.EscapedPath() != "/" && u.EscapedPath() != "") || strings.ContainsAny(p.URL, "?#") ||
		strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), strings.TrimSuffix(public.Hostname(), ".")) {
		r.fail("PLUGNMEET_URL requires a dedicated HTTPS origin without a path")
	}
	if strings.ContainsAny(p.Key, "\r\n") {
		r.fail("PLUGNMEET_API_KEY_FILE must hold a single API key")
	}
	if p.Secret != "" && len(p.Secret) < 32 {
		r.fail("PLUGNMEET_API_SECRET_FILE must hold at least 32 bytes")
	}
	if caFile != "" {
		data, err := r.readFile(caFile)
		if err != nil {
			r.fail("PLUGNMEET_CA_FILE cannot be read")
		} else if p.RootCAs = meetingRoots(data); p.RootCAs == nil {
			r.fail("PLUGNMEET_CA_FILE must contain one or more PEM CA certificates")
		}
	}
	return p
}

// meetingRoots rejects partial bundles and private keys. An explicit
// bundle replaces system trust only on requests to this provider.
func meetingRoots(data []byte) *x509.CertPool {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil
	}
	roots := x509.NewCertPool()
	for len(data) != 0 {
		const begin = "-----BEGIN CERTIFICATE-----"
		if !bytes.HasPrefix(data, []byte(begin)) {
			return nil
		}
		block, rest := pem.Decode(data)
		// Decode can skip malformed PEM and find a later valid block.
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 ||
			bytes.Count(data[:len(data)-len(rest)], []byte(begin)) != 1 {
			return nil
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil || !cert.IsCA {
			return nil
		}
		roots.AddCert(cert)
		data = bytes.TrimSpace(rest)
	}
	return roots
}
