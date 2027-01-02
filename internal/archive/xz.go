package archive

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"hash"
	"hash/crc32"
	"hash/crc64"
	"io"

	"github.com/ulikunitz/xz/lzma"
)

// The xz container, read here around ulikunitz/xz's LZMA2 decoder rather
// than with its xz reader, which sizes its dictionary from the file with
// no limit (up to 4 GB). Each block's dictionary is read from its header
// and refused above the cap before anything is allocated.
//
// The format (tukaani.org/xz/xz-file-format.txt): streams, each a 12-byte
// header, blocks, an index and a 12-byte footer, with zero padding between
// streams. A block is a header (its filters, with LZMA2's dictionary), the
// LZMA2 data, padding to four bytes and the check of what it decodes to
// (none, CRC-32, CRC-64 or SHA-256). Only LZMA2 alone is read, which is
// what xz and tar write; a branch filter (BCJ) or delta before it is
// refused as unsupported.

var (
	xzMagic   = []byte{0xfd, '7', 'z', 'X', 'Z', 0}
	xzCRC64   = crc64.MakeTable(crc64.ECMA)
	xzFooter  = []byte{'Y', 'Z'}
	errXZDone = errors.New("xz: end")
)

// How much memory an archive's blocks may ask for, one after the other:
// dictsFree, and dictsPerByte for every byte unpacked (8 KB blocks with
// xz's usual 8 MB dictionary).
const (
	dictsFree    = 64 << 30
	dictsPerByte = 1024
)

// counting is the reader under the decoder: it counts bytes (blocks and
// the index are padded to four from where they start) and, while sum is
// set, hashes them (the index's CRC).
type counting struct {
	br  *bufio.Reader
	n   int64
	sum hash.Hash32
}

func (c *counting) Read(p []byte) (int, error) {
	n, err := c.br.Read(p)
	c.n += int64(n)
	if c.sum != nil {
		c.sum.Write(p[:n])
	}
	return n, err
}

func (c *counting) ReadByte() (byte, error) {
	b, err := c.br.ReadByte()
	if err == nil {
		c.n++
		if c.sum != nil {
			c.sum.Write([]byte{b})
		}
	}
	return b, err
}

func (c *counting) full(p []byte) error {
	_, err := io.ReadFull(c, p)
	if err != nil {
		return ErrDamaged
	}
	return nil
}

// varint is xz's multibyte integer: seven bits a byte, at most nine.
func (c *counting) varint() (uint64, error) {
	var v uint64
	for i := 0; i < 9; i++ {
		b, err := c.ReadByte()
		if err != nil {
			return 0, ErrDamaged
		}
		v |= uint64(b&0x7f) << (7 * i)
		if b&0x80 == 0 {
			return v, nil
		}
	}
	return 0, ErrDamaged
}

type xzReader struct {
	c       *counting
	maxDict int64
	watch   func() error // Options.Check
	out     int64        // bytes unpacked so far
	dicts   int64        // the blocks' dictionaries so far, together
	streams int
	flags   [2]byte // the stream's flags: its check kind in the second
	block   io.Reader
	start   int64 // where the block's header began
	check   hash.Hash
}

func newXZReader(br *bufio.Reader, opt Options) (*xzReader, error) {
	x := &xzReader{c: &counting{br: br}, maxDict: opt.maxDictionary(), watch: opt.Check}
	if err := x.streamHeader(); err != nil {
		if errors.Is(err, errXZDone) {
			return nil, ErrDamaged
		}
		return nil, err
	}
	return x, nil
}

func (x *xzReader) Read(p []byte) (int, error) {
	for {
		if x.block != nil {
			n, err := x.block.Read(p)
			x.check.Write(p[:n])
			x.out += int64(n)
			if errors.Is(err, io.EOF) {
				x.block = nil
				if err := x.endBlock(); err != nil {
					return n, err
				}
				if n > 0 {
					return n, nil
				}
				continue
			}
			if err != nil {
				return n, damaged(err)
			}
			return n, nil
		}
		if x.watch != nil { // blocks that hold nothing never leave this loop
			if err := x.watch(); err != nil {
				return 0, err
			}
		}
		b, err := x.c.ReadByte()
		if err != nil {
			return 0, ErrDamaged
		}
		if b != 0 {
			if err := x.startBlock(b); err != nil {
				return 0, err
			}
			continue
		}
		// The index, then the footer, then perhaps another stream.
		if err := x.index(); err != nil {
			return 0, err
		}
		if err := x.streamHeader(); err != nil {
			if errors.Is(err, errXZDone) {
				return 0, io.EOF
			}
			return 0, err
		}
	}
}

// streamHeader reads the next stream's header, stepping over the zero
// padding before it; errXZDone at the end of the input after a stream.
func (x *xzReader) streamHeader() error {
	head := make([]byte, 12)
	for {
		n, err := io.ReadFull(x.c, head[:4])
		if n == 0 && errors.Is(err, io.EOF) && x.streams > 0 {
			return errXZDone
		}
		if err != nil {
			return ErrDamaged
		}
		if x.streams > 0 && bytes.Equal(head[:4], []byte{0, 0, 0, 0}) {
			continue // stream padding
		}
		break
	}
	if err := x.c.full(head[4:]); err != nil {
		return err
	}
	if !bytes.Equal(head[:6], xzMagic) || crc32.ChecksumIEEE(head[6:8]) != binary.LittleEndian.Uint32(head[8:]) || head[6] != 0 {
		return ErrDamaged
	}
	x.flags = [2]byte{head[6], head[7]}
	switch head[7] {
	case 0, 1, 4, 10: // none, CRC-32, CRC-64, SHA-256
	default:
		return ErrUnsupported
	}
	x.streams++
	return nil
}

