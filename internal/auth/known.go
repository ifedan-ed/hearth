package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
)

// Known devices (internal/auth/tries): a browser or phone that signed in
// to an account before gets a count of wrong tries of its own, so a
// stranger guessing at the account never shuts its owner out there.
//
// After every full sign-in the device is handed a token (a long-lived
// cookie for a browser, Boot.Known for the phone app, which sends it back
// in X-Hearth-Known): "1.<account id>.<device id>.<signature>", the
// signature an HMAC-SHA256 under a key derived from the master key. It
// proves nothing but "this device signed in to this account once": it is
// no credential, opens nothing, and only picks which count a try spends.
// A token for another account counts as no token (a stranger), so one
// stolen from someone else's browser is no use either; a forged one fails
// the signature. A device keeps its id across sign-ins, so its count
// stays its own.

// knownVersion starts every token, so the format can change later.
const knownVersion = "1"

// knownPayload is the signed part of a token.
func knownPayload(userID int64, device string) string {
	return knownVersion + "." + strconv.FormatInt(userID, 10) + "." + device
}

func (s *Service) knownSignature(payload string) string {
	m := hmac.New(sha256.New, s.knownKey)
	m.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// knownDevice is the device id a token names when it is genuine and was
// given for this account; "" otherwise (the try is a stranger's).
func (s *Service) knownDevice(token string, userID int64) string {
	if token == "" || len(token) > 200 {
		return ""
	}
	i := strings.LastIndexByte(token, '.')
	if i < 0 {
		return ""
	}
	payload, sig := token[:i], token[i+1:]
	if !hmac.Equal([]byte(sig), []byte(s.knownSignature(payload))) {
		return ""
	}
	parts := strings.Split(payload, ".")
	if len(parts) != 3 || parts[0] != knownVersion || parts[1] != strconv.FormatInt(userID, 10) || parts[2] == "" {
		return ""
	}
	return parts[2]
}

// knownToken is the token a device gets after signing in to an account:
// its own id again when it brought a genuine token for that account, a new
// one otherwise.
func (s *Service) knownToken(c Client, userID int64) string {
	device := s.knownDevice(c.Known, userID)
	if device == "" {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		device = hex.EncodeToString(b)
	}
	p := knownPayload(userID, device)
	return p + "." + s.knownSignature(p)
}
