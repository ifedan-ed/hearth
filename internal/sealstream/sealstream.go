// Package sealstream is Hearth's sealed stream, version 1: the one format
// every encrypted file is stored in, at rest on the server and end to end
// from the browser. docs/encryption.md describes it byte by byte; the Rust
// core (crypt/core) is the other implementation, and both are held to the
// same test vectors (crypt/vectors).
//
// In short: a 24-byte header (magic, version, suite, chunk size, flags, a
// random salt), optionally a key block carrying the file key wrapped by an
// owner key (the at-rest level), then the plaintext in chunks of 2^e bytes,
// each sealed with AES-256-GCM under a payload key derived from the file
// key and the salt. A chunk's nonce is its index plus a last-chunk flag
// (age's STREAM), and every chunk authenticates the whole header, so
// changing, cutting, reordering or extending a sealed file makes it fail to
// open instead of reading as something else. Chunks open independently,
// so a range of a large file costs only the chunks it touches.
//
// Only well-reviewed primitives are used: crypto/aes and crypto/cipher
// (AES-NI on the server), crypto/hkdf and crypto/sha256.
package sealstream

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
)

// Format constants (docs/encryption.md, "Sealed stream, version 1").
const (
	// HeaderLen is the fixed header; KeyedHeaderLen adds the key block.
	HeaderLen      = 24
	KeyedHeaderLen = HeaderLen + keyBlockLen
	keyBlockLen    = KeyIDLen + 12 + 32 + 16
	// KeyIDLen is the length of an owner key's id.
	KeyIDLen = 16
	// TagLen is AES-GCM's tag, added to every chunk.
	TagLen = 16
	// KeyLen is every key's length: file keys, owner keys, payload keys.
	KeyLen = 32
	// DefaultExp is the default chunk size exponent: 1 MiB chunks.
	DefaultExp = 20
	minExp     = 12
	maxExp     = 24

	version     = 1
	suiteAESGCM = 1
	flagKeyed   = 1
	payloadInfo = "hearth sealed stream v1"
)

// magic starts every sealed file.
var magic = [4]byte{'H', 'R', 'T', 'H'}

// The errors. ErrOpen is deliberately one error for every failure to
// authenticate (a wrong key, a changed byte, a cut or reordered chunk): the
// reason is never useful to whoever caused it.
var (
	// ErrNotSealed: the bytes do not start with the magic; not a sealed
	// file at all.
	ErrNotSealed = errors.New("sealstream: not a sealed file")
	// ErrFormat: a sealed file this version cannot read (another version
	// or suite, unknown flags, a chunk size out of range, an impossible
	// size).
	ErrFormat = errors.New("sealstream: unsupported or malformed sealed file")
	// ErrOpen: the file did not authenticate.
	ErrOpen = errors.New("sealstream: cannot open")
)

// Header is a parsed header. Raw holds its exact bytes (24, or 100 with a
// key block): the additional data of every chunk.
type Header struct {
	Exp   uint8
	Salt  [16]byte
	Keyed bool
	// KeyID names the owner key that wraps the file key (Keyed only).
	KeyID [KeyIDLen]byte
	Raw   []byte
}

// Len is the header's length on disk.
func (h *Header) Len() int64 { return int64(len(h.Raw)) }

// ChunkSize is the plaintext bytes per chunk.
func (h *Header) ChunkSize() int64 { return 1 << h.Exp }

// IsSealed reports whether b (at least the first 4 bytes of a file) starts
// like a sealed file. A cheap sniff: the header still has to parse.
func IsSealed(b []byte) bool {
	return len(b) >= 4 && [4]byte(b[:4]) == magic
}

// ParseFixed reads the fixed 24 bytes; it says whether a key block
// follows (KeyedHeaderLen bytes in all) and checks everything it can.
func ParseFixed(b []byte) (exp uint8, keyed bool, err error) {
	if len(b) < HeaderLen {
		if len(b) >= 4 && !IsSealed(b) {
			return 0, false, ErrNotSealed
		}
		return 0, false, fmt.Errorf("%w: short header", ErrFormat)
	}
	if !IsSealed(b) {
		return 0, false, ErrNotSealed
	}
	if b[4] != version || b[5] != suiteAESGCM {
		return 0, false, fmt.Errorf("%w: version %d suite %d", ErrFormat, b[4], b[5])
	}
	if b[6] < minExp || b[6] > maxExp {
		return 0, false, fmt.Errorf("%w: chunk exponent %d", ErrFormat, b[6])
	}
	if b[7]&^flagKeyed != 0 {
		return 0, false, fmt.Errorf("%w: flags %#x", ErrFormat, b[7])
	}
	return b[6], b[7]&flagKeyed != 0, nil
}

// ParseHeader parses a whole header from the start of b (which may hold
// more: the chunks). It does not check the key block's seal; Unwrap does.
func ParseHeader(b []byte) (*Header, error) {
	exp, keyed, err := ParseFixed(b)
	if err != nil {
		return nil, err
	}
	n := HeaderLen
	if keyed {
		n = KeyedHeaderLen
	}
	if len(b) < n {
		return nil, fmt.Errorf("%w: short key block", ErrFormat)
	}
	h := &Header{Exp: exp, Keyed: keyed, Raw: append([]byte(nil), b[:n]...)}
	copy(h.Salt[:], b[8:24])
	if keyed {
		copy(h.KeyID[:], b[24:40])
	}
	return h, nil
}

