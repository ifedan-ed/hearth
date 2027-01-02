package office

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// discoveryTTL is how long a discovery document is trusted before it is
// read again (WOPI suggests twelve to twenty-four hours). It is also read
// again when the engine's addresses change, and (at most once a minute)
// when a request's proof does not verify: the engine may have new keys.
const discoveryTTL = 12 * time.Hour

// refetchEvery bounds the re-reads a failing proof may cause.
const refetchEvery = time.Minute

// discovered is the engine's discovery document as Hearth uses it.
type discovered struct {
	// actions maps an extension to its action names and their addresses
	// (urlsrc, still with the engine's internal host).
	actions map[string]map[string]string
	proof   proofKeys
	at      time.Time
	// public and internal are the engine's two addresses, to rewrite an
	// action from the internal host to the one browsers use.
	public, internal string
}

// proofKeys are the engine's current and previous request-signing keys;
// current is nil when the engine does not sign.
type proofKeys struct {
	current, old *rsa.PublicKey
}

// discoveryXML is the part of the document Hearth reads.
type discoveryXML struct {
	Zones []struct {
		Apps []struct {
			Name    string `xml:"name,attr"`
			Actions []struct {
				Name   string `xml:"name,attr"`
				Ext    string `xml:"ext,attr"`
				URLSrc string `xml:"urlsrc,attr"`
			} `xml:"action"`
		} `xml:"app"`
	} `xml:"net-zone"`
	ProofKey *struct {
		Modulus     string `xml:"modulus,attr"`
		Exponent    string `xml:"exponent,attr"`
		OldModulus  string `xml:"oldmodulus,attr"`
		OldExponent string `xml:"oldexponent,attr"`
	} `xml:"proof-key"`
}

// kept is the discovery read last, or nil.
func (s *Service) kept() *discovered {
	s.discMu.Lock()
	defer s.discMu.Unlock()
	return s.disc
}

// discovery is the engine's discovery, read now if not kept, too old, or
// read at other addresses than the settings have (another process may have
// saved them).
func (s *Service) discovery(ctx context.Context, set OfficeSettings) (*discovered, error) {
	if d := s.kept(); d != nil && s.now().Sub(d.at) < discoveryTTL &&
		d.public == set.HearthOffice.URL && d.internal == set.HearthOffice.InternalURL {
		return d, nil
	}
	return s.readDiscovery(ctx, set)
}

// refetch reads the engine's discovery again unless that was done within
// the last minute, and says whether it did.
func (s *Service) refetch(ctx context.Context, set OfficeSettings) (*discovered, bool) {
	if d := s.kept(); d != nil && s.now().Sub(d.at) < refetchEvery {
		return d, false
	}
	d, err := s.readDiscovery(ctx, set)
	return d, err == nil
}

// readDiscovery fetches and parses GET <internal>/hosting/discovery.
func (s *Service) readDiscovery(ctx context.Context, set OfficeSettings) (*discovered, error) {
	a := set.HearthOffice
	if a.URL == "" || a.InternalURL == "" {
		return nil, ErrNotSetUp
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.InternalURL+"/hosting/discovery", nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", a.InternalURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s/hosting/discovery answered HTTP %d", a.InternalURL, resp.StatusCode)
	}
	d, err := parseDiscovery(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	d.at, d.public, d.internal = s.now(), a.URL, a.InternalURL
	s.discMu.Lock()
	s.disc = d
	s.discMu.Unlock()
	return d, nil
}

// parseDiscovery reads a discovery document.
func parseDiscovery(r io.Reader) (*discovered, error) {
	var x discoveryXML
	if err := xml.NewDecoder(r).Decode(&x); err != nil {
		return nil, fmt.Errorf("discovery: %w", err)
	}
	d := &discovered{actions: map[string]map[string]string{}}
	for _, z := range x.Zones {
		for _, app := range z.Apps {
			for _, ac := range app.Actions {
				ext := strings.ToLower(ac.Ext)
				if ext == "" || ac.URLSrc == "" {
					continue
				}
				if d.actions[ext] == nil {
					d.actions[ext] = map[string]string{}
				}
				// The first app that names an action keeps it (a
				// discovery may list a format under two apps).
				if _, ok := d.actions[ext][ac.Name]; !ok {
					d.actions[ext][ac.Name] = ac.URLSrc
				}
			}
		}
	}
	if len(d.actions) == 0 {
		return nil, fmt.Errorf("discovery lists no actions")
	}
	if k := x.ProofKey; k != nil && k.Modulus != "" {
		var err error
		if d.proof.current, err = rsaKey(k.Modulus, k.Exponent); err != nil {
			return nil, fmt.Errorf("discovery proof key: %w", err)
		}
		if k.OldModulus != "" {
			if d.proof.old, err = rsaKey(k.OldModulus, k.OldExponent); err != nil {
				return nil, fmt.Errorf("discovery old proof key: %w", err)
			}
		}
	}
	return d, nil
}