// newCheck is a hash for the stream's check kind (nil for none).
func (x *xzReader) newCheck() hash.Hash {
	switch x.flags[1] {
	case 1:
		return crc32.NewIEEE()
	case 4:
		return crc64.New(xzCRC64)
	case 10:
		return sha256.New()
	}
	return nopHash{}
}

// startBlock reads a block's header (its first byte, first) and starts
// its LZMA2 decoder with the dictionary it names, if under the cap.
func (x *xzReader) startBlock(first byte) error {
	x.start = x.c.n - 1
	size := (int(first) + 1) * 4
	head := make([]byte, size)
	head[0] = first
	if err := x.c.full(head[1:]); err != nil {
		return err
	}
	if crc32.ChecksumIEEE(head[:size-4]) != binary.LittleEndian.Uint32(head[size-4:]) {
		return ErrDamaged
	}
	flags := head[1]
	if flags&0x3c != 0 {
		return ErrUnsupported
	}
	hr := &counting{br: bufio.NewReader(bytes.NewReader(head[2 : size-4]))}
	if flags&0x40 != 0 { // compressed size
		if _, err := hr.varint(); err != nil {
			return err
		}
	}
	if flags&0x80 != 0 { // uncompressed size
		if _, err := hr.varint(); err != nil {
			return err
		}
	}
	if flags&3 != 0 { // more than one filter
		return ErrUnsupported
	}
	id, err := hr.varint()
	if err != nil {
		return err
	}
	props, err := hr.varint()
	if err != nil {
		return err
	}
	if id != 0x21 || props != 1 {
		return ErrUnsupported
	}
	code, err := hr.ReadByte()
	if err != nil {
		return ErrDamaged
	}
	dict, err := lzma.DecodeDictCap(code)
	if err != nil {
		return ErrDamaged
	}
	if dict > x.maxDict {
		return ErrDictionary
	}
	dict = max(dict, lzma.MinDictCap)
	// Every block gets a dictionary of its own, made and cleared: 16 bytes
	// of archive can ask for 256 MB, again and again. What real tools
	// write, however small their blocks, unpacks to more than this.
	if x.dicts += dict; x.dicts > dictsFree+dictsPerByte*x.out {
		return ErrDictionary
	}
	dec, err := lzma.Reader2Config{DictCap: int(dict)}.NewReader2(x.c)
	if err != nil {
		return ErrDamaged
	}
	x.block, x.check = dec, x.newCheck()
	return nil
}

// endBlock reads a block's padding and check and compares the check.
func (x *xzReader) endBlock() error {
	for (x.c.n-x.start)%4 != 0 {
		b, err := x.c.ReadByte()
		if err != nil || b != 0 {
			return ErrDamaged
		}
	}
	want := make([]byte, checkLen(x.flags[1]))
	if err := x.c.full(want); err != nil {
		return err
	}
	got := x.check.Sum(nil)
	switch len(want) {
	case 4, 8:
		// CRCs are stored little-endian; Sum gives them big-endian.
		for i, j := 0, len(got)-1; i < j; i, j = i+1, j-1 {
			got[i], got[j] = got[j], got[i]
		}
	}
	if !bytes.Equal(got, want) {
		return ErrDamaged
	}
	return nil
}

// index reads the index after its first byte (already read: 0) and the
// stream's footer, checking both.
func (x *xzReader) index() error {
	start := x.c.n - 1
	x.c.sum = crc32.NewIEEE()
	x.c.sum.Write([]byte{0})
	records, err := x.c.varint()
	if err != nil {
		return err
	}
	for i := uint64(0); i < records; i++ {
		if _, err := x.c.varint(); err != nil { // unpadded size
			return err
		}
		if _, err := x.c.varint(); err != nil { // uncompressed size
			return err
		}
	}
	for (x.c.n-start)%4 != 0 {
		b, err := x.c.ReadByte()
		if err != nil || b != 0 {
			return ErrDamaged
		}
	}
	sum := x.c.sum.Sum32()
	x.c.sum = nil
	tail := make([]byte, 4+12)
	if err := x.c.full(tail); err != nil {
		return err
	}
	foot := tail[4:]
	if binary.LittleEndian.Uint32(tail) != sum || crc32.ChecksumIEEE(foot[4:10]) != binary.LittleEndian.Uint32(foot) ||
		!bytes.Equal(foot[10:], xzFooter) || foot[8] != x.flags[0] || foot[9] != x.flags[1] {
		return ErrDamaged
	}
	return nil
}

// checkLen is how many bytes a block's check of each kind takes.
func checkLen(kind byte) int {
	switch kind {
	case 1:
		return 4
	case 4:
		return 8
	case 10:
		return 32
	}
	return 0
}

// nopHash is the check of a stream that keeps none.
type nopHash struct{}

func (nopHash) Write(p []byte) (int, error) { return len(p), nil }
func (nopHash) Sum(b []byte) []byte         { return b }
func (nopHash) Reset()                      {}
func (nopHash) Size() int                   { return 0 }
func (nopHash) BlockSize() int              { return 1 }
