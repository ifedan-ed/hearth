package password

import (
	"crypto/sha1"
	"crypto/subtle"
	"encoding/hex"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// verifyPHPHash checks pw against a hash in the versioned form PHP file
// servers store in oc_users.password (a version, "|", password_hash's
// output), or one of their two older unversioned forms:
//
//	"3|$argon2id$..."  PHP's password_hash(PASSWORD_ARGON2ID), today's form
//	"2|$argon2i$..."   PASSWORD_ARGON2I, older
//	"1|$2y$..."        PASSWORD_BCRYPT (bcrypt), older installs
//	60 characters       unversioned bcrypt of pw + config.php's passwordsalt
//	40 hex characters   unversioned sha1(pw), the oldest
//
// Only the forms above are accepted; anything else is ErrUnknownFormat, so a
// broken import shows up as an error and never as "wrong password".
func (h *Hasher) verifyPHPHash(pw, stored string) (bool, error) {
	if version, rest, found := strings.Cut(stored, "|"); found {
		switch {
		case version == "3" && strings.HasPrefix(rest, "$argon2id$"),
			version == "2" && strings.HasPrefix(rest, "$argon2i$"):
			ok, _, _, err := h.verifyPHC(pw, rest)
			return ok, err
		case version == "1" && isBcrypt(rest):
			return h.bcryptMatches([]byte(pw), rest)
		}
		return false, ErrUnknownFormat
	}
	switch {
	case len(stored) == 60 && isBcrypt(stored):
		return h.bcryptMatches([]byte(pw+h.legacySalt), stored)
	case len(stored) == 40 && isHex(stored):
		sum := sha1.Sum([]byte(pw))
		return subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(strings.ToLower(stored))) == 1, nil
	}
	return false, ErrUnknownFormat
}

// isBcrypt accepts the prefixes PHP writes ($2y$) and the others bcrypt
// libraries use; Go's bcrypt reads all three.
func isBcrypt(s string) bool {
	return strings.HasPrefix(s, "$2y$") || strings.HasPrefix(s, "$2a$") || strings.HasPrefix(s, "$2b$")
}

func (h *Hasher) bcryptMatches(pw []byte, hash string) (bool, error) {
	// bcrypt reads at most 72 bytes; PHP silently drops the rest, Go refuses
	// longer input, so cut it as PHP did when the hash was made.
	if len(pw) > 72 {
		pw = pw[:72]
	}
	h.acquire()
	err := bcrypt.CompareHashAndPassword([]byte(hash), pw)
	h.release()
	switch err {
	case nil:
		return true, nil
	case bcrypt.ErrMismatchedHashAndPassword:
		return false, nil
	}
	return false, ErrUnknownFormat
}

func isHex(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil
}
