package talk

import (
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
)

// What the server checks of Talk's formats without any key
// (docs/talk-format.md): layouts, and the signatures it has the public
// keys for. The Rust core (crypt/core talk.rs) makes these bytes; the
// vectors in crypt/vectors/talk.json hold the two to one format.

const (
	// BundleLen is a public bundle's length (HRTP, docs/encryption.md).
	BundleLen = 4 + 1 + 1216 + 32
	// bundleEd is where the Ed25519 key starts in a public bundle.
	bundleEd = 4 + 1 + 1216
	// SealedIdentityLen is a sealed identity's length (HRTI).
	SealedIdentityLen = 5 + 4 + 12 + 69 + 16
	// WrapLen is an X-Wing key wrap's length (HRTW).
	WrapLen = 4 + 1 + 32 + 1120 + 48
	// headLen is a message header's length; sigLen a signature's.
	headLen = 54
	sigLen  = 64
	// pad is the payload's block; maxPayload its largest size.
	pad        = 32
	maxPayload = 64 * 1024
	// MaxMessage is the largest sealed message.
	MaxMessage = headLen + maxPayload + pad + 16 + sigLen
	minMessage = headLen + pad + 16 + sigLen
)

// Message kinds (the header's byte 5).
const (
	KindMessage  = 1
	KindEdit     = 2
	KindDelete   = 3
	KindReaction = 4
	KindNotice   = 5
)

var (
	messageLabel    = []byte("hearth talk message v1\x00")
	generationLabel = []byte("hearth talk generation v1\x00")
)

// commitInfo is the HKDF info's label of a generation's commitment.
const commitInfo = "hearth talk room commit v1"

// Head is what the server reads of a sealed message's header.
type Head struct {
	Kind       int16
	Room       int64
	Generation int32
	Sender     int64
	SenderPgen int32
	Ref        int64
	Client     []byte
}

// ParseMessage checks a sealed message's layout and gives its header.
func ParseMessage(m []byte) (Head, bool) {
	n := len(m)
	if n < minMessage || n > MaxMessage || (n-headLen-16-sigLen)%pad != 0 || string(m[:4]) != "HRTM" || m[4] != 1 ||
		m[5] < KindMessage || m[5] > KindNotice {
		return Head{}, false
	}
	u64 := func(i int) int64 { return int64(binary.BigEndian.Uint64(m[i : i+8])) }
	u32 := func(i int) int32 { return int32(binary.BigEndian.Uint32(m[i : i+4])) }
	h := Head{Kind: int16(m[5]), Room: u64(6), Generation: u32(14), Sender: u64(18), SenderPgen: u32(26), Ref: u64(30), Client: m[38:54]}
	// Ids and generations are positive on this server; a header with the
	// top bit set names nothing here.
	if h.Room <= 0 || h.Sender <= 0 || h.Generation <= 0 || h.SenderPgen <= 0 || h.Ref < 0 {
		return Head{}, false
	}
	return h, true
}

// HeadOf reads the header of a message already stored (it was checked on
// receipt), for the senders of a page.
// A Standard room's message gives its header too (pgen 0: no signer).
func HeadOf(m []byte) Head {
	if IsPlain(m) {
		pl, _ := ParsePlain(m)
		return pl.Head
	}
	h, _ := ParseMessage(m)
	return h
}

// VerifyMessage checks a message's signature with its sender's public
// bundle.
func VerifyMessage(public, m []byte) bool {
	if len(public) != BundleLen || len(m) < minMessage {
		return false
	}
	msg := append(append([]byte{}, messageLabel...), m[:len(m)-sigLen]...)
	return ed25519.Verify(ed25519.PublicKey(public[bundleEd:]), msg, m[len(m)-sigLen:])
}

// VerifyGeneration checks a room key generation's signature by its
// creator.
func VerifyGeneration(creatorPublic []byte, room int64, gen int32, creator int64, creatorPgen int32, commitment, sig []byte) bool {
	if len(creatorPublic) != BundleLen || len(commitment) != 32 || len(sig) != sigLen {
		return false
	}
	msg := make([]byte, 0, len(generationLabel)+56)
	msg = append(msg, generationLabel...)
	msg = binary.BigEndian.AppendUint64(msg, uint64(room))
	msg = binary.BigEndian.AppendUint32(msg, uint32(gen))
	msg = binary.BigEndian.AppendUint64(msg, uint64(creator))
	msg = binary.BigEndian.AppendUint32(msg, uint32(creatorPgen))
	msg = append(msg, commitment...)
	return ed25519.Verify(ed25519.PublicKey(creatorPublic[bundleEd:]), msg, sig)
}

// Commitment is a room key generation's commitment (docs/talk-format.md,
// "Rooms and room keys"): HKDF-SHA-256 of the key with no salt, the info
// "hearth talk room commit v1", the room and the generation. The server
// uses it only to check a room's sealed copy before keeping it, so a
// broken device cannot leave keys a joiner's device would refuse.
func Commitment(roomKey []byte, room int64, gen int32) []byte {
	info := binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint64([]byte(commitInfo), uint64(room)), uint32(gen))
	c, err := hkdf.Key(sha256.New, roomKey, nil, string(info), 32)
	if err != nil {
		panic(err) // 32 bytes of SHA-256 HKDF never fails
	}
	return c
}

// WrapFor reports whether wrap has a key wrap's layout and names the
// fingerprint (hex) of the identity it must be for.
func WrapFor(wrap []byte, fingerprint string) bool {
	if len(wrap) != WrapLen || string(wrap[:4]) != "HRTW" || wrap[4] != 1 {
		return false
	}
	return hex.EncodeToString(wrap[5:37]) == fingerprint
}

// Fingerprint checks a public bundle's layout and gives its fingerprint.
func Fingerprint(public []byte) (string, bool) {
	if len(public) != BundleLen || string(public[:4]) != "HRTP" || public[4] != 1 {
		return "", false
	}
	// Whether the keys inside are valid points is the device's check (the
	// core parses them); the server only ever uses the Ed25519 half.
	fp := sha256.Sum256(public)
	return hex.EncodeToString(fp[:]), true
}

// SealedIdentityOK checks a sealed identity's layout and its generation.
func SealedIdentityOK(sealed []byte, pgen int32) bool {
	return len(sealed) == SealedIdentityLen && string(sealed[:4]) == "HRTI" && sealed[4] == 1 &&
		int32(binary.BigEndian.Uint32(sealed[5:9])) == pgen
}

// SignerKey is the Ed25519 half of a public bundle, what a device needs to
// check someone's messages.
func SignerKey(public []byte) []byte {
	if len(public) != BundleLen {
		return nil
	}
	return public[bundleEd:]
}
