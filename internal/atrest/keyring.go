// Package atrest is the at-rest level of Hearth's file encryption: files in
// the folders their owners chose are stored sealed (internal/sealstream),
// each with its own key, wrapped by its owner's key, which Hearth's master
// key protects. It sits below the files core as a storage.Backend wrapping
// the primary store, so everything above it (previews, sharing, WebDAV,
// sync clients, versions, trash) reads and writes plaintext unchanged.
//
// Which writes are sealed is the files core's decision (a Policy: which
// folders are encrypted lives with the file tree in Postgres). Reading
// needs no decision: a sealed file announces itself by its header and
// names the key that opens it, so a file moved, copied, versioned or
// trashed stays readable wherever it goes.
//
// decisions.md ("file encryption") has the threat model; docs/encryption.md
// the format.
package atrest

import (
	"context"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/sealstream"
	"hearth/internal/secretbox"
)

// keyringInfo separates the keyring's key from every other use of the
// master key.
const keyringInfo = "hearth at-rest keyring v1"

// ErrNoKey: a sealed file names a key the keyring does not have (another
// instance's file, or a damaged header).
var ErrNoKey = errors.New("atrest: unknown key")

// Keyring holds the owner keys: one current key per owner ("home:5",
// "tf:3"), sealed in crypt_keys. Opened keys are kept in memory, since
// every read of a sealed file needs one and they never change.
type Keyring struct {
	pool *pgxpool.Pool
	box  *secretbox.Box

	mu    sync.Mutex
	byID  map[[sealstream.KeyIDLen]byte][]byte
	owned map[string]ownedAt
}

// ownedAt caches whether an owner has any key: yes for good, no for a
// moment (another instance may make one).
type ownedAt struct {
	has bool
	at  time.Time
}

const noKeyTTL = 3 * time.Second

// NewKeyring opens the keyring with Hearth's master key.
func NewKeyring(pool *pgxpool.Pool, masterKey []byte) (*Keyring, error) {
	box, err := keyringBox(masterKey)
	if err != nil {
		return nil, err
	}
	return &Keyring{pool: pool, box: box, byID: map[[sealstream.KeyIDLen]byte][]byte{}, owned: map[string]ownedAt{}}, nil
}

func keyringBox(masterKey []byte) (*secretbox.Box, error) {
	if len(masterKey) != 32 {
		return nil, fmt.Errorf("atrest: master key must be 32 bytes")
	}
	k, err := hkdf.Key(sha256.New, masterKey, nil, keyringInfo, 32)
	if err != nil {
		return nil, err
	}
	return secretbox.New(k)
}

// sealContext binds a sealed owner key to its owner and id, so a row
// copied onto another owner does not open.
func sealContext(owner string, id []byte) string {
	return "atrest-key:" + owner + ":" + hex.EncodeToString(id)
}

// Current gives the owner's current key, making one when there is none.
func (k *Keyring) Current(ctx context.Context, owner string) ([sealstream.KeyIDLen]byte, []byte, error) {
	var id [sealstream.KeyIDLen]byte
	q := store.New(k.pool)
	row, err := q.CurrentCryptKey(ctx, owner)
	if db.NotFound(err) {
		if err := k.add(ctx, owner); err != nil {
			return id, nil, err
		}
		row, err = q.CurrentCryptKey(ctx, owner)
	}
	if err != nil {
		return id, nil, err
	}
	copy(id[:], row.ID)
	key, err := k.open(row)
	return id, key, err
}

// add makes a new current key for owner. Two instances racing both try;
// the unique index lets one win, and the loser reads the winner's.
func (k *Keyring) add(ctx context.Context, owner string) error {
	id := make([]byte, sealstream.KeyIDLen)
	key := make([]byte, sealstream.KeyLen)
	rand.Read(id)
	rand.Read(key)
	sealed, err := k.box.Seal(key, sealContext(owner, id))
	if err != nil {
		return err
	}
	err = store.New(k.pool).AddCryptKey(ctx, store.AddCryptKeyParams{ID: id, Owner: owner, Sealed: sealed})
	if err != nil && !db.IsUniqueViolation(err) {
		return err
	}
	k.mu.Lock()
	k.owned[owner] = ownedAt{has: true}
	k.mu.Unlock()
	return nil
}

// ByID gives the key a sealed file names.
func (k *Keyring) ByID(ctx context.Context, id [sealstream.KeyIDLen]byte) ([]byte, error) {
	k.mu.Lock()
	key, ok := k.byID[id]
	k.mu.Unlock()
	if ok {
		return key, nil
	}
	row, err := store.New(k.pool).CryptKeyByID(ctx, id[:])
	if db.NotFound(err) {
		return nil, ErrNoKey
	}
	if err != nil {
		return nil, err
	}
	return k.open(row)
}

func (k *Keyring) open(row store.CryptKey) ([]byte, error) {
	var id [sealstream.KeyIDLen]byte
	copy(id[:], row.ID)
	k.mu.Lock()
	key, ok := k.byID[id]
	k.mu.Unlock()
	if ok {
		return key, nil
	}
	key, err := k.box.Open(row.Sealed, sealContext(row.Owner, row.ID))
	if err != nil {
		return nil, fmt.Errorf("atrest: key %x does not open with this master key: %w", row.ID, err)
	}
	k.mu.Lock()
	k.byID[id] = key
	k.mu.Unlock()
	return key, nil
}

// Has reports whether owner has ever had a key: only then can its files
// be sealed, so listings elsewhere skip looking.
func (k *Keyring) Has(ctx context.Context, owner string) (bool, error) {
	k.mu.Lock()
	o, ok := k.owned[owner]
	k.mu.Unlock()
	if ok && (o.has || time.Since(o.at) < noKeyTTL) {
		return o.has, nil
	}
	has, err := store.New(k.pool).CryptKeyOwnerExists(ctx, owner)
	if err != nil {
		return false, err
	}
	k.mu.Lock()
	k.owned[owner] = ownedAt{has: has, at: time.Now()}
	k.mu.Unlock()
	return has, nil
}

// Rotate retires owner's current key and makes a new one; the caller then
// re-encrypts the owner's files (files.Service.RotateKey). The retired
// key is kept, so nothing ever becomes unreadable.
func (k *Keyring) Rotate(ctx context.Context, owner string) error {
	if err := store.New(k.pool).RetireCryptKeys(ctx, owner); err != nil {
		return err
	}
	return k.add(ctx, owner)
}

// Reseal moves every owner key from an old master key to this keyring's
// (after MASTER_KEY_FILE changed). Keys already sealed with the current
// master key are left as they are, so it can be run again safely.
func (k *Keyring) Reseal(ctx context.Context, oldMasterKey []byte) (int, error) {
	old, err := keyringBox(oldMasterKey)
	if err != nil {
		return 0, err
	}
	q := store.New(k.pool)
	rows, err := q.AllCryptKeys(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rows {
		c := sealContext(r.Owner, r.ID)
		if _, err := k.box.Open(r.Sealed, c); err == nil {
			continue
		}
		key, err := old.Open(r.Sealed, c)
		if err != nil {
			return n, fmt.Errorf("atrest: key %x opens with neither master key", r.ID)
		}
		sealed, err := k.box.Seal(key, c)
		if err != nil {
			return n, err
		}
		if err := q.ResealCryptKey(ctx, store.ResealCryptKeyParams{ID: r.ID, Sealed: sealed}); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
