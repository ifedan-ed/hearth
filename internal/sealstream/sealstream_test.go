package sealstream

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"testing"
	"testing/iotest"
)

// seal makes a sealed file of plain with a fresh key; keyed adds the
// at-rest key block under ownerKey.
func seal(t testing.TB, plain []byte, exp uint8, keyed bool, ownerKey []byte) ([]byte, []byte) {
	t.Helper()
	fileKey := make([]byte, KeyLen)
	rand.Read(fileKey)
	var salt [16]byte
	rand.Read(salt[:])
	var h *Header
	var err error
	if keyed {
		var id [KeyIDLen]byte
		var nonce [12]byte
		rand.Read(id[:])
		rand.Read(nonce[:])
		h, err = NewKeyedHeader(exp, salt, id, ownerKey, fileKey, nonce)
	} else {
		h, err = NewHeader(exp, salt)
	}
	if err != nil {
		t.Fatal(err)
	}
	r, err := Encrypt(bytes.NewReader(plain), h, fileKey)
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(out)) != SealedSize(int64(len(plain)), exp, h.Len()) {
		t.Fatalf("sealed %d bytes, SealedSize says %d", len(out), SealedSize(int64(len(plain)), exp, h.Len()))
	}
	return out, fileKey
}

func open(sealed, fileKey []byte) ([]byte, error) {
	r, _, err := Decrypt(bytes.NewReader(sealed), func(*Header) ([]byte, error) { return fileKey, nil })
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

const c12 = 1 << 12

var sizes = []int{0, 1, c12 - 1, c12, c12 + 1, 2 * c12, 3*c12 + 5}

func TestRoundTrip(t *testing.T) {
	owner := random(KeyLen)
	for _, keyed := range []bool{false, true} {
		for _, n := range sizes {
			plain := random(n)
			sealed, key := seal(t, plain, 12, keyed, owner)
			got, err := open(sealed, key)
			if err != nil || !bytes.Equal(got, plain) {
				t.Fatalf("keyed %v size %d: %v", keyed, n, err)
			}
			// Read one byte at a time, as a slow network does.
			r, _, err := Decrypt(iotest.OneByteReader(bytes.NewReader(sealed)), func(*Header) ([]byte, error) { return key, nil })
			if err != nil {
				t.Fatal(err)
			}
			if got, err := io.ReadAll(iotest.OneByteReader(r)); err != nil || !bytes.Equal(got, plain) {
				t.Fatalf("one byte at a time, size %d: %v", n, err)
			}
			p, err := PlainSize(int64(len(sealed)), 12, map[bool]int64{false: HeaderLen, true: KeyedHeaderLen}[keyed])
			if err != nil || p != int64(n) {
				t.Fatalf("PlainSize %d: %d %v", n, p, err)
			}
		}
	}
}

func TestKeyBlock(t *testing.T) {
	owner := random(KeyLen)
	sealed, key := seal(t, []byte("hello"), 12, true, owner)
	h, err := ParseHeader(sealed)
	if err != nil {
		t.Fatal(err)
	}
	got, err := h.Unwrap(owner)
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("unwrap: %v", err)
	}
	if _, err := h.Unwrap(random(KeyLen)); !errors.Is(err, ErrOpen) {
		t.Fatalf("a wrong owner key opened the key block: %v", err)
	}
}

// Every single changed byte, anywhere, must make the file fail to open.
func TestTamper(t *testing.T) {
	owner := random(KeyLen)
	for _, keyed := range []bool{false, true} {
		plain := random(2*c12 + 7)
		sealed, key := seal(t, plain, 12, keyed, owner)
		for i := range sealed {
			bad := bytes.Clone(sealed)
			bad[i] ^= 0x01
			k := key
			if keyed {
				// Through the key block, as the server reads it.
				h, err := ParseHeader(bad)
				if err != nil {
					continue // a refused header is a refusal too
				}
				if k, err = h.Unwrap(owner); err != nil {
					continue
				}
			}
			if got, err := open(bad, k); err == nil {
				t.Fatalf("keyed %v: byte %d changed and it still opened (%d bytes)", keyed, i, len(got))
			}
		}
	}
}

