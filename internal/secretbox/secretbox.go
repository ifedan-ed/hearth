// Package secretbox seals small secrets kept in the database (TOTP secrets
// now; chat and vault keys later) with Hearth's master key, so a copy of the
// database alone (a stolen dump, a backup) does not give them away.
//
// AES-256-GCM. Every sealed value starts with a version byte, so the scheme
// or the key can be rotated later with old values still opening. The
// caller's context string is bound in as additional data: a value sealed for
// one user's TOTP cannot be copied into another row and opened there.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
)

const version1 = 1

// ErrOpen means a sealed value did not open: a different key, a different
// context, or a damaged value. Deliberately one error for all three.
var ErrOpen = errors.New("secretbox: cannot open")

// Box seals and opens with one key.
type Box struct{ aead cipher.AEAD }

// New makes a Box from a 32-byte key.
func New(key []byte) (*Box, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("secretbox: key must be 32 bytes, not %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// Seal encrypts plaintext bound to context.
func (b *Box) Seal(plaintext []byte, context string) ([]byte, error) {
	out := make([]byte, 1+b.aead.NonceSize(), 1+b.aead.NonceSize()+len(plaintext)+b.aead.Overhead())
	out[0] = version1
	if _, err := rand.Read(out[1:]); err != nil {
		return nil, err
	}
	return b.aead.Seal(out, out[1:], plaintext, []byte(context)), nil
}

// Open decrypts a value Seal made with the same context.
func (b *Box) Open(sealed []byte, context string) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < 1+n+b.aead.Overhead() || sealed[0] != version1 {
		return nil, ErrOpen
	}
	out, err := b.aead.Open(nil, sealed[1:1+n], sealed[1+n:], []byte(context))
	if err != nil {
		return nil, ErrOpen
	}
	return out, nil
}
