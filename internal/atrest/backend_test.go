package atrest

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"

	"hearth/internal/sealstream"
	"hearth/internal/storage"
	"hearth/internal/storage/local"
	"hearth/internal/storage/storagetest"
)

// memKeys is a keyring in memory.
type memKeys struct {
	cur  map[string][sealstream.KeyIDLen]byte
	keys map[[sealstream.KeyIDLen]byte][]byte
}

func newMemKeys() *memKeys {
	return &memKeys{cur: map[string][sealstream.KeyIDLen]byte{}, keys: map[[sealstream.KeyIDLen]byte][]byte{}}
}

func (m *memKeys) Current(_ context.Context, owner string) ([sealstream.KeyIDLen]byte, []byte, error) {
	id, ok := m.cur[owner]
	if !ok {
		rand.Read(id[:])
		k := make([]byte, 32)
		rand.Read(k)
		m.cur[owner], m.keys[id] = id, k
	}
	return id, m.keys[id], nil
}

func (m *memKeys) ByID(_ context.Context, id [sealstream.KeyIDLen]byte) ([]byte, error) {
	k, ok := m.keys[id]
	if !ok {
		return nil, ErrNoKey
	}
	return k, nil
}

// prefixPolicy seals everything under one folder.
type prefixPolicy struct{ dir string }

func (p prefixPolicy) SealFor(_ context.Context, path string) (string, bool, error) {
	return "home:1", storage.Within(path, p.dir), nil
}
func (p prefixPolicy) MaySeal(context.Context, string) (bool, error) { return true, nil }

