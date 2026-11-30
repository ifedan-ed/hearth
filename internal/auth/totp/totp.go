// Package totp is time-based one-time passwords (RFC 6238) as every
// authenticator app makes them: HMAC-SHA1, six digits, a 30-second step.
// Small enough to own, so there is no dependency to keep up with.
//
// Replays are the caller's to stop: Check returns the time step a code
// belongs to, and the caller accepts it only if that step is newer than the
// last one it accepted (users.totp_last_step, set in one statement).
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	period = 30
	digits = 6
	// skew is how many steps either side of now are accepted: a phone's
	// clock a little off, or a code typed just as it changed.
	skew = 1
)

// b32 is how secrets are shown to people and apps: RFC 4648 base32 without
// padding, as in otpauth:// links.
var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewSecret returns 20 random bytes, the size RFC 4226 recommends.
func NewSecret() ([]byte, error) {
	s := make([]byte, 20)
	_, err := rand.Read(s)
	return s, err
}

// Encode is the secret as people type it into an app.
func Encode(secret []byte) string { return b32.EncodeToString(secret) }

// URI is the otpauth:// link a QR code carries.
func URI(secret []byte, issuer, account string) string {
	label := url.PathEscape(issuer + ":" + account)
	q := url.Values{"secret": {Encode(secret)}, "issuer": {issuer}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {"30"}}
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// Code is the code for one time step.
func Code(secret []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	n := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", n%1000000)
}

// Step is the time step of t.
func Step(t time.Time) int64 { return t.Unix() / period }

// Check reports whether code is right for a step near now, and which step.
// Spaces in the code are ignored, as apps show it as "123 456".
func Check(secret []byte, code string, now time.Time) (int64, bool) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != digits {
		return 0, false
	}
	cur := Step(now)
	for d := int64(-skew); d <= skew; d++ {
		if subtle.ConstantTimeCompare([]byte(Code(secret, cur+d)), []byte(code)) == 1 {
			return cur + d, true
		}
	}
	return 0, false
}
