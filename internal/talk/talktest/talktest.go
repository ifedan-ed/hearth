// Package talktest makes Talk's bytes in Go for the server's tests: a
// person with a real Ed25519 key (the X-Wing half of their bundle is
// random bytes, which the server never reads), messages sealed and signed
// as the Rust core does, generations and wraps in the right layout. It is
// a second, test-only writer of docs/talk-format.md, held to the core's
// bytes by TestTalkVectors (internal/talk): never used outside tests.
package talktest

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strconv"
)

// Person is a Talk identity for tests.
type Person struct {
	User int64
	Pgen int32
	Ed   ed25519.PrivateKey
	// Public is the bundle (HRTP): random X-Wing bytes and the real
	// Ed25519 key.
	Public []byte
}

// NewPerson makes a person with fresh keys.
func NewPerson(user int64) Person {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	return FromSeed(user, priv.Seed(), nil)
}

// FromSeed makes a person from an Ed25519 seed and, when given, the X-Wing
// public key (the vectors' Alice).
func FromSeed(user int64, seed, xwing []byte) Person {
	priv := ed25519.NewKeyFromSeed(seed)
	if xwing == nil {
		xwing = make([]byte, 1216)
		_, _ = rand.Read(xwing)
	}
	pub := append(append([]byte("HRTP\x01"), xwing...), priv.Public().(ed25519.PublicKey)...)
	return Person{User: user, Pgen: 1, Ed: priv, Public: pub}
}

// Fingerprint is the bundle's hex SHA-256.
func (p Person) Fingerprint() string {
	h := sha256.Sum256(p.Public)
	return hex.EncodeToString(h[:])
}

// SealedIdentity is bytes in the layout of a sealed identity (HRTI) of
// generation pgen; their contents are random (the server cannot open one
// anyway).
func SealedIdentity(pgen int32) []byte {
	b := make([]byte, 106)
	_, _ = rand.Read(b)
	copy(b, "HRTI\x01")
	binary.BigEndian.PutUint32(b[5:9], uint32(pgen))
	return b
}

// Wrap is bytes in a key wrap's layout (HRTW) for the person with
// fingerprint fp.
func Wrap(fp string) []byte {
	b := make([]byte, 1205)
	_, _ = rand.Read(b)
	copy(b, "HRTW\x01")
	raw, _ := hex.DecodeString(fp)
	copy(b[5:37], raw)
	return b
}

// Head is a message's header, as the core's.
type Head struct {
	Kind       byte
	Room       int64
	Generation int32
	Ref        int64
	Client     []byte
}

// Seal seals and signs a message as p with the room key, as the Rust core
// does (docs/talk-format.md, "Messages").
func (p Person) Seal(roomKey []byte, h Head, payload []byte) []byte {
	if h.Client == nil {
		h.Client = make([]byte, 16)
		_, _ = rand.Read(h.Client)
	}
	head := make([]byte, 0, 54)
	head = append(head, "HRTM\x01"...)
	head = append(head, h.Kind)
	head = binary.BigEndian.AppendUint64(head, uint64(h.Room))
	head = binary.BigEndian.AppendUint32(head, uint32(h.Generation))
	head = binary.BigEndian.AppendUint64(head, uint64(p.User))
	head = binary.BigEndian.AppendUint32(head, uint32(p.Pgen))
	head = binary.BigEndian.AppendUint64(head, uint64(h.Ref))
	head = append(head, h.Client...)
	info := append([]byte("hearth talk message v1"), head[6:18]...)
	okm, _ := hkdf.Key(sha256.New, roomKey, h.Client, string(info), 44)
	block, _ := aes.NewCipher(okm[:32])
	gcm, _ := cipher.NewGCM(block)
	padded := append(append([]byte{}, payload...), 0x80)
	for len(padded)%32 != 0 {
		padded = append(padded, 0)
	}
	out := gcm.Seal(append([]byte{}, head...), okm[32:], padded, head)
	sig := ed25519.Sign(p.Ed, append([]byte("hearth talk message v1\x00"), out...))
	return append(out, sig...)
}

// Open opens a message sealed with roomKey (no signature check): for
// tests that read back what they sent.
func Open(roomKey, m []byte) ([]byte, bool) {
	head := m[:54]
	info := append([]byte("hearth talk message v1"), head[6:18]...)
	okm, _ := hkdf.Key(sha256.New, roomKey, head[38:54], string(info), 44)
	block, _ := aes.NewCipher(okm[:32])
	gcm, _ := cipher.NewGCM(block)
	p, err := gcm.Open(nil, okm[32:], m[54:len(m)-64], head)
	if err != nil {
		return nil, false
	}
	for len(p) > 0 && p[len(p)-1] == 0 {
		p = p[:len(p)-1]
	}
	return p[:len(p)-1], true
}

// Generation signs generation gen of room with a commitment (random here:
// the server checks the signature, not the key behind it).
func (p Person) Generation(room int64, gen int32) (commitment, sig []byte) {
	commitment = make([]byte, 32)
	_, _ = rand.Read(commitment)
	return commitment, p.SignGeneration(room, gen, commitment)
}

// SignGeneration signs a generation's record as the core does.
func (p Person) SignGeneration(room int64, gen int32, commitment []byte) []byte {
	msg := []byte("hearth talk generation v1\x00")
	msg = binary.BigEndian.AppendUint64(msg, uint64(room))
	msg = binary.BigEndian.AppendUint32(msg, uint32(gen))
	msg = binary.BigEndian.AppendUint64(msg, uint64(p.User))
	msg = binary.BigEndian.AppendUint32(msg, uint32(p.Pgen))
	msg = append(msg, commitment...)
	return ed25519.Sign(p.Ed, msg)
}

// RoomContext is a room key wrap's context.
func RoomContext(room int64, gen int32) string {
	return "talk:" + strconv.FormatInt(room, 10) + ":gen:" + strconv.FormatInt(int64(gen), 10)
}