func newLocal(t *testing.T) storage.Backend {
	b, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The wrapper sealing everything must still meet the whole storage
// contract: callers above it cannot tell.
func TestContractSealingEverything(t *testing.T) {
	storagetest.Run(t, func(t *testing.T) storage.Backend {
		return Wrap(newLocal(t), newMemKeys(), prefixPolicy{dir: ""})
	})
}

func TestStoredSealedReadPlain(t *testing.T) {
	ctx := context.Background()
	base := newLocal(t)
	b := Wrap(base, newMemKeys(), prefixPolicy{dir: "secret"})
	b.exp = 12 // small chunks, so ranges cross chunks
	for _, d := range []string{"secret", "open"} {
		if err := b.MakeDir(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	plain := make([]byte, 3*4096+77)
	rand.Read(plain)
	for _, p := range []string{"secret/a.bin", "open/a.bin"} {
		info, err := b.Write(ctx, p, bytes.NewReader(plain), int64(len(plain)))
		if err != nil || info.Size != int64(len(plain)) {
			t.Fatalf("%s: %v %d", p, err, info.Size)
		}
	}
	raw, _ := base.Read(ctx, "secret/a.bin", 0, -1)
	stored, _ := io.ReadAll(raw)
	raw.Close()
	if !sealstream.IsSealed(stored) || bytes.Contains(stored, plain[:64]) {
		t.Fatal("the file under secret/ is not sealed on disk")
	}
	raw, _ = base.Read(ctx, "open/a.bin", 0, -1)
	stored, _ = io.ReadAll(raw)
	raw.Close()
	if !bytes.Equal(stored, plain) {
		t.Fatal("the file outside secret/ was changed")
	}
	// Sizes are plaintext sizes, in Stat and List.
	if i, _ := b.Stat(ctx, "secret/a.bin"); i.Size != int64(len(plain)) {
		t.Fatalf("stat size %d", i.Size)
	}
	if l, _ := b.List(ctx, "secret"); len(l) != 1 || l[0].Size != int64(len(plain)) {
		t.Fatalf("list %+v", l)
	}
	// Every range reads right.
	for _, rg := range [][2]int64{{0, 10}, {4090, 20}, {8192, 4096}, {12000, -1}, {int64(len(plain)) - 1, 5}, {int64(len(plain)), 3}} {
		r, err := b.Read(ctx, "secret/a.bin", rg[0], rg[1])
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		r.Close()
		end := int64(len(plain))
		if rg[1] >= 0 && rg[0]+rg[1] < end {
			end = rg[0] + rg[1]
		}
		if err != nil || !bytes.Equal(got, plain[min(rg[0], end):end]) {
			t.Fatalf("range %v: %v", rg, err)
		}
	}
	// A copy and a rename keep the sealed bytes and still read.
	if err := b.Copy(ctx, "secret/a.bin", "open/copy.bin"); err != nil {
		t.Fatal(err)
	}
	r, _ := b.Read(ctx, "open/copy.bin", 0, -1)
	got, _ := io.ReadAll(r)
	r.Close()
	if !bytes.Equal(got, plain) {
		t.Fatal("copied sealed file reads wrong")
	}
	// A damaged sealed file fails to read instead of giving garbage.
	stored[200] ^= 1
	raw2, _ := base.Read(ctx, "secret/a.bin", 0, -1)
	sealed, _ := io.ReadAll(raw2)
	raw2.Close()
	sealed[300] ^= 1
	if _, err := base.Write(ctx, "secret/a.bin", bytes.NewReader(sealed), int64(len(sealed))); err != nil {
		t.Fatal(err)
	}
	r, err := b.Read(ctx, "secret/a.bin", 0, -1)
	if err == nil {
		_, err = io.ReadAll(r)
		r.Close()
	}
	if err == nil {
		t.Fatal("damaged file read without error")
	}
}

// End-to-end files (sealed without a key block) pass through untouched,
// with their stored size.
func TestEndToEndPassesThrough(t *testing.T) {
	ctx := context.Background()
	base := newLocal(t)
	b := Wrap(base, newMemKeys(), prefixPolicy{dir: "nothing"})
	h, _ := sealstream.NewHeader(12, [16]byte{9})
	enc, _ := sealstream.Encrypt(strings.NewReader("only the device opens this"), h, bytes.Repeat([]byte{1}, 32))
	blob, _ := io.ReadAll(enc)
	if _, err := b.Write(ctx, "blob", bytes.NewReader(blob), int64(len(blob))); err != nil {
		t.Fatal(err)
	}
	if i, _ := b.Stat(ctx, "blob"); i.Size != int64(len(blob)) {
		t.Fatalf("size %d, stored %d", i.Size, len(blob))
	}
	for _, rg := range [][2]int64{{0, -1}, {3, 10}} {
		r, err := b.Read(ctx, "blob", rg[0], rg[1])
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(r)
		r.Close()
		end := int64(len(blob))
		if rg[1] >= 0 {
			end = rg[0] + rg[1]
		}
		if !bytes.Equal(got, blob[rg[0]:end]) {
			t.Fatalf("range %v changed", rg)
		}
	}
}

// BenchmarkList5000 is a folder of 5000 sealed files listed with plaintext
// sizes: cold (every header read) and warm (sizes cached).
func BenchmarkList5000(b *testing.B) {
	ctx := context.Background()
	base, err := local.New(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	w := Wrap(base, newMemKeys(), prefixPolicy{dir: ""})
	w.MakeDir(ctx, "d")
	for i := 0; i < 5000; i++ {
		body := strings.Repeat("x", 100+i%900)
		if _, err := w.Write(ctx, "d/f"+strconv.Itoa(i), strings.NewReader(body), int64(len(body))); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("plain-store", func(b *testing.B) {
		for b.Loop() {
			base.List(ctx, "d")
		}
	})
	b.Run("cold", func(b *testing.B) {
		for b.Loop() {
			w.sizes = map[string]int64{}
			w.List(ctx, "d")
		}
	})
	b.Run("warm", func(b *testing.B) {
		for b.Loop() {
			w.List(ctx, "d")
		}
	})
}

// TestWholeReadOfPlainLocalFileIsTheFile: a whole read of a file not
// sealed, from local disk, is the open file itself at its start (what
// ffmpeg in its jail is handed, preview.VideoFile); a sealed one is never
// handed over as stored, only its plaintext.
func TestWholeReadOfPlainLocalFileIsTheFile(t *testing.T) {
	ctx := context.Background()
	b := Wrap(newLocal(t), newMemKeys(), prefixPolicy{dir: "secret"})
	plain := []byte("a plain video's bytes, long enough to pass the magic")
	for _, d := range []string{"secret", "open"} {
		if err := b.MakeDir(ctx, d); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Write(ctx, d+"/v.mp4", bytes.NewReader(plain), int64(len(plain))); err != nil {
			t.Fatal(err)
		}
	}
	r, err := b.Read(ctx, "open/v.mp4", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	f, ok := r.(*os.File)
	if !ok {
		t.Fatalf("a plain local file came back as %T", r)
	}
	got, _ := io.ReadAll(f)
	f.Close()
	if !bytes.Equal(got, plain) {
		t.Fatalf("read %q", got)
	}
	r, err = b.Read(ctx, "secret/v.mp4", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.(*os.File); ok {
		t.Fatal("a sealed file was handed over as stored")
	}
	got, _ = io.ReadAll(r)
	r.Close()
	if !bytes.Equal(got, plain) {
		t.Fatalf("sealed read %q", got)
	}
}
