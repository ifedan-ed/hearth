package signer

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Source is where the server's own TLS certificate for the domain is
// read from: the reverse proxy's storage, mounted read-only. Load reads
// the certificate chain and key as PEM; Stamp is cheap (file sizes and
// times only) and changes when they may have, so the signer reads them
// again only then.
type Source interface {
	// Name says what the source is, for Status and the log.
	Name() string
	Stamp() (string, error)
	Load() ([]byte, error)
}

// stampOf is the size and modification time of each file, in order.
func stampOf(paths ...string) (string, error) {
	var b strings.Builder
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "%s:%d:%d;", p, fi.Size(), fi.ModTime().UnixNano())
	}
	return b.String(), nil
}

// Files is a certificate chain file and a key file in PEM: certbot's
// /etc/letsencrypt/live/<domain>/fullchain.pem and privkey.pem (nginx,
// Apache), a copy a host script keeps, or any proxy's files.
type Files struct{ Cert, Key string }

func (f Files) Name() string { return "files" }

func (f Files) Stamp() (string, error) { return stampOf(f.Cert, f.Key) }

func (f Files) Load() ([]byte, error) {
	c, err := os.ReadFile(f.Cert)
	if err != nil {
		return nil, err
	}
	k, err := os.ReadFile(f.Key)
	if err != nil {
		return nil, err
	}
	return append(append(c, '\n'), k...), nil
}

// Caddy is Caddy's data directory (where it keeps "certificates/"):
// Caddy stores each name's chain and key as
// certificates/<issuer>/<domain>/<domain>.crt and .key. With several
// issuers holding one (Let's Encrypt and ZeroSSL, say), the most recently
// written is taken, as that is the one Caddy renewed last.
type Caddy struct{ Dir, Domain string }

func (c Caddy) Name() string { return "caddy" }

// pair finds the newest .crt for the domain and its .key beside it.
func (c Caddy) pair() (string, string, error) {
	// A domain is a host name: no separators to climb out with.
	if c.Domain == "" || strings.ContainsAny(c.Domain, `/\`) || strings.HasPrefix(c.Domain, ".") {
		return "", "", errors.New("caddy: not a domain name")
	}
	found, err := filepath.Glob(filepath.Join(c.Dir, "certificates", "*", c.Domain, c.Domain+".crt"))
	if err != nil {
		return "", "", err
	}
	if len(found) == 0 {
		return "", "", fmt.Errorf("caddy: no certificate for %s under %s", c.Domain, filepath.Join(c.Dir, "certificates"))
	}
	newest, at := "", int64(0)
	for _, p := range found {
		if fi, err := os.Stat(p); err == nil && fi.ModTime().UnixNano() > at {
			newest, at = p, fi.ModTime().UnixNano()
		}
	}
	if newest == "" {
		return "", "", fmt.Errorf("caddy: cannot read the certificates for %s", c.Domain)
	}
	return newest, strings.TrimSuffix(newest, ".crt") + ".key", nil
}

func (c Caddy) Stamp() (string, error) {
	crt, key, err := c.pair()
	if err != nil {
		return "", err
	}
	return stampOf(crt, key)
}

func (c Caddy) Load() ([]byte, error) {
	crt, key, err := c.pair()
	if err != nil {
		return nil, err
	}
	return Files{Cert: crt, Key: key}.Load()
}

// Traefik is Traefik's ACME store (acme.json): per resolver, its
// certificates with their domains, each chain and key base64-encoded
// PEM. The one whose main domain or alternative names hold the domain is
// taken.
type Traefik struct{ File, Domain string }

func (t Traefik) Name() string { return "traefik" }

func (t Traefik) Stamp() (string, error) { return stampOf(t.File) }

func (t Traefik) Load() ([]byte, error) {
	raw, err := os.ReadFile(t.File)
	if err != nil {
		return nil, err
	}
	var store map[string]struct {
		Certificates []struct {
			Domain struct {
				Main string   `json:"main"`
				SANs []string `json:"sans"`
			} `json:"domain"`
			// encoding/json reads base64 into []byte.
			Certificate []byte `json:"certificate"`
			Key         []byte `json:"key"`
		} `json:"Certificates"`
	}
	if err := json.Unmarshal(raw, &store); err != nil {
		return nil, fmt.Errorf("traefik: %s is not an ACME store: %w", t.File, err)
	}
	// Resolvers in name order, so the same file always gives the same one.
	names := make([]string, 0, len(store))
	for n := range store {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		for _, c := range store[n].Certificates {
			if strings.EqualFold(c.Domain.Main, t.Domain) || slices.ContainsFunc(c.Domain.SANs, func(s string) bool { return strings.EqualFold(s, t.Domain) }) {
				return append(append(c.Certificate, '\n'), c.Key...), nil
			}
		}
	}
	return nil, fmt.Errorf("traefik: no certificate for %s in %s", t.Domain, t.File)
}