func TestTruncateReorderExtend(t *testing.T) {
	plain := random(3*c12 + 5)
	sealed, key := seal(t, plain, 12, false, nil)
	chunk := c12 + TagLen
	cases := map[string][]byte{
		"last chunk dropped": sealed[:HeaderLen+3*chunk],
		"cut mid-chunk":      sealed[:len(sealed)-3],
		"header only":        sealed[:HeaderLen],
		"empty":              {},
		"extended":           append(bytes.Clone(sealed), 0),
		"chunk appended":     append(bytes.Clone(sealed), sealed[HeaderLen:HeaderLen+chunk]...),
	}
	swapped := bytes.Clone(sealed)
	copy(swapped[HeaderLen:], sealed[HeaderLen+chunk:HeaderLen+2*chunk])
	copy(swapped[HeaderLen+chunk:], sealed[HeaderLen:HeaderLen+chunk])
	cases["chunks swapped"] = swapped
	for name, bad := range cases {
		if _, err := open(bad, key); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
	// A file cut exactly after a full chunk whose flag says "more" fails;
	// one whose size is valid but whose chunks were re-sealed elsewhere
	// is covered by TestTamper.
	if _, err := open(sealed[:HeaderLen+chunk], key); err == nil {
		t.Error("first chunk alone opened")
	}
}

func TestRefusedHeaders(t *testing.T) {
	sealed, key := seal(t, []byte("x"), 12, false, nil)
	for name, edit := range map[string]func([]byte){
		"magic":    func(b []byte) { b[0] = 'X' },
		"version":  func(b []byte) { b[4] = 2 },
		"suite":    func(b []byte) { b[5] = 2 },
		"exp low":  func(b []byte) { b[6] = 11 },
		"exp high": func(b []byte) { b[6] = 25 },
		"flags":    func(b []byte) { b[7] = 2 },
	} {
		bad := bytes.Clone(sealed)
		edit(bad)
		if _, err := open(bad, key); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
	if _, err := open([]byte("plain text, not sealed at all"), key); !errors.Is(err, ErrNotSealed) {
		t.Errorf("plain text: %v", err)
	}
}

func TestRanges(t *testing.T) {
	owner := random(KeyLen)
	plain := random(3*c12 + 5)
	sealed, key := seal(t, plain, 12, true, owner)
	h, _ := ParseHeader(sealed)
	c, err := NewCipher(h, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, rg := range [][2]int64{{0, -1}, {0, 1}, {5, 10}, {c12 - 1, 2}, {c12, c12}, {c12 + 3, -1}, {3 * c12, 5}, {3*c12 + 4, 100}, {int64(len(plain)), 5}, {1, int64(len(plain)) - 2}} {
		r, err := RangeOf(h, int64(len(sealed)), rg[0], rg[1])
		if err != nil {
			t.Fatal(err)
		}
		end := int64(len(plain))
		if rg[1] >= 0 && rg[0]+rg[1] < end {
			end = rg[0] + rg[1]
		}
		var want []byte
		if rg[0] < int64(len(plain)) {
			want = plain[rg[0]:end]
		}
		got, err := io.ReadAll(DecryptRange(bytes.NewReader(sealed[r.Offset:r.Offset+r.Length]), c, r))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("range %v: %d bytes, want %d: %v", rg, len(got), len(want), err)
		}
	}
}

func TestSizes(t *testing.T) {
	for exp := uint8(12); exp <= 14; exp++ {
		valid := map[int64]bool{}
		for n := int64(0); n < 5<<exp; n++ {
			s := SealedSize(n, exp, HeaderLen)
			valid[s] = true
			if p, err := PlainSize(s, exp, HeaderLen); err != nil || p != n {
				t.Fatalf("exp %d n %d: %d %v", exp, n, p, err)
			}
		}
		for s := int64(0); s < 5<<exp; s++ {
			if _, err := PlainSize(s, exp, HeaderLen); (err == nil) != valid[s] {
				t.Fatalf("exp %d sealed size %d: accepted %v, valid %v", exp, s, err == nil, valid[s])
			}
		}
	}
}

// A source that fails half way fails the sealed reader too, so a storage
// write keeps the old file.
func TestSourceErrorPassesOn(t *testing.T) {
	h, _ := NewHeader(12, [16]byte{})
	boom := errors.New("boom")
	r, _ := Encrypt(io.MultiReader(bytes.NewReader(random(c12*2)), iotest.ErrReader(boom)), h, random(KeyLen))
	if _, err := io.ReadAll(r); !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
}

func FuzzDecrypt(f *testing.F) {
	key := bytes.Repeat([]byte{7}, KeyLen)
	h, _ := NewHeader(12, [16]byte{1})
	r, _ := Encrypt(bytes.NewReader([]byte("seed content")), h, key)
	good, _ := io.ReadAll(r)
	f.Add(good)
	f.Add(good[:30])
	f.Add([]byte("HRTH"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if h, err := ParseHeader(b); err == nil {
			_, _ = h.Unwrap(key)
			if r, err := RangeOf(h, int64(len(b)), 3, 10); err == nil && r.Offset+r.Length <= int64(len(b)) && r.Offset >= 0 {
				if c, err := NewCipher(h, key); err == nil {
					_, _ = io.ReadAll(DecryptRange(bytes.NewReader(b[r.Offset:r.Offset+r.Length]), c, r))
				}
			}
		}
		out, err := open(b, key)
		if err == nil && !bytes.Equal(b, good) && len(out) > 0 {
			// Only the real file may open under this key: anything else
			// opening means a forgery.
			t.Fatalf("forged input opened: %q", out)
		}
	})
}

func BenchmarkSeal(b *testing.B) {
	plain := random(64 << 20)
	h, _ := NewHeader(DefaultExp, [16]byte{})
	key := random(KeyLen)
	b.SetBytes(int64(len(plain)))
	for b.Loop() {
		r, _ := Encrypt(bytes.NewReader(plain), h, key)
		io.Copy(io.Discard, r)
	}
}

func BenchmarkOpen(b *testing.B) {
	plain := random(64 << 20)
	sealed, key := seal(b, plain, DefaultExp, false, nil)
	b.SetBytes(int64(len(plain)))
	for b.Loop() {
		r, _, _ := Decrypt(bytes.NewReader(sealed), func(*Header) ([]byte, error) { return key, nil })
		io.Copy(io.Discard, r)
	}
}