// rsaKey builds a public key from base64 big-endian modulus and exponent,
// as discovery carries them.
func rsaKey(mod, exp string) (*rsa.PublicKey, error) {
	m, err := base64.StdEncoding.DecodeString(mod)
	if err != nil {
		return nil, err
	}
	e, err := base64.StdEncoding.DecodeString(exp)
	if err != nil {
		return nil, err
	}
	ev := new(big.Int).SetBytes(e)
	if len(m) < 128 || !ev.IsInt64() || ev.Int64() < 3 || ev.Int64() > 1<<31 {
		return nil, fmt.Errorf("not an RSA key")
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(m), E: int(ev.Int64())}, nil
}

// extensions are what the engine edits, and what it only shows.
func (d *discovered) extensions() (edit, view []string) {
	edit, view = []string{}, []string{}
	for ext, acts := range d.actions {
		if _, ok := acts["edit"]; ok {
			edit = append(edit, ext)
		} else if _, ok := acts["view"]; ok {
			view = append(view, ext)
		}
	}
	slices.Sort(edit)
	slices.Sort(view)
	return edit, view
}

// can says whether the engine has action for ext.
func (d *discovered) can(ext, action string) bool {
	_, ok := d.actions[ext][action]
	return ok
}

// actionURL is the address browsers open ext at with the first of the
// actions the engine has: the urlsrc with the engine's optional
// <placeholders> removed and its internal host replaced by the public
// address.
func (d *discovered) actionURL(ext string, actions ...string) (string, string, error) {
	for _, want := range actions {
		src, ok := d.actions[ext][want]
		if !ok {
			continue
		}
		u, err := url.Parse(stripPlaceholders(src))
		if err != nil {
			return "", "", err
		}
		pub, err := url.Parse(d.public)
		if err != nil {
			return "", "", err
		}
		in, _ := url.Parse(d.internal)
		// The engine builds urlsrc from the address it was asked at (its
		// internal one) or from its own setting; either way only the path
		// below the engine's root is kept.
		p := u.Path
		if in != nil && in.Path != "" && strings.HasPrefix(p, in.Path) {
			p = strings.TrimPrefix(p, in.Path)
		}
		u.Scheme, u.Host, u.Path = pub.Scheme, pub.Host, strings.TrimRight(pub.Path, "/")+p
		return u.String(), want, nil
	}
	return "", "", ErrFileType
}

// stripPlaceholders removes the <name=VALUE&> placeholders a host may
// fill in; Hearth fills none (the language and the rest go in the form).
func stripPlaceholders(s string) string {
	for {
		i := strings.IndexByte(s, '<')
		j := strings.IndexByte(s, '>')
		if i < 0 || j < i {
			return s
		}
		s = s[:i] + s[j+1:]
	}
}

// InUse is the address browsers load the engine from, for the weekly
// summary's checks (internal/digest); ok is false while Office is off or
// not set up, which is not a fault to report.
func (s *Service) InUse(ctx context.Context) (publicURL string, ok bool, err error) {
	set, err := s.current(ctx)
	if err != nil {
		return "", false, err
	}
	if set.ready() != nil {
		return "", false, nil
	}
	return set.HearthOffice.URL, true, nil
}

// Probe reads the engine's discovery now, never the kept copy, so an
// engine that stopped answering is seen at once. It answers ErrOff or
// ErrNotSetUp when there is nothing to reach.
func (s *Service) Probe(ctx context.Context) error {
	set, err := s.current(ctx)
	if err != nil {
		return err
	}
	if err := set.ready(); err != nil {
		return err
	}
	_, err = s.readDiscovery(ctx, set)
	return err
}
