package blocks

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"
)

// The chunker is held to the contract's vectors (docs/sync-blocks/
// vectors.json, written by the reference cdc1.py) and to the cross-check
// set (fuzz.json: inputs given by recipes, cut by the reference). The
// sync engine's Rust chunker (hearth-sync, crates/chunk) is held to the
// same two files, copied there byte for byte: that is the check that both
// sides cut at exactly the same places.

const mib = 1 << 20

// docs is the folder of the vectors.
func docs(t testing.TB) string {
	t.Helper()
	return filepath.Join("..", "..", "docs", "sync-blocks")
}

// stream is the contract's test stream (21.3).
func stream(n int) []byte {
	out := make([]byte, 0, n+32)
	var k [24]byte
	copy(k[:], "hearth cdc1 test")
	for i := uint64(0); len(out) < n; i++ {
		binary.LittleEndian.PutUint64(k[16:], i)
		s := sha256.Sum256(k[:])
		out = append(out, s[:]...)
	}
	return out[:n]
}

// changed is the first MiB of the stream with every byte inverted: the
// bytes the vectors overwrite and insert.
func changed(t []byte) []byte {
	out := make([]byte, mib)
	for i := range out {
		out[i] = t[i] ^ 0xff
	}
	return out
}

// digest is the vectors' manifestDigest: SHA-256 over each chunk's hash
// then its length as 8 bytes little-endian.
func digest(m Manifest) string {
	h := sha256.New()
	for i := range m.Sizes {
		h.Write(m.Hashes[i][:])
		var n [8]byte
		binary.LittleEndian.PutUint64(n[:], uint64(m.Sizes[i]))
		h.Write(n[:])
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func text(h [HashSize]byte) string { return "sha256:" + hex.EncodeToString(h[:]) }

type vector struct {
	Name           string         `json:"name"`
	Size           int            `json:"size"`
	Hash           string         `json:"hash"`
	Chunks         int            `json:"chunks"`
	Lengths        []int          `json:"lengths"`
	ManifestDigest string         `json:"manifestDigest"`
	FirstChunk     string         `json:"firstChunk"`
	LastChunk      string         `json:"lastChunk"`
	ChunksAlsoIn   map[string]int `json:"chunksAlsoIn"`
}

type vectorFile struct {
	Parameters map[string]int    `json:"parameters"`
	Gear       map[string]string `json:"gear"`
	Vectors    []vector          `json:"vectors"`
}

func readJSON(t *testing.T, name string, v any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(docs(t), name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatal(err)
	}
}

// TestGearAndParameters: the table by its rule and its digest, and the
// constants as the vectors state them.
func TestGearAndParameters(t *testing.T) {
	var f vectorFile
	readJSON(t, "vectors.json", &f)
	want := map[string]int{"min": Min, "normal": Normal, "max": Max, "bitsSmall": BitsSmall, "bitsLarge": BitsLarge, "window": Window}
	for k, v := range want {
		if f.Parameters[k] != v {
			t.Errorf("%s: %d, the vectors say %d", k, v, f.Parameters[k])
		}
	}
	table := sha256.New()
	for _, g := range gear {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], g)
		table.Write(b[:])
	}
	if got := hex.EncodeToString(table.Sum(nil)); got != f.Gear["tableSha256"] {
		t.Errorf("gear table digest %s, want %s", got, f.Gear["tableSha256"])
	}
	for _, i := range []int{0, 1, 255} {
		if got := fmt.Sprintf("%016x", gear[i]); got != f.Gear[fmt.Sprint(i)] {
			t.Errorf("gear[%d] = %s, want %s", i, got, f.Gear[fmt.Sprint(i)])
		}
	}
}

