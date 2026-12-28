package ocm

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// HTTP Message Signatures (RFC 9421) as Open Cloud Mesh uses them: the
// signature is the one with tag="ocm", it covers at least the method, the
// whole address, the body's digest (RFC 9530) and its length, it carries
// the time it was made and the name of the key, and that key's own "alg"
// decides the algorithm.

// covered is what every signature must cover, and what Hearth's do.
var covered = []string{"@method", "@target-uri", "content-digest", "content-length"}

const (
	// maxAge and maxAhead bound the time a signature says it was made. The
	// same both ways: two servers whose clocks differ hear each other or
	// neither does.
	maxAge   = 5 * time.Minute
	maxAhead = 5 * time.Minute
)

// JWK is a public key as servers publish them (RFC 7517).
type JWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Use string `json:"use,omitempty"`
	X   string `json:"x"`
	Y   string `json:"y,omitempty"`
}

// JWKSet is a server's keys.
type JWKSet struct {
	Keys []JWK `json:"keys"`
}

// Keys is this server's own, served at its jwksUri.
func (s *Service) Keys() JWKSet {
	return JWKSet{Keys: []JWK{{Kty: "OKP", Crv: "Ed25519", Alg: "Ed25519", Kid: s.kid, Use: "sig",
		X: base64.RawURLEncoding.EncodeToString(s.key.Public().(ed25519.PublicKey))}}}
}

// verify checks a signature with the key. Hearth signs with Ed25519, as
// the specification recommends; other servers also use ES256.
func (k JWK) verify(alg, base string, sig []byte) error {
	x, errX := base64.RawURLEncoding.DecodeString(k.X)
	y, errY := base64.RawURLEncoding.DecodeString(k.Y)
	if errX != nil || errY != nil {
		return errors.New("the key is unreadable")
	}
	var named string // the algorithm as a signature may name it
	var good bool
	switch {
	case (k.Alg == "Ed25519" || k.Alg == "EdDSA") && k.Kty == "OKP" && k.Crv == "Ed25519" && len(x) == ed25519.PublicKeySize:
		named, good = "ed25519", ed25519.Verify(x, []byte(base), sig)
	case k.Alg == "ES256" && k.Kty == "EC" && k.Crv == "P-256" && len(sig) == 64:
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), slices.Concat([]byte{4}, x, y))
		if err != nil {
			return err
		}
		sum := sha256.Sum256([]byte(base))
		named, good = "ecdsa-p256-sha256", ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
	default:
		return fmt.Errorf("a key of an unknown kind: %q", k.Alg)
	}
	if alg != "" && alg != named {
		return errors.New("the signature names another algorithm than its key")
	}
	if !good {
		return errors.New("the signature does not match")
	}
	return nil
}

// sign adds this server's signature to a request with that body.
func (s *Service) sign(req *http.Request, body []byte, now time.Time) {
	sum := sha256.Sum256(body)
	req.Header.Set("Content-Digest", "sha-256=:"+b64(sum[:])+":")
	sig := signature{components: covered, params: fmt.Sprintf(`("%s");created=%d;keyid="%s";tag="ocm"`, strings.Join(covered, `" "`), now.Unix(), s.kid)}
	base, _ := sig.base(Request{Method: req.Method, Header: req.Header, Body: body}, req.URL.String())
	req.Header.Set("Signature-Input", "ocm="+sig.params)
	req.Header.Set("Signature", "ocm=:"+b64(ed25519.Sign(s.key, []byte(base)))+":")
}

// Request is a request another server made, as its signature covers it.
// The zero Request is one that is not signed.
type Request struct {
	Method string
	Target string // the path and the query, as asked for
	Header http.Header
	Body   []byte
}

// Read reads a request's body, at most limit bytes of JSON, into into.
func Read(r *http.Request, limit int64, into any) (Request, error) {
	q, err := ReadBytes(r, limit)
	if err != nil {
		return Request{}, err
	}
	return q, json.Unmarshal(q.Body, into)
}

// ReadBytes is Read for a body that is not JSON.
func ReadBytes(r *http.Request, limit int64) (Request, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, limit))
	return Request{Method: r.Method, Target: r.URL.RequestURI(), Header: r.Header, Body: body}, err
}

// signature is the one of a request that is Open Cloud Mesh's.
type signature struct {
	components []string
	params     string // the covered components and the parameters, as sent
	keyID, alg string
	created    int64
	expires    int64
	value      []byte
}

