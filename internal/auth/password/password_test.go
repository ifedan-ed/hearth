package password

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// fast keeps the tests quick; the format and the checks are the same.
var fast = Params{MemoryKiB: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}

func TestHashAndVerify(t *testing.T) {
	h := NewHasher(fast, 2, "")
	stored, err := h.Hash("s3cret pass")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, "$argon2id$v=19$m=1024,t=1,p=1$") {
		t.Fatalf("unexpected form %q", stored)
	}
	if ok, rehash, err := h.Verify("s3cret pass", stored); !ok || rehash || err != nil {
		t.Fatalf("own hash: ok=%v rehash=%v err=%v", ok, rehash, err)
	}
	if ok, _, err := h.Verify("s3cret pas", stored); ok || err != nil {
		t.Fatalf("wrong password accepted: ok=%v err=%v", ok, err)
	}
	other, _ := h.Hash("s3cret pass")
	if other == stored {
		t.Fatal("two hashes of one password share a salt")
	}
}

func TestWeakerParamsAskForRehash(t *testing.T) {
	old := NewHasher(fast, 1, "")
	stored, _ := old.Hash("pw")
	stronger := fast
	stronger.Time = 2
	ok, rehash, err := NewHasher(stronger, 1, "").Verify("pw", stored)
	if !ok || !rehash || err != nil {
		t.Fatalf("ok=%v rehash=%v err=%v", ok, rehash, err)
	}
}

// Hashes written by PHP 8.4's password_hash
// (made for this test; the password is "correct horse").
const (
	ncArgon2id   = "3|$argon2id$v=19$m=65536,t=4,p=1$VmhrLkdVUVIuTTZBUS8zWA$mezyIuEqNqMNexbDjZ06hr3uQV/IWROjlBotf6wu4Ps"
	ncArgon2i    = "2|$argon2i$v=19$m=65536,t=4,p=1$SHk4VE1FWERtQXVObXVaTw$XpB7JcqMzEmisxYXJznu5jYfrNHuLaPeozmM6+35g8c"
	ncBcrypt     = "1|$2y$10$ZYaeo60T3pUbPpEKdToGTetjD5x8OsUsBSC1ml9QTLDK0oKVEpjoi"
	ncLegacyBcr  = "$2y$10$d2.pvg00pnm8lg2zg3WZSutDMFsgvEQ8XwjABZ1uzowEwv2rJd1Ie" // pw + "legacysalt123"
	ncLegacySHA1 = "2f9e53523b62abc141a2b4d6019d23cba835dbd0"
	// 80 times "a": PHP's bcrypt used the first 72 bytes.
	ncBcryptLong = "1|$2y$04$0jQDdU24Yh1Lopzdd/veL.6bvcIEduQuBX7cFuoDtlzhXNJF.nQku"
)

func TestPHPHashFormats(t *testing.T) {
	h := NewHasher(DefaultParams, 2, "legacysalt123")
	for name, stored := range map[string]string{
		"argon2id": ncArgon2id, "argon2i": ncArgon2i, "bcrypt": ncBcrypt,
		"legacy bcrypt": ncLegacyBcr, "legacy sha1": ncLegacySHA1,
		"legacy sha1 upper case": strings.ToUpper(ncLegacySHA1),
	} {
		t.Run(name, func(t *testing.T) {
			ok, rehash, err := h.Verify("correct horse", stored)
			if !ok || err != nil {
				t.Fatalf("right password refused: ok=%v err=%v", ok, err)
			}
			if !rehash {
				t.Fatal("an imported hash must ask to be replaced by Hearth's own")
			}
			if ok, _, err := h.Verify("correct horsf", stored); ok || err != nil {
				t.Fatalf("wrong password: ok=%v err=%v", ok, err)
			}
		})
	}
	if ok, _, err := h.Verify(strings.Repeat("a", 80), ncBcryptLong); !ok || err != nil {
		t.Fatalf("long bcrypt password: ok=%v err=%v", ok, err)
	}
	// Without the instance's passwordsalt the oldest bcrypt form cannot match.
	if ok, _, _ := NewHasher(fast, 1, "").Verify("correct horse", ncLegacyBcr); ok {
		t.Fatal("legacy bcrypt matched without the salt")
	}
}