// TestVectors: every vector of the contract, cut whole and in pieces.
func TestVectors(t *testing.T) {
	var f vectorFile
	readJSON(t, "vectors.json", &f)
	base := stream(64 * mib)
	inputs := map[string][]byte{
		"stream-64m":           base,
		"empty":                {},
		"one-byte":             base[:1],
		"at-min":               base[:Min],
		"min-plus-one":         base[:Min+1],
		"first-chunk-exact":    base[:3019700],
		"first-chunk-plus-one": base[:3019701],
		"zeros-20m":            make([]byte, 20*mib),
		"overwrite-middle":     slices.Concat(base[:32*mib], changed(base), base[33*mib:]),
		"insert-quarter":       slices.Concat(base[:16*mib], changed(base), base[16*mib:]),
		"remove-start":         base[1000:],
	}
	var baseHashes map[[HashSize]byte]bool
	for _, v := range f.Vectors {
		data, ok := inputs[v.Name]
		if !ok {
			t.Fatalf("vector %s has no input here", v.Name)
		}
		m := check(t, v.Name, data, v.Size, v.Hash, v.Lengths, v.ManifestDigest)
		if len(m.Hashes) != v.Chunks {
			t.Errorf("%s: %d chunks, want %d", v.Name, len(m.Hashes), v.Chunks)
		}
		if v.Chunks > 0 && (text(m.Hashes[0]) != v.FirstChunk || text(m.Hashes[len(m.Hashes)-1]) != v.LastChunk) {
			t.Errorf("%s: first or last chunk's hash differs", v.Name)
		}
		if v.Name == "stream-64m" {
			baseHashes = map[[HashSize]byte]bool{}
			for _, h := range m.Hashes {
				baseHashes[h] = true
			}
		}
		if want, ok := v.ChunksAlsoIn["stream-64m"]; ok {
			common := map[[HashSize]byte]bool{}
			for _, h := range m.Hashes {
				if baseHashes[h] {
					common[h] = true
				}
			}
			if len(common) != want {
				t.Errorf("%s: %d chunks in common with stream-64m, want %d", v.Name, len(common), want)
			}
		}
	}
}

// check cuts data whole, then fed in random pieces and with Lengths, and
// holds each to the expected cuts and digests.
func check(t *testing.T, name string, data []byte, size int, whole string, lengths []int, dig string) Manifest {
	t.Helper()
	if len(data) != size {
		t.Fatalf("%s: input of %d bytes, want %d", name, len(data), size)
	}
	m, err := Cut(bytes.NewReader(data), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]int, len(m.Sizes))
	for i, n := range m.Sizes {
		got[i] = int(n)
	}
	if !slices.Equal(got, lengths) {
		t.Fatalf("%s: lengths %v, want %v", name, got, lengths)
	}
	if text(m.Hash) != whole || m.Size != int64(size) {
		t.Errorf("%s: whole %s of %d bytes, want %s of %d", name, text(m.Hash), m.Size, whole, size)
	}
	if d := digest(m); d != dig {
		t.Errorf("%s: manifest digest %s, want %s", name, d, dig)
	}
	if l := cutLengths(data); !slices.Equal(l, lengths) && !(len(l) == 0 && len(lengths) == 0) {
		t.Errorf("%s: Lengths %v, want %v", name, l, lengths)
	}
	// Fed in pieces of random sizes (1 byte to 3 MiB): the cuts depend on
	// the bytes alone, never on where a read ended.
	r := rand.New(rand.NewPCG(uint64(size), 7))
	b := NewBuilder()
	for at := 0; at < len(data); {
		n := min(len(data)-at, 1+r.IntN(3*mib))
		if r.IntN(4) == 0 {
			n = min(len(data)-at, 1+r.IntN(70))
		}
		b.Write(data[at : at+n])
		at += n
	}
	if pm := b.Manifest(); digest(pm) != dig || pm.Hash != m.Hash {
		t.Errorf("%s: cut in pieces differs from cut whole", name)
	}
	return m
}

