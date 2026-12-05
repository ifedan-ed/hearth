// Package signer is Hearth's profile signer (cmd/hearth-signer): a small
// service of its own, in its own container, that holds the signing key so
// Hearth never does. Hearth sends it the Contacts and Calendar
// configuration profile it made for the native apps (internal/
// mobileconfig) over an internal network with a shared secret; the signer
// checks that it is exactly such a profile for this server (CheckProfile:
// CardDAV and CalDAV accounts on this server, Exchange mail accounts on
// Hearth Mail, and nothing else) and answers it signed as
// CMS signed-data, which iOS and macOS show as "Verified" with the
// certificate's name. A compromised Hearth can therefore neither take the
// key nor have anything but a contacts or calendar profile for its own
// domain signed (docs/decisions.md, "Signing the contacts and calendars
// profile").
//
// Two certificates can sign, the admin choosing (api.ModeName): the
// server's own TLS certificate for its domain, read from the reverse
// proxy's storage (Source) and read again when it is renewed; or one an
// admin uploaded (a code-signing certificate, say), kept only in the
// signer's state folder. With neither usable, nothing is signed and
// Hearth serves the profile unsigned, as the admins see in Administration.
// A profile the signer refuses is never served unsigned: Hearth fails
// that download (httpapi signProfile).
package signer

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/digitorus/pkcs7"

	"hearth/internal/signer/api"
)

// Config is what the signer is started with (cmd/hearth-signer reads it
// from the environment).
type Config struct {
	// Domain is Hearth's host name: the domain certificate must name it,
	// and every profile's contacts and calendar accounts must point at it.
	Domain string
	// MailHost is Hearth Mail's host name (SIGNER_MAIL_HOST): a profile's
	// mail accounts must point at it. Empty: a profile with a mail account
	// is refused (Hearth then fails that download; it never serves it
	// unsigned).
	MailHost string
	// Source is where the domain's certificate is read; nil: there is
	// none (the domain mode then signs nothing).
	Source Source
	// StateDir keeps the admin's mode and the uploaded certificate.
	StateDir string
	// Roots are the trusted roots (nil: the system's).
	Roots *x509.CertPool
	// Now is the clock (nil: time.Now).
	Now func() time.Time
	// Log takes the audit lines (nil: slog.Default()).
	Log *slog.Logger
}

// The files in StateDir.
const (
	modeFile     = "mode"
	uploadedFile = "uploaded.pem"
)

// ErrUnsigned is Sign's answer when nothing signs now.
var ErrUnsigned = errors.New("nothing signs now")

// Signer holds the two certificates and the mode. It is safe for
// concurrent use.
type Signer struct {
	cfg Config

	mu sync.RWMutex
	// The domain certificate as last read (nil when it never could be),
	// the stamp it was read at, and why the last read failed ("" when it
	// did not).
	domain      *Identity
	domainStamp string
	readProblem string
	uploaded    *Identity
	mode        api.ModeName
}

