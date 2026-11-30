package appreleases

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"net/url"
	"strings"
	"time"
)

// iOS installs an ad hoc build from an itms-services link: the system's
// installer, not the browser, fetches the manifest.plist the link names
// and then the IPA that manifest names, without the browser's cookies. So
// those two addresses carry a short-lived token instead of a session: an
// HMAC under a key derived from the master key, over the expiry and the
// release's SHA-256. A token opens exactly one build for TokenTTL, and a
// build replaced under the same path no longer matches it.

// TokenTTL is how long an install link works: long enough for a person
// to confirm the system's prompt and download a large IPA on a slow line.
const TokenTTL = 15 * time.Minute

// The token's bytes: 8 of expiry (Unix seconds, big-endian), 32 of the
// release's SHA-256, 32 of HMAC-SHA-256 over the first 40.
const (
	tokenBody = 8 + 32
	tokenLen  = tokenBody + 32
)

// ErrToken is an install token that is malformed, tampered with or
// expired; the routes answer 404 for it, as for an unknown one.
var ErrToken = errors.New("appreleases: bad install token")

// Tokens mints and checks install tokens.
type Tokens struct {
	key []byte
	now func() time.Time
}

// NewTokens derives the install tokens' key from the instance's master
// key, so no new secret is kept and no other use of the master key can
// produce one.
func NewTokens(master []byte) (*Tokens, error) {
	if len(master) == 0 {
		return nil, errors.New("appreleases: no master key")
	}
	key, err := hkdf.Key(sha256.New, master, nil, "hearth app install token", 32)
	if err != nil {
		return nil, err
	}
	return &Tokens{key: key, now: time.Now}, nil
}

// Mint is a token for the release, good for TokenTTL from now.
func (t *Tokens) Mint(r Release) (string, error) {
	sum, err := hex.DecodeString(r.SHA256)
	if err != nil || len(sum) != 32 {
		return "", errors.New("appreleases: release has no SHA-256")
	}
	b := make([]byte, tokenBody, tokenLen)
	binary.BigEndian.PutUint64(b, uint64(t.now().Add(TokenTTL).Unix()))
	copy(b[8:], sum)
	b = append(b, t.mac(b)...)
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Check is the SHA-256 a good, unexpired token is bound to.
func (t *Tokens) Check(token string) ([]byte, error) {
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(b) != tokenLen {
		return nil, ErrToken
	}
	if !hmac.Equal(b[tokenBody:], t.mac(b[:tokenBody])) {
		return nil, ErrToken
	}
	if exp := int64(binary.BigEndian.Uint64(b)); t.now().Unix() >= exp {
		return nil, ErrToken
	}
	return b[8:tokenBody], nil
}

func (t *Tokens) mac(body []byte) []byte {
	m := hmac.New(sha256.New, t.key)
	m.Write(body)
	return m.Sum(nil)
}

// InstallLink is the itms-services link that makes iOS install the build
// whose manifest is at manifestURL (an https address: iOS refuses any
// other).
func InstallLink(manifestURL string) (string, error) {
	if !strings.HasPrefix(manifestURL, "https://") {
		return "", errors.New("appreleases: an install manifest must be on https")
	}
	// The manifest's address goes in as one query value; iOS reads it
	// percent-decoded, so it is escaped as a query component.
	return "itms-services://?action=download-manifest&url=" + url.QueryEscape(manifestURL), nil
}

// Plist is the install manifest iOS's installer reads: one item, the IPA
// at ipaURL, with the release's bundle identifier and version. Every value
// is XML-escaped.
func Plist(r Release, ipaURL, title string) []byte {
	esc := func(s string) string {
		var b strings.Builder
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>items</key>
  <array>
    <dict>
      <key>assets</key>
      <array>
        <dict>
          <key>kind</key>
          <string>software-package</string>
          <key>url</key>
          <string>`)
	b.WriteString(esc(ipaURL))
	b.WriteString(`</string>
        </dict>
      </array>
      <key>metadata</key>
      <dict>
        <key>bundle-identifier</key>
        <string>`)
	b.WriteString(esc(r.BundleID))
	b.WriteString(`</string>
        <key>bundle-version</key>
        <string>`)
	b.WriteString(esc(r.Version))
	b.WriteString(`</string>
        <key>kind</key>
        <string>software</string>
        <key>title</key>
        <string>`)
	b.WriteString(esc(title))
	b.WriteString(`</string>
      </dict>
    </dict>
  </array>
</dict>
</plist>
`)
	return []byte(b.String())
}