// NewHeader builds an unkeyed header (the end-to-end level, where the file
// key lives in the folder's metadata) with the given salt.
func NewHeader(exp uint8, salt [16]byte) (*Header, error) {
	if exp < minExp || exp > maxExp {
		return nil, fmt.Errorf("%w: chunk exponent %d", ErrFormat, exp)
	}
	raw := make([]byte, HeaderLen)
	copy(raw, magic[:])
	raw[4], raw[5], raw[6], raw[7] = version, suiteAESGCM, exp, 0
	copy(raw[8:], salt[:])
	return &Header{Exp: exp, Salt: salt, Raw: raw}, nil
}

// NewKeyedHeader builds an at-rest header: the file key sealed with the
// owner key (id keyID) under wrapNonce, bound to the fixed header and the
// key id. Callers pass fresh random salt, nonce and file key; tests pass
// fixed ones to reproduce the vectors.
func NewKeyedHeader(exp uint8, salt [16]byte, keyID [KeyIDLen]byte, ownerKey, fileKey []byte, wrapNonce [12]byte) (*Header, error) {
	h, err := NewHeader(exp, salt)
	if err != nil {
		return nil, err
	}
	if len(fileKey) != KeyLen {
		return nil, fmt.Errorf("sealstream: file key must be %d bytes", KeyLen)
	}
	aead, err := newGCM(ownerKey)
	if err != nil {
		return nil, err
	}
	h.Raw[7] = flagKeyed
	h.Raw = append(h.Raw, keyID[:]...)
	h.Raw = append(h.Raw, wrapNonce[:]...)
	h.Raw = aead.Seal(h.Raw, wrapNonce[:], fileKey, h.Raw[:HeaderLen+KeyIDLen])
	h.Keyed, h.KeyID = true, keyID
	return h, nil
}

// Unwrap opens the key block's file key with the owner key it names.
func (h *Header) Unwrap(ownerKey []byte) ([]byte, error) {
	if !h.Keyed {
		return nil, fmt.Errorf("%w: no key block", ErrFormat)
	}
	aead, err := newGCM(ownerKey)
	if err != nil {
		return nil, err
	}
	nonce := h.Raw[HeaderLen+KeyIDLen : HeaderLen+KeyIDLen+12]
	key, err := aead.Open(nil, nonce, h.Raw[HeaderLen+KeyIDLen+12:], h.Raw[:HeaderLen+KeyIDLen])
	if err != nil {
		return nil, ErrOpen
	}
	return key, nil
}

// PayloadKey derives the key the chunks are sealed with.
func (h *Header) PayloadKey(fileKey []byte) ([]byte, error) {
	if len(fileKey) != KeyLen {
		return nil, fmt.Errorf("sealstream: file key must be %d bytes", KeyLen)
	}
	return hkdf.Key(sha256.New, fileKey, h.Salt[:], payloadInfo, KeyLen)
}

// Nonce is chunk i's nonce: i as an 11-byte integer, then the last flag.
func Nonce(i uint64, last bool) [12]byte {
	var n [12]byte
	binary.BigEndian.PutUint64(n[3:11], i)
	if last {
		n[11] = 1
	}
	return n
}

// Cipher seals and opens the chunks of one stream: the header and its
// payload key's AEAD, made once.
type Cipher struct {
	H    *Header
	aead cipher.AEAD
}

// NewCipher prepares the chunk cipher of a header and its file key.
func NewCipher(h *Header, fileKey []byte) (*Cipher, error) {
	pk, err := h.PayloadKey(fileKey)
	if err != nil {
		return nil, err
	}
	aead, err := newGCM(pk)
	if err != nil {
		return nil, err
	}
	return &Cipher{H: h, aead: aead}, nil
}

// SealChunk appends chunk i, sealed, to dst.
func (c *Cipher) SealChunk(dst []byte, i uint64, last bool, plain []byte) []byte {
	n := Nonce(i, last)
	return c.aead.Seal(dst, n[:], plain, c.H.Raw)
}

// OpenChunk appends chunk i, opened, to dst. An empty last chunk is valid
// only as chunk 0, and only full chunks may be followed by more.
func (c *Cipher) OpenChunk(dst []byte, i uint64, last bool, sealed []byte) ([]byte, error) {
	if len(sealed) < TagLen || len(sealed)-TagLen > int(c.H.ChunkSize()) {
		return nil, ErrOpen
	}
	plainLen := len(sealed) - TagLen
	if (!last && plainLen != int(c.H.ChunkSize())) || (last && plainLen == 0 && i != 0) {
		return nil, ErrOpen
	}
	n := Nonce(i, last)
	out, err := c.aead.Open(dst, n[:], sealed, c.H.Raw)
	if err != nil {
		return nil, ErrOpen
	}
	return out, nil
}

// SealedSize is the stored size of n plaintext bytes with a header of
// headerLen bytes and chunks of 2^exp.
func SealedSize(n int64, exp uint8, headerLen int64) int64 {
	c := int64(1) << exp
	k := (n + c - 1) / c
	if k == 0 {
		k = 1
	}
	return headerLen + n + TagLen*k
}

// PlainSize inverts SealedSize, refusing a stored size no plaintext gives.
func PlainSize(sealed int64, exp uint8, headerLen int64) (int64, error) {
	c := int64(1) << exp
	body := sealed - headerLen
	if body < TagLen {
		return 0, fmt.Errorf("%w: size %d", ErrFormat, sealed)
	}
	k := (body + c + TagLen - 1) / (c + TagLen)
	n := body - TagLen*k
	last := n - (k-1)*c
	if n < 0 || last < 0 || last > c || (last == 0 && k != 1) {
		return 0, fmt.Errorf("%w: size %d", ErrFormat, sealed)
	}
	return n, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != KeyLen {
		return nil, fmt.Errorf("sealstream: key must be %d bytes", KeyLen)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