func TestMalformedHashesAreErrors(t *testing.T) {
	h := NewHasher(fast, 1, "")
	for _, stored := range []string{
		"", "plain", "4|$argon2id$v=19$m=65536,t=4,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"3|$2y$10$ZYaeo60T3pUbPpEKdToGTetjD5x8OsUsBSC1ml9QTLDK0oKVEpjoi", // version does not match the form
		"$argon2id$v=16$m=1024,t=1,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=99999999,t=1,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA", // asks for too much memory
		"$argon2id$v=19$m=1024,t=0,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=1024,t=1,p=1$c2FsdHNhbHQ$!!",
		"$argon2d$v=19$m=1024,t=1,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		strings.Repeat("z", 40),
	} {
		ok, _, err := h.Verify("x", stored)
		if ok || !errors.Is(err, ErrUnknownFormat) {
			t.Errorf("%q: ok=%v err=%v, want ErrUnknownFormat", stored, ok, err)
		}
	}
}

// TestLivePHPHashes reads real stored hashes, one per line, from the
// file TEST_PHP_HASHES_FILE (taken read-only from a PHP server's
// oc_users and deleted after the run; never committed). Without knowing the
// passwords it can still prove each one parses: a wrong password must give
// "no match", never ErrUnknownFormat. Skipped when the file is not given.
func TestLivePHPHashes(t *testing.T) {
	path := os.Getenv("TEST_PHP_HASHES_FILE")
	if path == "" {
		t.Skip("TEST_PHP_HASHES_FILE not set")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHasher(DefaultParams, 4, "")
	n := 0
	for i, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		ok, _, err := h.Verify("definitely not the password", strings.TrimSpace(line))
		if err != nil || ok {
			// The line number only: the hash itself is never printed.
			t.Errorf("hash on line %d: ok=%v err=%v", i+1, ok, err)
		}
		n++
	}
	t.Logf("%d live hashes parsed", n)
}

// A mail password imported from Hearth Mail (internal/auth importedmail.go):
// the hash its own hasher writes (Argon2::default(): m=19456, t=2, p=1,
// 16-byte salt, 32-byte key), taken from the Stalwart 0.16.27 export kept
// as a fixture in Hearth Mail (tests/resources/import-0.16.27; the admin
// account, password from admin.json). Hearth checks it as it stands, and
// asks for it to be rehashed (its cost is below Hearth's own).
const (
	mailServerHash     = "$argon2id$v=19$m=19456,t=2,p=1$Fe/uxFHlRCJlMf7+IMsIKQ$a6wSwgegzbPTXAFHDuMTGUJyVZQPCcdZfkvC57Eq568"
	mailServerPassword = "wZoDr0W3jv30PGK3" // gitleaks:allow: the throwaway test server's made-up admin password
)

func TestMailServerArgon2id(t *testing.T) {
	h := NewHasher(DefaultParams, 1, "")
	if !IsArgon2id(mailServerHash) {
		t.Fatal("the mail server's own Argon2id hash is not taken for one")
	}
	if ok, rehash, err := h.Verify(mailServerPassword, mailServerHash); !ok || !rehash || err != nil {
		t.Fatalf("its password: ok=%v rehash=%v err=%v", ok, rehash, err)
	}
	if ok, _, err := h.Verify(mailServerPassword+" ", mailServerHash); ok || err != nil {
		t.Fatalf("another password: ok=%v err=%v", ok, err)
	}
	// Only well-formed argon2id within the bounds Verify accepts: what the
	// import refuses instead of storing.
	for name, s := range map[string]string{
		"argon2i":         ncArgon2i[2:],
		"bcrypt":          "$2y$10$ZYaeo60T3pUbPpEKdToGTetjD5x8OsUsBSC1ml9QTLDK0oKVEpjoi",
		"sha512-crypt":    "$6$rounds=5000$saltsalt$abc",
		"plain":           mailServerPassword,
		"too much memory": strings.Replace(mailServerHash, "m=19456", "m=4194304", 1),
		"short key":       "$argon2id$v=19$m=19456,t=2,p=1$Fe/uxFHlRCJlMf7+IMsIKQ$a6wSwgegzbPTXA",
		"old version":     strings.Replace(mailServerHash, "v=19", "v=16", 1),
		"empty":           "",
	} {
		if IsArgon2id(s) {
			t.Errorf("%s taken for an argon2id hash", name)
		}
	}
}
