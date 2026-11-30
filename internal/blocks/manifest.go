package blocks

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"hash"
	"io"
)

// The limits of block transfer the server announces in hello (21.2).
const (
	// MinFile: smaller files have no manifest and travel whole.
	MinFile = Max + 1
	// ChunksMax is the most chunks a manifest may hold.
	ChunksMax = 100000
	// SourcesMax is the most other mounts a block upload may name (21.5).
	SourcesMax = 8
)

// HashSize is the size of a chunk's hash (SHA-256).
const HashSize = sha256.Size

// Manifest is a file's chunks in order (21.4): Sizes[i] and Hashes[i]
// describe chunk i, which begins where the chunks before it end. Size and
// Hash are the whole file's.
type Manifest struct {
	Size   int64
	Hash   [HashSize]byte
	Hashes [][HashSize]byte
	Sizes  []uint32
}

// ErrInvalid is a manifest that breaks a rule of 21.4; Reason says which,
// for `manifest_invalid`'s details.
type ErrInvalid struct{ Reason string }

func (e *ErrInvalid) Error() string { return "blocks: manifest invalid: " + e.Reason }

// Check refuses a manifest that breaks a rule of 21.4 or describes a file
// that does not travel by blocks (smaller than MinFile). It checks the
// shape only: whether the chunks are the bytes' is known only when the
// bytes are there.
func (m Manifest) Check() error {
	bad := func(r string) error { return &ErrInvalid{Reason: r} }
	switch {
	case len(m.Hashes) != len(m.Sizes):
		return bad("lengths")
	case len(m.Sizes) > ChunksMax:
		return bad("chunks")
	case m.Size < MinFile:
		return bad("small")
	}
	var total int64
	// One hash names one chunk: the same hash with two lengths cannot be
	// (and a session stores a chunk once for every place of its hash).
	sizeOf := make(map[[HashSize]byte]uint32, len(m.Sizes))
	for i, n := range m.Sizes {
		if n < 1 || n > Max || n < Min && i < len(m.Sizes)-1 {
			return bad("size")
		}
		if was, ok := sizeOf[m.Hashes[i]]; ok && was != n {
			return bad("size")
		}
		sizeOf[m.Hashes[i]] = n
		total += int64(n)
	}
	if total != m.Size {
		return bad("total")
	}
	return nil
}

// Offset is where chunk i begins.
func (m Manifest) Offset(i int) int64 {
	var at int64
	for _, n := range m.Sizes[:i] {
		at += int64(n)
	}
	return at
}

// PackHashes and PackSizes are the manifest's lists as stored: the hashes
// one after another, the sizes as 4 bytes big-endian each. A manifest of
// 100,000 chunks is 3.6 MB this way, against about 9 MB of JSON.
func (m Manifest) PackHashes() []byte {
	out := make([]byte, 0, len(m.Hashes)*HashSize)
	for _, h := range m.Hashes {
		out = append(out, h[:]...)
	}
	return out
}

func (m Manifest) PackSizes() []byte {
	out := make([]byte, 4*len(m.Sizes))
	for i, n := range m.Sizes {
		binary.BigEndian.PutUint32(out[4*i:], n)
	}
	return out
}

// Unpack is the manifest stored as PackHashes and PackSizes give it.
func Unpack(size int64, whole, hashes, sizes []byte) (Manifest, error) {
	if len(hashes)%HashSize != 0 || len(sizes)%4 != 0 || len(hashes)/HashSize != len(sizes)/4 || len(whole) != HashSize {
		return Manifest{}, errors.New("blocks: a stored manifest is damaged")
	}
	m := Manifest{Size: size, Hashes: make([][HashSize]byte, len(sizes)/4), Sizes: make([]uint32, len(sizes)/4)}
	copy(m.Hash[:], whole)
	for i := range m.Sizes {
		copy(m.Hashes[i][:], hashes[i*HashSize:])
		m.Sizes[i] = binary.BigEndian.Uint32(sizes[4*i:])
	}
	return m, nil
}

// Builder cuts the bytes written to it and hashes every chunk and the
// whole as they pass: written once, the bytes give the manifest. It holds
// no chunk in memory, only two running hashes and the cutter.
type Builder struct {
	cut   Cutter
	chunk hash.Hash
	whole hash.Hash
	// pending is the length of the chunk being hashed.
	pending int
	m       Manifest
}

// NewBuilder is a Builder for one stream.
func NewBuilder() *Builder { return &Builder{chunk: sha256.New(), whole: sha256.New()} }

// Write feeds p; it never fails.
func (b *Builder) Write(p []byte) (int, error) {
	n := len(p)
	b.whole.Write(p)
	for len(p) > 0 {
		taken, cut := b.cut.Next(p)
		b.chunk.Write(p[:taken])
		b.pending += taken
		if cut {
			b.end(b.pending)
		}
		p = p[taken:]
	}
	return n, nil
}

// end closes the chunk being hashed, of length n.
func (b *Builder) end(n int) {
	var h [HashSize]byte
	b.chunk.Sum(h[:0])
	b.chunk.Reset()
	b.m.Hashes = append(b.m.Hashes, h)
	b.m.Sizes = append(b.m.Sizes, uint32(n))
	b.m.Size += int64(n)
	b.pending = 0
}

// Chunks is how many chunks have ended so far (the one being cut not
// counted): a reader that must not hold more than ChunksMax stops by it.
func (b *Builder) Chunks() int { return len(b.m.Sizes) }

// Manifest ends the stream and gives its manifest.
func (b *Builder) Manifest() Manifest {
	if b.pending > 0 {
		b.end(b.pending)
	}
	b.whole.Sum(b.m.Hash[:0])
	return b.m
}

// Cut reads r to its end and gives the manifest of its bytes. buf is the
// read buffer (nil: 1 MiB): its size is all the memory cutting takes
// beyond the manifest itself.
func Cut(r io.Reader, buf []byte) (Manifest, error) {
	if buf == nil {
		buf = make([]byte, 1<<20)
	}
	b := NewBuilder()
	if _, err := io.CopyBuffer(b, r, buf); err != nil {
		return Manifest{}, err
	}
	return b.Manifest(), nil
}
