package talk_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	"hearth/internal/talk"
	"hearth/internal/talk/talktest"
)

// vector is crypt/vectors/talk.json's one case, written by the Rust core.
type vector struct {
	AlicePublic, AlicePrivate, BobPublic       string
	SealedIdentity, BobWrap                    string
	Commitment, GenerationSignature, RoomKey   string
	ClientID, Payload, Message, CredentialHash string
	Room, Generation, User, Pgen               int64
}

func readVector(t *testing.T) vector {
	t.Helper()
	raw, err := os.ReadFile("../../crypt/vectors/talk.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct{ Vectors []vector }
	if err := json.Unmarshal(raw, &f); err != nil || len(f.Vectors) != 1 {
		t.Fatalf("talk.json: %v", err)
	}
	return f.Vectors[0]
}

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestTalkVectors holds the server's checks, and the tests' Go writer, to
// the bytes the Rust core makes.
func TestTalkVectors(t *testing.T) {
	v := readVector(t)
	alice, bob, msg := unhex(t, v.AlicePublic), unhex(t, v.BobPublic), unhex(t, v.Message)
	h, ok := talk.ParseMessage(msg)
	if !ok || h.Room != v.Room || h.Sender != v.User || h.SenderPgen != int32(v.Pgen) || h.Generation != int32(v.Generation) ||
		h.Kind != talk.KindMessage || !bytes.Equal(h.Client, unhex(t, v.ClientID)) {
		t.Fatalf("header: %+v %v", h, ok)
	}
	if !talk.VerifyMessage(alice, msg) || talk.VerifyMessage(bob, msg) {
		t.Fatal("the message's signature: Alice's must hold, Bob's must not")
	}
	if !talk.VerifyGeneration(alice, v.Room, int32(v.Generation), v.User, int32(v.Pgen), unhex(t, v.Commitment), unhex(t, v.GenerationSignature)) {
		t.Fatal("the generation's signature")
	}
	// The server's commitment (checking a room's sealed copy) is the core's.
	if got := hex.EncodeToString(talk.Commitment(unhex(t, v.RoomKey), v.Room, int32(v.Generation))); got != v.Commitment {
		t.Fatalf("commitment %s, the core's %s", got, v.Commitment)
	}
	if talk.VerifyGeneration(alice, v.Room+1, int32(v.Generation), v.User, int32(v.Pgen), unhex(t, v.Commitment), unhex(t, v.GenerationSignature)) {
		t.Fatal("a generation's signature held for another room")
	}
	bobFP, _ := talk.Fingerprint(bob)
	aliceFP, _ := talk.Fingerprint(alice)
	if !talk.WrapFor(unhex(t, v.BobWrap), bobFP) || talk.WrapFor(unhex(t, v.BobWrap), aliceFP) {
		t.Fatal("the wrap names Bob, not Alice")
	}
	if !talk.SealedIdentityOK(unhex(t, v.SealedIdentity), 1) || talk.SealedIdentityOK(unhex(t, v.SealedIdentity), 2) {
		t.Fatal("the sealed identity's layout and generation")
	}
	// The Go writer makes the same bytes as the core, given the same key
	// and client id (Ed25519 and the derivation are deterministic).
	priv := unhex(t, v.AlicePrivate)
	p := talktest.FromSeed(v.User, priv[37:69], alice[5:5+1216])
	if !bytes.Equal(p.Public, alice) {
		t.Fatal("the Go writer's bundle differs")
	}
	got := p.Seal(unhex(t, v.RoomKey), talktest.Head{Kind: 1, Room: v.Room, Generation: int32(v.Generation), Client: unhex(t, v.ClientID)}, []byte(v.Payload))
	if !bytes.Equal(got, msg) {
		t.Fatal("the Go writer's message differs from the core's")
	}
	if plain, ok := talktest.Open(unhex(t, v.RoomKey), msg); !ok || string(plain) != v.Payload {
		t.Fatalf("opened %q", plain)
	}
}

// TestTalkParseRefuses: every damaged layout is refused before anything
// else is read.
func TestTalkParseRefuses(t *testing.T) {
	v := readVector(t)
	msg := unhex(t, v.Message)
	for name, m := range map[string][]byte{
		"short":         msg[:100],
		"not a block":   append(append([]byte{}, msg...), 0),
		"magic":         append([]byte("HRTX"), msg[4:]...),
		"version":       append(append([]byte("HRTM"), 2), msg[5:]...),
		"kind 0":        append(append([]byte("HRTM\x01"), 0), msg[6:]...),
		"kind too high": append(append([]byte("HRTM\x01"), 9), msg[6:]...),
		"too long":      make([]byte, talk.MaxMessage+32),
	} {
		if _, ok := talk.ParseMessage(m); ok {
			t.Errorf("%s: accepted", name)
		}
	}
	// A body changed by one byte keeps its layout but not its signature.
	bad := append([]byte{}, msg...)
	bad[60] ^= 1
	if !func() bool { _, ok := talk.ParseMessage(bad); return ok }() || talk.VerifyMessage(unhex(t, v.AlicePublic), bad) {
		t.Fatal("a changed body")
	}
}
