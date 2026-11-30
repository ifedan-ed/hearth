// Package blocks is the chunker of block transfer (docs/sync-api.md
// section 21): content-defined chunking by the rules of `cdc1`, and the
// manifest that lists a file's chunks. It knows nothing of files, storage
// or the database; internal/files keeps manifests and builds files from
// chunks, and the sync engine (hearth-sync, crates/chunk) cuts with the
// same rules on the device.
//
// The rules are normative and fixed for ever under the name `cdc1`: the
// contract's 21.3, the reference docs/sync-blocks/cdc1.py and the vectors
// beside it say the same thing, and this package is right exactly when it
// reproduces every vector (cdc1_test.go). Never change a constant or the
// table here: other rules are another chunker with another name.
package blocks

import (
	"crypto/sha256"
	"encoding/binary"
)

// The constants of `cdc1` (21.3).
const (
	// Name is the chunker's name, carried in every manifest and in hello.
	Name = "cdc1"
	// Min is the shortest chunk, except a file's last.
	Min = 512 << 10
	// Normal is the length from which a cut is easier (normalised
	// chunking: fewer cuts before it, more after).
	Normal = 2 << 20
	// Max is the longest chunk.
	Max = 8 << 20
	// BitsSmall and BitsLarge are the zero top bits of the fingerprint a
	// cut needs below Normal and from Normal on.
	BitsSmall = 23
	BitsLarge = 19
	// Window is how many bytes the fingerprint depends on.
	Window = 64
)

// The masks of the top BitsSmall and BitsLarge bits: a cut is due where
// the fingerprint has none of them set.
const (
	maskSmall = uint64(1<<BitsSmall-1) << (64 - BitsSmall)
	maskLarge = uint64(1<<BitsLarge-1) << (64 - BitsLarge)
)

// gear is the table of 21.3: entry b is the first 8 bytes, big-endian, of
// SHA-256("hearth cdc1 gear" followed by the byte b). Derived at start
// rather than written out, so that it is checked by its rule (and by the
// vectors' table digest) instead of being copied.
var gear = func() (t [256]uint64) {
	for b := range t {
		s := sha256.Sum256(append([]byte("hearth cdc1 gear"), byte(b)))
		t[b] = binary.BigEndian.Uint64(s[:8])
	}
	return t
}()

// Cutter finds the cuts of a stream of bytes, fed in pieces of any size.
// It holds only the fingerprint and the length of the chunk being cut, so
// a file of any size is cut in constant memory.
//
// Why a cut needs no look ahead: the reference cuts a chunk of `rest`
// bytes left either where the fingerprint says, or at Max, or at the end
// of the file. A cut decided at length L depends only on the bytes up to
// L, and "the file ends first" is exactly the stream ending before a cut;
// "rest <= Min, the chunk is the rest" is the same as the stream ending
// before the first place a cut may fall. So a stream cut piece by piece
// gives the reference's chunks.
type Cutter struct {
	// n is the length of the chunk being cut so far; h its fingerprint,
	// fed from length Min-Window on (0 before).
	n int
	h uint64
}

// Next looks at p, the bytes that follow what was fed before. It answers
// how many bytes of p belong to the chunk being cut, and whether that
// chunk ends after them; when it does, the next call begins a new chunk
// with the rest of p. With cut false all of p was taken.
func (c *Cutter) Next(p []byte) (taken int, cut bool) {
	i := 0
	// Before Min-Window no byte counts: they are skipped, not hashed.
	if c.n < Min-Window {
		skip := min(Min-Window-c.n, len(p))
		c.n += skip
		i = skip
	}
	n, h := c.n, c.h
	// Each byte's test is made in the step that feeds it (n is then the
	// chunk's length with that byte), so where p ends never matters.
	// Up to Min-1 bytes no cut can fall: fed, not tested.
	for ; i < len(p) && n < Min-1; i++ {
		h = h<<1 + gear[p[i]]
		n++
	}
	// Lengths Min to Normal-1: the stricter test.
	for ; i < len(p) && n < Normal-1; i++ {
		h = h<<1 + gear[p[i]]
		n++
		if h&maskSmall == 0 {
			c.n, c.h = 0, 0
			return i + 1, true
		}
	}
	// Lengths Normal to Max: the looser test, and Max itself.
	for ; i < len(p) && n < Max; i++ {
		h = h<<1 + gear[p[i]]
		n++
		if h&maskLarge == 0 || n == Max {
			c.n, c.h = 0, 0
			return i + 1, true
		}
	}
	c.n, c.h = n, h
	return i, false
}