// New reads the state folder and the domain's certificate.
func New(cfg Config) (*Signer, error) {
	if cfg.Domain == "" || cfg.StateDir == "" {
		return nil, errors.New("signer: domain and state folder are required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	s := &Signer{cfg: cfg, mode: api.ModeDomain}
	if b, err := os.ReadFile(filepath.Join(cfg.StateDir, modeFile)); err == nil {
		m := api.ModeName(strings.TrimSpace(string(b)))
		if !m.Valid() {
			return nil, fmt.Errorf("signer: %s holds %q", modeFile, m)
		}
		s.mode = m
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if b, err := os.ReadFile(filepath.Join(cfg.StateDir, uploadedFile)); err == nil {
		id, err := identityFromPEM(b)
		if err != nil {
			return nil, fmt.Errorf("signer: %s: %w", uploadedFile, err)
		}
		s.uploaded = id
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	s.Refresh()
	return s, nil
}

// Refresh reads the domain's certificate again if its files changed (or
// were never read). A read that fails keeps the certificate read before
// while it is within its dates (a renewal caught between writing the
// chain and the key, say) and tries again on the next call. The server
// calls it on a timer; it costs a stat or two when nothing changed.
func (s *Signer) Refresh() {
	src := s.cfg.Source
	if src == nil {
		return
	}
	stamp, err := src.Stamp()
	s.mu.RLock()
	same := err == nil && stamp == s.domainStamp
	s.mu.RUnlock()
	if same {
		return
	}
	var id *Identity
	if err == nil {
		var b []byte
		if b, err = src.Load(); err == nil {
			id, err = identityFromPEM(b)
		}
	}
	now := s.cfg.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		problem := "cannot be read: " + err.Error()
		if s.domain != nil && withinDates(s.domain.Leaf, now) != nil {
			s.domain = nil
		}
		if problem != s.readProblem {
			s.cfg.Log.Warn("domain certificate", "source", src.Name(), "problem", problem, "kept_previous", s.domain != nil)
		}
		s.readProblem, s.domainStamp = problem, ""
		return
	}
	s.domain, s.domainStamp, s.readProblem = id, stamp, ""
	trust := ""
	if verr := verify(id, s.cfg.Roots, s.cfg.Domain, now); verr != nil {
		trust = verr.Error()
	}
	s.cfg.Log.Info("domain certificate read", "source", src.Name(), "fingerprint", id.Fingerprint(),
		"not_after", id.Leaf.NotAfter.UTC().Format(time.RFC3339), "usable", trust == "", "problem", trust)
}

// domainProblem is why the domain certificate cannot sign now ("" when it
// can): never read, or not trusted for the domain at this moment (it may
// have expired since it was read). Called with mu held.
func (s *Signer) domainProblem(now time.Time) string {
	switch {
	case s.cfg.Source == nil:
		return "no certificate source is set up"
	case s.domain == nil:
		return s.readProblem
	}
	if err := verify(s.domain, s.cfg.Roots, s.cfg.Domain, now); err != nil {
		return "not trusted for " + s.cfg.Domain + ": " + err.Error()
	}
	return ""
}

// active is the identity the next profile is signed with, and its mode;
// nil when nothing signs. Called with mu held.
func (s *Signer) active() (*Identity, api.ModeName) {
	now := s.cfg.Now()
	switch s.mode {
	case api.ModeDomain:
		if s.domain != nil && s.domainProblem(now) == "" {
			return s.domain, api.ModeDomain
		}
	case api.ModeUploaded:
		if s.uploaded != nil && withinDates(s.uploaded.Leaf, now) == nil {
			return s.uploaded, api.ModeUploaded
		}
	}
	return nil, ""
}

// Status says what the signer has.
func (s *Signer) Status() api.Status {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := s.cfg.Now()
	st := api.Status{Mode: s.mode}
	_, st.Active = s.active()
	if s.domain != nil {
		st.Domain = describe(s.domain, s.cfg.Roots, now)
	}
	st.Domain.Problem = s.domainProblem(now)
	st.Domain.Usable = s.domain != nil && st.Domain.Problem == ""
	if s.uploaded != nil {
		st.Uploaded = describe(s.uploaded, s.cfg.Roots, now)
		if err := withinDates(s.uploaded.Leaf, now); err != nil {
			st.Uploaded.Problem = err.Error()
		}
		st.Uploaded.Usable = st.Uploaded.Problem == ""
	}
	return st
}

// SetMode stores the admin's choice. Uploaded needs an uploaded
// certificate first.
func (s *Signer) SetMode(m api.ModeName) error {
	if !m.Valid() {
		return fmt.Errorf("%q is not a mode", m)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if m == api.ModeUploaded && s.uploaded == nil {
		return errors.New("no certificate has been uploaded")
	}
	if err := writeState(s.cfg.StateDir, modeFile, []byte(string(m)+"\n")); err != nil {
		return err
	}
	s.mode = m
	s.cfg.Log.Info("mode set", "mode", string(m))
	return nil
}

// errUpload marks an upload's own fault (as against the signer's).
type errUpload struct{ error }

// Upload keeps an uploaded certificate and key (PKCS #12 or PEM) in place
// of any before, and makes it the mode: an admin uploads one to sign with
// it. It must be within its dates and its key must belong to it.
func (s *Signer) Upload(file []byte, password string) error {
	var id *Identity
	var err error
	if strings.Contains(string(file[:min(len(file), 1024)]), "-----BEGIN") {
		id, err = identityFromPEM(file)
	} else {
		id, err = identityFromPKCS12(file, password)
	}
	if err != nil {
		return errUpload{err}
	}
	if err := withinDates(id.Leaf, s.cfg.Now()); err != nil {
		return errUpload{fmt.Errorf("the certificate is %w", err)}
	}
	if id.Leaf.KeyUsage != 0 && id.Leaf.KeyUsage&x509.KeyUsageDigitalSignature == 0 {
		return errUpload{errors.New("the certificate may not make signatures (no digital signature key usage)")}
	}
	b, err := marshalPEM(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := writeState(s.cfg.StateDir, uploadedFile, b); err != nil {
		return err
	}
	if err := writeState(s.cfg.StateDir, modeFile, []byte(string(api.ModeUploaded)+"\n")); err != nil {
		return err
	}
	s.uploaded, s.mode = id, api.ModeUploaded
	s.cfg.Log.Info("certificate uploaded", "fingerprint", id.Fingerprint(), "subject", id.Leaf.Subject.String(),
		"not_after", id.Leaf.NotAfter.UTC().Format(time.RFC3339))
	return nil
}

// RemoveUploaded forgets the uploaded certificate; if it was the mode,
// the mode goes back to the domain's certificate.
func (s *Signer) RemoveUploaded() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(filepath.Join(s.cfg.StateDir, uploadedFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if s.mode == api.ModeUploaded {
		if err := writeState(s.cfg.StateDir, modeFile, []byte(string(api.ModeDomain)+"\n")); err != nil {
			return err
		}
		s.mode = api.ModeDomain
	}
	s.uploaded = nil
	s.cfg.Log.Info("uploaded certificate removed")
	return nil
}

// Sign checks profile (CheckProfile) and signs it with the active
// certificate: CMS signed-data, SHA-256, the profile inside (not
// detached), the chain included so the device can build the path to its
// root. Each signing and each refusal is one audit line naming the
// profile's SHA-256 and payload types, never its contents.
func (s *Signer) Sign(profile []byte) ([]byte, error) {
	sum := sha256.Sum256(profile)
	digest := hex.EncodeToString(sum[:])
	p, err := CheckProfile(profile, Hosts{Domain: s.cfg.Domain, Mail: s.cfg.MailHost})
	if err != nil {
		s.cfg.Log.Warn("signing refused", "profile_sha256", digest, "bytes", len(profile), "reason", err.Error())
		return nil, err
	}
	s.mu.RLock()
	id, mode := s.active()
	s.mu.RUnlock()
	if id == nil {
		s.cfg.Log.Info("not signed", "profile_sha256", digest, "reason", "no usable certificate in this mode")
		return nil, ErrUnsigned
	}
	sd, err := pkcs7.NewSignedData(profile)
	if err != nil {
		return nil, err
	}
	sd.SetDigestAlgorithm(pkcs7.OIDDigestAlgorithmSHA256)
	if err := sd.AddSignerChain(id.Leaf, id.Key, id.Parents, pkcs7.SignerInfoConfig{}); err != nil {
		return nil, err
	}
	out, err := sd.Finish()
	if err != nil {
		return nil, err
	}
	s.cfg.Log.Info("signed", "profile_sha256", digest, "bytes", len(profile), "payloads", strings.Join(p.Payloads, ","),
		"certificate", string(mode), "fingerprint", id.Fingerprint())
	return out, nil
}

// writeState replaces one state file atomically (a new file renamed over
// the old), readable by the signer alone.
func writeState(dir, name string, b []byte) error {
	f, err := os.CreateTemp(dir, "."+name+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, name))
}