// TestCrossCheck: the cross-check set, built from its recipes.
func TestCrossCheck(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(docs(t), "fuzz.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Cases []struct {
			Name           string            `json:"name"`
			Parts          []json.RawMessage `json:"parts"`
			Size           int               `json:"size"`
			Hash           string            `json:"hash"`
			Lengths        []int             `json:"lengths"`
			ManifestDigest string            `json:"manifestDigest"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Cases) < 64 {
		t.Fatalf("%d cases, want at least 64", len(f.Cases))
	}
	for _, c := range f.Cases {
		var data []byte
		for _, p := range c.Parts {
			part, err := recipePart(p)
			if err != nil {
				t.Fatalf("%s: %v", c.Name, err)
			}
			data = append(data, part...)
		}
		check(t, c.Name, data, c.Size, c.Hash, c.Lengths, c.ManifestDigest)
	}
}

// recipePart builds one part of a cross-check recipe, as cdc1.py's
// fuzz_part says: ["stream", n, seed], ["zeros", n], ["byte", n, value],
// ["repeat", n, period, seed], ["hex", n, digits] (n the digits' byte
// count, checked).
func recipePart(raw json.RawMessage) ([]byte, error) {
	var p []any
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	num := func(i int) int { return int(p[i].(float64)) }
	switch p[0] {
	case "stream":
		return fuzzStream(num(1), uint64(num(2))), nil
	case "zeros":
		return make([]byte, num(1)), nil
	case "byte":
		return bytes.Repeat([]byte{byte(num(2))}, num(1)), nil
	case "hex":
		// n is the length of the bytes the digits give, never more or
		// less: a recipe that says otherwise is wrong, not padded or cut.
		b, err := hex.DecodeString(p[2].(string))
		if err == nil && len(b) != num(1) {
			err = fmt.Errorf("hex part: %d bytes in the digits, n says %d", len(b), num(1))
		}
		return b, err
	case "repeat":
		unit := fuzzStream(num(2), uint64(num(3)))
		return bytes.Repeat(unit, num(1)/len(unit)+1)[:num(1)], nil
	}
	return nil, fmt.Errorf("unknown part %v", p[0])
}

// TestRecipeHex: a hex part's n is the byte count of its digits; a
// recipe that says another is refused, as cdc1.py's fuzz_part refuses it.
func TestRecipeHex(t *testing.T) {
	if b, err := recipePart(json.RawMessage(`["hex", 2, "abcd"]`)); err != nil || !bytes.Equal(b, []byte{0xab, 0xcd}) {
		t.Fatalf("two bytes: %x %v", b, err)
	}
	for _, p := range []string{`["hex", 3, "abcd"]`, `["hex", 1, "abcd"]`, `["hex", 0, "abcd"]`} {
		if _, err := recipePart(json.RawMessage(p)); err == nil {
			t.Errorf("%s: not refused", p)
		}
	}
}

// fuzzStream is n bytes of SHA-256("hearth cdc1 fuzz" + seed + k), seed
// and k 8 bytes little-endian each.
func fuzzStream(n int, seed uint64) []byte {
	out := make([]byte, 0, n+32)
	var k [32]byte
	copy(k[:], "hearth cdc1 fuzz")
	binary.LittleEndian.PutUint64(k[16:], seed)
	for i := uint64(0); len(out) < n; i++ {
		binary.LittleEndian.PutUint64(k[24:], i)
		s := sha256.Sum256(k[:])
		out = append(out, s[:]...)
	}
	return out[:n]
}

// TestManifestCheck: the rules of 21.4 and the sizes that travel.
func TestManifestCheck(t *testing.T) {
	ok := Manifest{Size: Max + Min + 1, Sizes: []uint32{Max, Min, 1}, Hashes: [][HashSize]byte{{1}, {2}, {3}}}
	if err := ok.Check(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]Manifest{
		"lengths": {Size: ok.Size, Sizes: ok.Sizes, Hashes: ok.Hashes[:2]},
		"small":   {Size: Max, Sizes: []uint32{Max}, Hashes: make([][HashSize]byte, 1)},
		"size":    {Size: Max + Min + 1, Sizes: []uint32{Max, 1, Min}, Hashes: make([][HashSize]byte, 3)},
		"total":   {Size: Max + Min + 2, Sizes: ok.Sizes, Hashes: ok.Hashes},
		"chunks":  {Size: ok.Size, Sizes: make([]uint32, ChunksMax+1), Hashes: make([][HashSize]byte, ChunksMax+1)},
	}
	for want, m := range cases {
		err := m.Check()
		var inv *ErrInvalid
		if !errors.As(err, &inv) || inv.Reason != want {
			t.Errorf("%s: %v", want, err)
		}
	}
	// One hash with two lengths names two different chunks: refused. The
	// same hash with the same length twice is a repeat: fine.
	twice := Manifest{Size: 2*Max + 1, Sizes: []uint32{Max, Max, 1}, Hashes: [][HashSize]byte{{1}, {1}, {2}}}
	if err := twice.Check(); err != nil {
		t.Errorf("a chunk named twice: %v", err)
	}
	two := Manifest{Size: Max + Min + 1, Sizes: []uint32{Max, Min, 1}, Hashes: [][HashSize]byte{{1}, {1}, {2}}}
	var inv *ErrInvalid
	if err := two.Check(); !errors.As(err, &inv) || inv.Reason != "size" {
		t.Errorf("one hash with two lengths: %v", err)
	}
	over := Manifest{Size: MinFile, Sizes: []uint32{Max + 1}, Hashes: make([][HashSize]byte, 1)}
	if over.Check() == nil {
		t.Error("a chunk over Max passed")
	}
	got, err := Unpack(ok.Size, make([]byte, 32), ok.PackHashes(), ok.PackSizes())
	if err != nil || !slices.Equal(got.Sizes, ok.Sizes) {
		t.Fatalf("unpack: %v %v", got.Sizes, err)
	}
	if ok.Offset(0) != 0 || ok.Offset(1) != Max || ok.Offset(2) != Max+Min {
		t.Errorf("offsets %d %d %d", ok.Offset(0), ok.Offset(1), ok.Offset(2))
	}
}

// BenchmarkCut is the chunker's speed: cutting and hashing every chunk and
// the whole (the server's job and build), and the cuts alone.
func BenchmarkCut(b *testing.B) {
	data := stream(256 * mib)
	b.Run("manifest", func(b *testing.B) {
		b.SetBytes(int64(len(data)))
		buf := make([]byte, 1<<20)
		for b.Loop() {
			if _, err := Cut(bytes.NewReader(data), buf); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("cuts", func(b *testing.B) {
		b.SetBytes(int64(len(data)))
		for b.Loop() {
			_ = cutLengths(data)
		}
	})
	b.Run("sha256", func(b *testing.B) {
		b.SetBytes(int64(len(data)))
		for b.Loop() {
			_ = sha256.Sum256(data)
		}
	})
}

// TestCutLargeFile measures cutting and hashing a large file from disk,
// as the server's cutting job and a device do it: megabytes a second and
// the process's peak memory (docs/performance.md records the figures;
// budget: at least 400 MB/s a core, under 32 MiB for the cutting). It
// runs only when BLOCKS_LARGE_DIR names a folder on disk to put the file
// in (BLOCKS_LARGE_GIB sets its size, 1 by default).
func TestCutLargeFile(t *testing.T) {
	dir := os.Getenv("BLOCKS_LARGE_DIR")
	if dir == "" {
		t.Skip("BLOCKS_LARGE_DIR not set")
	}
	gib := 1
	if s := os.Getenv("BLOCKS_LARGE_GIB"); s != "" {
		if _, err := fmt.Sscan(s, &gib); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "blocks-large.bin")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	// Noise written in pieces, so the file's bytes are never all in
	// memory: what is measured below is the cutting alone.
	piece := make([]byte, 4*mib)
	src := rand.NewChaCha8([32]byte{7})
	for range gib * 256 {
		_, _ = src.Read(piece)
		if _, err := f.Write(piece); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	piece = nil
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	for _, pass := range []string{"first read", "cached"} {
		in, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		m, err := Cut(in, nil)
		took := time.Since(start)
		in.Close()
		if err != nil || m.Size != int64(gib)<<30 {
			t.Fatalf("cut: %d bytes, %v", m.Size, err)
		}
		var after runtime.MemStats
		runtime.ReadMemStats(&after)
		t.Logf("%s: %d GiB in %v: %.0f MB/s, %d chunks (%.2f MiB on average), heap in use %.1f MiB (before: %.1f MiB), peak resident %s",
			pass, gib, took.Round(time.Millisecond), float64(m.Size)/1e6/took.Seconds(), len(m.Sizes), float64(m.Size)/float64(len(m.Sizes))/mib,
			float64(after.HeapInuse)/mib, float64(before.HeapInuse)/mib, peakResident())
	}
}

// peakResident is the process's peak resident memory, as the kernel
// counts it ("" where /proc does not say).
func peakResident() string {
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return ""
	}
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if rest, ok := bytes.CutPrefix(line, []byte("VmHWM:")); ok {
			return string(bytes.TrimSpace(rest))
		}
	}
	return ""
}

// cutLengths are the lengths of data's chunks, in order: the cuts alone,
// without hashing (the tests' and the benchmark's look at the cutter).
func cutLengths(data []byte) []int {
	var out []int
	var c Cutter
	n := 0
	for len(data) > 0 {
		taken, cut := c.Next(data)
		n += taken
		if cut {
			out = append(out, n)
			n = 0
		}
		data = data[taken:]
	}
	if n > 0 {
		out = append(out, n)
	}
	return out
}

// TestCutEdges: the cross-check set's last six cases pin the rules' own
// edges, which no random input reaches: a window of 64 bytes that forces a
// cut, ending at exactly MIN, MIN-1, NORMAL-1, NORMAL and MAX-1 (cdc1.py
// says how they are made). What the reference cut there is in fuzz.json;
// this says what each must be, so that a regenerated file cannot move
// them, and feeds each a byte at a time and split at every edge.
func TestCutEdges(t *testing.T) {
	var f struct {
		Cases []struct {
			Name    string            `json:"name"`
			Parts   []json.RawMessage `json:"parts"`
			Lengths []int             `json:"lengths"`
		} `json:"cases"`
	}
	readJSON(t, "fuzz.json", &f)
	if len(f.Cases) != 70 {
		t.Fatalf("%d cases, want 70 (64 and the six edges)", len(f.Cases))
	}
	// The first chunk each edge case must have, or (0) only that it must
	// not be the length the window ends at.
	want := []struct{ first, never int }{{first: Min}, {never: Min - 1}, {first: Normal - 1}, {never: Normal - 1}, {first: Normal}, {first: Max - 1}}
	for i, w := range want {
		c := f.Cases[64+i]
		var data []byte
		for _, p := range c.Parts {
			part, err := recipePart(p)
			if err != nil {
				t.Fatal(err)
			}
			data = append(data, part...)
		}
		if w.first != 0 && c.Lengths[0] != w.first || w.never != 0 && c.Lengths[0] <= w.never {
			t.Errorf("%s: the reference's first chunk is %d (want %d, never %d)", c.Name, c.Lengths[0], w.first, w.never)
		}
		if got := cutLengths(data); !slices.Equal(got, c.Lengths) {
			t.Errorf("%s: cut whole %v, want %v", c.Name, got, c.Lengths)
		}
		// A byte at a time around every edge, in large pieces between.
		var cut Cutter
		var got []int
		n := 0
		feed := func(p []byte) {
			for len(p) > 0 {
				taken, ended := cut.Next(p)
				n += taken
				if ended {
					got = append(got, n)
					n = 0
				}
				p = p[taken:]
			}
		}
		near := func(at int) bool {
			for _, e := range []int{Min - Window, Min, Normal, Max} {
				if at%Max >= e-70 && at%Max <= e+70 {
					return true
				}
			}
			return false
		}
		for at := 0; at < len(data); {
			step := 1
			if !near(at) {
				for step < 4096 && at+step < len(data) && !near(at+step) {
					step++
				}
			}
			feed(data[at : at+step])
			at += step
		}
		if n > 0 {
			got = append(got, n)
		}
		if !slices.Equal(got, c.Lengths) {
			t.Errorf("%s: fed a byte at a time at the edges %v, want %v", c.Name, got, c.Lengths)
		}
		// Split exactly at each edge of the first chunk.
		for _, split := range []int{Min - Window, Min - 1, Min, Normal - 1, Normal, Max - 1, Max} {
			if split >= len(data) {
				continue
			}
			b := NewBuilder()
			_, _ = b.Write(data[:split])
			_, _ = b.Write(data[split:])
			m := b.Manifest()
			sizes := make([]int, len(m.Sizes))
			for k, s := range m.Sizes {
				sizes[k] = int(s)
			}
			if !slices.Equal(sizes, c.Lengths) {
				t.Errorf("%s: split at %d: %v, want %v", c.Name, split, sizes, c.Lengths)
			}
		}
	}
}
