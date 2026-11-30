// Package e2ee is the server's part of end-to-end encryption: it keeps
// what devices give it (people's public keys and their sealed private
// keys, folders' signed metadata) and checks only what it can without any
// key: shapes, counters and signatures. It never sees a passphrase, a
// recovery key, a private key, a folder key or a file key; all of that is
// the Rust core's work on the device (crypt/core). docs/encryption.md has
// the formats, decisions.md ("file encryption") the threat model.
package e2ee

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Public bundle layout: "HRTP", version 1, the X-Wing public key, the
// Ed25519 public key.
const (
	BundleLen     = 4 + 1 + 1216 + 32
	bundleEdStart = 4 + 1 + 1216
	// maxEnvelope bounds one folder's metadata (a few hundred bytes a
	// file); maxWrap one sealed private key or key wrap.
	maxEnvelope = 16 << 20
	maxWrap     = 4096
)

// Fingerprint checks a public bundle's shape and gives its fingerprint:
// the lowercase hex SHA-256 of the bundle.
func Fingerprint(pub []byte) (string, bool) {
	if len(pub) != BundleLen || string(pub[:4]) != "HRTP" || pub[4] != 1 {
		return "", false
	}
	fp := sha256.Sum256(pub)
	return hex.EncodeToString(fp[:]), true
}

// envelope is the outer metadata envelope.
type envelope struct {
	V      int    `json:"v"`
	Body   []byte `json:"body"`
	Signer string `json:"signer"`
	Sig    []byte `json:"sig"`
}

// body is what the server reads of the signed body.
type body struct {
	Folder  string `json:"folder"`
	Counter int64  `json:"counter"`
	Gen     int64  `json:"gen"`
}

// metadataContext prefixes what a metadata signature covers.
const metadataContext = "hearth folder metadata v1\x00"

// CheckEnvelope reports whether raw is a metadata envelope for folderID at
// counter, signed by the holder of one of the given public bundles.
func CheckEnvelope(raw []byte, folderID, counter int64, signers [][]byte) bool {
	if len(raw) == 0 || len(raw) > maxEnvelope {
		return false
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil || env.V != 1 {
		return false
	}
	var b body
	if err := json.Unmarshal(env.Body, &b); err != nil {
		return false
	}
	if b.Folder != strconv.FormatInt(folderID, 10) || b.Counter != counter || b.Gen < 1 {
		return false
	}
	for _, pub := range signers {
		fp, ok := Fingerprint(pub)
		if !ok || fp != env.Signer {
			continue
		}
		msg := append([]byte(metadataContext), env.Body...)
		if ed25519.Verify(ed25519.PublicKey(pub[bundleEdStart:]), msg, env.Sig) {
			return true
		}
	}
	return false
}

// EnvelopeGen is the folder key generation a metadata envelope names (0
// for anything that is not an envelope). Read after CheckEnvelope passed,
// or of one the server stored: it decides which end-to-end links a new
// generation ends (internal/elinks).
func EnvelopeGen(raw []byte) int64 {
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return 0
	}
	var b body
	if err := json.Unmarshal(env.Body, &b); err != nil {
		return 0
	}
	return b.Gen
}

// Identity is one person's keys as the server keeps them.
type Identity struct {
	// Username is whose they are (what folder members are named by).
	Username      string `json:"username"`
	Public        []byte `json:"public"`
	Fingerprint   string `json:"fingerprint"`
	SealedPrivate []byte `json:"sealedPrivate"`
	PassWrap      []byte `json:"passWrap"`
	RecoveryWrap  []byte `json:"recoveryWrap"`
}

// PublicKeys is someone's public keys, for sharing with them.
type PublicKeys struct {
	Username    string `json:"username"`
	Public      []byte `json:"public"`
	Fingerprint string `json:"fingerprint"`
}

// Refusals.
var (
	ErrNoIdentity  = fault.New(404, "crypt_no_keys", "No encryption keys are set up")
	ErrHasIdentity = fault.Conflict("crypt_has_keys", "Encryption keys are already set up")
	ErrBadIdentity = fault.Invalid("crypt_keys", "The encryption keys are not valid")
	ErrNoPerson    = fault.New(404, "crypt_no_person", "That person has not set up encryption keys")
)

// Identities keeps people's keys.
type Identities struct{ pool *pgxpool.Pool }

// NewIdentities makes the store.
func NewIdentities(pool *pgxpool.Pool) *Identities { return &Identities{pool: pool} }

// Get gives one's own keys (the private part sealed).
func (s *Identities) Get(ctx context.Context, uid int64) (Identity, error) {
	r, err := store.New(s.pool).CryptIdentity(ctx, uid)
	if db.NotFound(err) {
		return Identity{}, ErrNoIdentity
	}
	if err != nil {
		return Identity{}, err
	}
	return Identity{Public: r.PublicBundle, Fingerprint: r.Fingerprint, SealedPrivate: r.SealedPrivate, PassWrap: r.PassWrap,
		RecoveryWrap: r.RecoveryWrap}, nil
}

// Put stores new keys: only when there are none, unless replace (a reset,
// which makes every end-to-end file sealed for the old keys unreadable to
// this person; the API asks for a fresh password confirmation first).
func (s *Identities) Put(ctx context.Context, uid int64, id Identity, replace bool) (Identity, error) {
	fp, ok := Fingerprint(id.Public)
	if !ok || len(id.SealedPrivate) == 0 || len(id.SealedPrivate) > maxWrap || len(id.PassWrap) == 0 ||
		len(id.PassWrap) > maxWrap || len(id.RecoveryWrap) == 0 || len(id.RecoveryWrap) > maxWrap {
		return Identity{}, ErrBadIdentity
	}
	id.Fingerprint = fp
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		if _, err := q.CryptIdentity(ctx, uid); err == nil && !replace {
			return ErrHasIdentity
		} else if err != nil && !db.NotFound(err) {
			return err
		}
		return q.PutCryptIdentity(ctx, store.PutCryptIdentityParams{UserID: uid, PublicBundle: id.Public, Fingerprint: fp,
			SealedPrivate: id.SealedPrivate, PassWrap: id.PassWrap, RecoveryWrap: id.RecoveryWrap})
	})
	return id, err
}

// SetPassWrap replaces the passphrase's wrap of the account key, for the
// keys with fingerprint fp (so a change made against old keys fails).
func (s *Identities) SetPassWrap(ctx context.Context, uid int64, fp string, wrap []byte) error {
	if len(wrap) == 0 || len(wrap) > maxWrap {
		return ErrBadIdentity
	}
	n, err := store.New(s.pool).SetCryptPassWrap(ctx, store.SetCryptPassWrapParams{UserID: uid, PassWrap: wrap, Fingerprint: fp})
	if err == nil && n == 0 {
		return ErrNoIdentity
	}
	return err
}

// Public gives someone's public keys by username.
func (s *Identities) Public(ctx context.Context, username string) (PublicKeys, error) {
	r, err := store.New(s.pool).CryptPublicByUsername(ctx, username)
	if db.NotFound(err) {
		return PublicKeys{}, ErrNoPerson
	}
	if err != nil {
		return PublicKeys{}, err
	}
	return PublicKeys{Username: r.Username, Public: r.PublicBundle, Fingerprint: r.Fingerprint}, nil
}
