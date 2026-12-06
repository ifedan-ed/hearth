// Package password hashes and checks account passwords.
//
// Hearth's own hashes are argon2id in the PHC string form PHP, libsodium and
// most other software write ("$argon2id$v=19$m=...,t=...,p=...$salt$hash"),
// so a hash is portable and self-describing: the parameters travel with it,
// and raising them later only means new hashes use the new ones while old
// ones still verify (and report that they want rehashing).
//
// Verify also accepts the versioned PHP password_hash formats (phphash.go),
// so accounts imported from a PHP server (phase 10) keep their passwords; the first
// successful sign-in replaces such a hash with Hearth's own.
package password

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Params are argon2id's cost settings. The defaults follow RFC 9106's
// second recommended option (64 MiB, 3 passes) with 2 lanes: about 60 ms on
// one core of this server, which bounds both a guessing attacker and the
// memory a burst of sign-ins can take (Hasher limits how many run at once).
type Params struct {
	MemoryKiB uint32
	Time      uint32
	Threads   uint8
	SaltLen   int
	KeyLen    int
}

// DefaultParams is what new hashes use.
var DefaultParams = Params{MemoryKiB: 64 * 1024, Time: 3, Threads: 2, SaltLen: 16, KeyLen: 32}

// ErrUnknownFormat means a stored hash is in no format this package reads.
// It is a data problem (a broken import), never a wrong password.
var ErrUnknownFormat = errors.New("password: unknown hash format")

// Hasher hashes and verifies with fixed parameters, and lets at most a few
// argon2 computations run at once: each takes MemoryKiB of memory, and a
// burst of sign-ins (or someone hammering the sign-in form) must not take
// the server's memory with it. Excess callers wait their turn.
type Hasher struct {
	params Params
	slots  chan struct{}
	// legacySalt is the PHP server's "passwordsalt" (config.php), needed only for
	// its oldest unversioned bcrypt hashes; empty when there is none.
	legacySalt string
}

// NewHasher makes a Hasher allowing `concurrent` hashes at once.
func NewHasher(p Params, concurrent int, legacySalt string) *Hasher {
	if concurrent < 1 {
		concurrent = 1
	}
	return &Hasher{params: p, slots: make(chan struct{}, concurrent), legacySalt: legacySalt}
}

func (h *Hasher) acquire() { h.slots <- struct{}{} }
func (h *Hasher) release() { <-h.slots }

// Hash returns a new argon2id PHC string for pw.
func (h *Hasher) Hash(pw string) (string, error) {
	salt := make([]byte, h.params.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	h.acquire()
	key := argon2.IDKey([]byte(pw), salt, h.params.Time, h.params.MemoryKiB, h.params.Threads, uint32(h.params.KeyLen))
	h.release()
	return encodePHC("argon2id", h.params, salt, key), nil
}

// None is the stored hash of an account without a password of its own:
// one made at its first sign-in through the organisation's identity
// provider (internal/sso). No password matches it, and no hash function
// can produce it.
const None = "!none"

// Verify reports whether pw matches stored, and whether stored should be
// replaced by a fresh Hash(pw) (a legacy format, or weaker parameters than
// today's). A malformed stored hash is an error, not a mismatch; None
// matches nothing (callers that must not reveal it check against a dummy
// hash instead, so the time is the same).
func (h *Hasher) Verify(pw, stored string) (ok, rehash bool, err error) {
	if stored == None {
		return false, false, nil
	}
	if strings.HasPrefix(stored, "$argon2") {
		ok, p, variant, err := h.verifyPHC(pw, stored)
		if err != nil || !ok {
			return false, false, err
		}
		return true, variant != "argon2id" || p.weakerThan(h.params), nil
	}
	ok, err = h.verifyPHPHash(pw, stored)
	return ok, ok, err
}

// IsArgon2id says whether stored is a well-formed argon2id PHC string that
// Verify reads, with parameters inside the bounds it accepts. A hash taken
// from elsewhere (a mail password imported from the mail server) is
// checked with it before it is stored, so a malformed one is refused at
// the import, never found at someone's sign-in.
func IsArgon2id(stored string) bool {
	variant, _, _, _, err := decodePHC(stored)
	return err == nil && variant == "argon2id"
}

// verifyPHC checks pw against an argon2i or argon2id PHC string.
func (h *Hasher) verifyPHC(pw, stored string) (bool, Params, string, error) {
	variant, p, salt, key, err := decodePHC(stored)
	if err != nil {
		return false, Params{}, "", err
	}
	h.acquire()
	var got []byte
	if variant == "argon2id" {
		got = argon2.IDKey([]byte(pw), salt, p.Time, p.MemoryKiB, p.Threads, uint32(len(key)))
	} else {
		got = argon2.Key([]byte(pw), salt, p.Time, p.MemoryKiB, p.Threads, uint32(len(key)))
	}
	h.release()
	return subtle.ConstantTimeCompare(got, key) == 1, p, variant, nil
}

func (p Params) weakerThan(q Params) bool {
	return p.MemoryKiB < q.MemoryKiB || p.Time < q.Time || p.KeyLen < q.KeyLen
}

// PHC strings use standard base64 without padding.
var b64 = base64.RawStdEncoding

func encodePHC(variant string, p Params, salt, key []byte) string {
	return fmt.Sprintf("$%s$v=19$m=%d,t=%d,p=%d$%s$%s", variant, p.MemoryKiB, p.Time, p.Threads, b64.EncodeToString(salt), b64.EncodeToString(key))
}

// maxMemoryKiB caps the memory a stored hash may ask for (1 GiB): a hash
// comes from the database, but an imported one should not be able to make
// one sign-in allocate unbounded memory.
const maxMemoryKiB = 1 << 20

func decodePHC(s string) (variant string, p Params, salt, key []byte, err error) {
	parts := strings.Split(s, "$")
	// "", variant, "v=19", "m=..,t=..,p=..", salt, hash
	if len(parts) != 6 || parts[0] != "" {
		return "", p, nil, nil, ErrUnknownFormat
	}
	variant = parts[1]
	if variant != "argon2id" && variant != "argon2i" {
		return "", p, nil, nil, ErrUnknownFormat
	}
	if parts[2] != "v=19" {
		return "", p, nil, nil, fmt.Errorf("%w: argon2 version %q", ErrUnknownFormat, parts[2])
	}
	for _, kv := range strings.Split(parts[3], ",") {
		k, v, found := strings.Cut(kv, "=")
		n, convErr := strconv.ParseUint(v, 10, 32)
		if !found || convErr != nil {
			return "", p, nil, nil, ErrUnknownFormat
		}
		switch k {
		case "m":
			p.MemoryKiB = uint32(n)
		case "t":
			p.Time = uint32(n)
		case "p":
			if n > 255 {
				return "", p, nil, nil, ErrUnknownFormat
			}
			p.Threads = uint8(n)
		default:
			return "", p, nil, nil, ErrUnknownFormat
		}
	}
	if p.MemoryKiB == 0 || p.MemoryKiB > maxMemoryKiB || p.Time == 0 || p.Threads == 0 {
		return "", p, nil, nil, ErrUnknownFormat
	}
	if salt, err = b64.DecodeString(parts[4]); err != nil {
		return "", p, nil, nil, ErrUnknownFormat
	}
	if key, err = b64.DecodeString(parts[5]); err != nil || len(key) < 16 {
		return "", p, nil, nil, ErrUnknownFormat
	}
	p.SaltLen, p.KeyLen = len(salt), len(key)
	return variant, p, salt, key, nil
}