// signature finds it; nil when the request is not signed.
func (q Request) signature() (*signature, error) {
	var sig *signature
	var label string
	for _, m := range split(strings.Join(q.Header.Values("Signature-Input"), ","), ',') {
		name, value, _ := strings.Cut(m, "=")
		parts := split(value, ';')
		params := map[string]string{}
		for _, p := range parts[1:] {
			k, v, _ := strings.Cut(p, "=")
			params[k] = strings.ReplaceAll(strings.ReplaceAll(strings.Trim(v, `"`), `\"`, `"`), `\\`, `\`)
		}
		if params["tag"] != "ocm" {
			continue
		}
		if sig != nil {
			return nil, errors.New("more than one signature")
		}
		label, sig = name, &signature{params: value, keyID: params["keyid"], alg: params["alg"]}
		inner, ok := strings.CutPrefix(parts[0], "(")
		if inner, ok = strings.CutSuffix(inner, ")"); !ok {
			return nil, errors.New("the signature covers nothing")
		}
		for _, c := range strings.Fields(inner) {
			sig.components = append(sig.components, strings.Trim(c, `"`))
		}
		var err error
		if sig.created, err = strconv.ParseInt(params["created"], 10, 64); err != nil {
			return nil, errors.New("the signature does not say when it was made")
		}
		if e := params["expires"]; e != "" {
			if sig.expires, err = strconv.ParseInt(e, 10, 64); err != nil {
				return nil, errors.New("the signature's end is unreadable")
			}
		}
	}
	if sig == nil {
		return nil, nil
	}
	for _, m := range split(strings.Join(q.Header.Values("Signature"), ","), ',') {
		name, value, _ := strings.Cut(m, "=")
		if name != label {
			continue
		}
		if sig.value != nil {
			return nil, errors.New("the signature is there twice")
		}
		var err error
		if sig.value, err = base64.StdEncoding.DecodeString(strings.Trim(value, ":")); err != nil {
			return nil, err
		}
	}
	return sig, nil
}

// check is what a signature must hold to whatever its key: what it
// covers, when it was made, and that the digest is the body's.
func (g *signature) check(q Request, now time.Time) error {
	for _, c := range covered {
		if !slices.Contains(g.components, c) {
			return fmt.Errorf("the signature does not cover %s", c)
		}
	}
	made := time.Unix(g.created, 0)
	if now.Sub(made) > maxAge || made.Sub(now) > maxAhead || g.expires != 0 && now.Unix() > g.expires {
		return errors.New("the signature is too old, or from the future")
	}
	known := false
	for _, d := range split(strings.Join(q.Header.Values("Content-Digest"), ","), ',') {
		alg, value, _ := strings.Cut(d, "=")
		var sum []byte
		switch alg {
		case "sha-256":
			s := sha256.Sum256(q.Body)
			sum = s[:]
		case "sha-512":
			s := sha512.Sum512(q.Body)
			sum = s[:]
		default:
			continue
		}
		if value != ":"+b64(sum)+":" {
			return errors.New("the digest is not the body's")
		}
		known = true
	}
	if !known {
		return errors.New("no digest of the body")
	}
	return nil
}

// base is the text that is signed (RFC 9421, section 2.5).
func (g *signature) base(q Request, target string) (string, error) {
	var b strings.Builder
	for i, c := range g.components {
		if slices.Contains(g.components[:i], c) {
			return "", fmt.Errorf("%s is covered twice", c)
		}
		var value string
		switch {
		case c == "@method":
			value = q.Method
		case c == "@target-uri":
			value = target
		case c == "content-length":
			// Of the body as it arrived, whatever a proxy did to the header.
			value = strconv.Itoa(len(q.Body))
		case strings.HasPrefix(c, "@") || len(q.Header.Values(c)) == 0:
			return "", fmt.Errorf("%q is covered but not there", c)
		default:
			lines := slices.Clone(q.Header.Values(c))
			for j := range lines {
				lines[j] = strings.TrimSpace(lines[j])
			}
			value = strings.Join(lines, ", ")
		}
		fmt.Fprintf(&b, "\"%s\": %s\n", c, value)
	}
	return b.String() + `"@signature-params": ` + g.params, nil
}

// split cuts a structured field (RFC 8941) at sep, leaving alone what
// stands in quotes or brackets; the parts come trimmed.
func split(s string, sep byte) []string {
	var out []string
	start, depth, quoted := 0, 0, false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case quoted && c == '\\':
			i++
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == sep && depth == 0:
			out = append(out, strings.TrimSpace(s[start:i]))
			start = i + 1
		}
	}
	return append(out, strings.TrimSpace(s[start:]))
}
