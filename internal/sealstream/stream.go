package sealstream

import (
	"errors"
	"io"
)

// encReader turns a plaintext reader into a sealed stream as it is read:
// the header first, then each chunk sealed when the next byte shows
// whether it was the last. Memory is one chunk, whatever the file's size.
type encReader struct {
	src  io.Reader
	c    *Cipher
	buf  []byte // plaintext of the chunk being read
	obuf []byte // the sealed chunk's storage
	out  []byte // sealed bytes not yet handed out (in obuf)
	peek []byte // one byte read ahead, or none
	i    uint64
	done bool
	err  error
}

// Encrypt gives a reader of src sealed under fileKey with header h. A read
// error from src is passed on (so a storage write fails and keeps the old
// file); src is read to its end.
func Encrypt(src io.Reader, h *Header, fileKey []byte) (io.Reader, error) {
	c, err := NewCipher(h, fileKey)
	if err != nil {
		return nil, err
	}
	size := int(h.ChunkSize())
	return &encReader{src: src, c: c, buf: make([]byte, size), obuf: make([]byte, 0, size+TagLen),
		out: append([]byte(nil), h.Raw...)}, nil
}

func (e *encReader) Read(p []byte) (int, error) {
	for len(e.out) == 0 {
		if e.err != nil {
			return 0, e.err
		}
		if e.done {
			return 0, io.EOF
		}
		e.fill()
	}
	n := copy(p, e.out)
	e.out = e.out[n:]
	return n, nil
}

// fill reads and seals the next chunk.
func (e *encReader) fill() {
	n := copy(e.buf, e.peek)
	e.peek = e.peek[:0]
	m, err := io.ReadFull(e.src, e.buf[n:])
	n += m
	last := false
	switch {
	case err == io.EOF || err == io.ErrUnexpectedEOF:
		last = true
	case err != nil:
		e.err = err
		return
	default:
		// A full chunk: one byte more says whether another follows.
		var one [1]byte
		k, err := io.ReadFull(e.src, one[:])
		switch {
		case err == io.EOF:
			last = true
		case err != nil:
			e.err = err
			return
		default:
			e.peek = append(e.peek, one[:k]...)
		}
	}
	e.out = e.c.SealChunk(e.obuf[:0], e.i, last, e.buf[:n])
	e.i++
	e.done = last
}

// KeyFunc gives the file key of a parsed header: from the owner key its
// key block names (at rest) or from the folder's metadata (end to end).
type KeyFunc func(h *Header) ([]byte, error)

// decReader opens a sealed stream as it is read. With a known chunk count
// it knows which chunk is last; without, it reads one byte ahead.
type decReader struct {
	src  io.Reader
	c    *Cipher
	in   []byte
	pbuf []byte // the opened chunk's storage
	out  []byte // plaintext not yet handed out (in pbuf)
	i    uint64
	// lastIdx is the last chunk's index when known (-1: read ahead).
	lastIdx int64
	// skip drops plaintext before the range; left is what the range still
	// wants (-1: to the end).
	skip, left int64
	peek       []byte
	done       bool
	err        error
}

// Decrypt opens a whole sealed stream read from its first byte.
func Decrypt(src io.Reader, key KeyFunc) (io.Reader, *Header, error) {
	h, err := ReadHeader(src)
	if err != nil {
		return nil, nil, err
	}
	fk, err := key(h)
	if err != nil {
		return nil, nil, err
	}
	c, err := NewCipher(h, fk)
	if err != nil {
		return nil, nil, err
	}
	return newDec(src, c, 0, -1, 0, -1), h, nil
}

// ReadHeader reads exactly the header from the start of src.
func ReadHeader(src io.Reader) (*Header, error) {
	fixed := make([]byte, HeaderLen, KeyedHeaderLen)
	if _, err := io.ReadFull(src, fixed); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			if IsSealed(fixed) || len(fixed) < 4 {
				return nil, ErrFormat
			}
			return nil, ErrNotSealed
		}
		return nil, err
	}
	_, keyed, err := ParseFixed(fixed)
	if err != nil {
		return nil, err
	}
	if keyed {
		fixed = fixed[:KeyedHeaderLen]
		if _, err := io.ReadFull(src, fixed[HeaderLen:]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil, ErrFormat
			}
			return nil, err
		}
	}
	return ParseHeader(fixed)
}

// Range is the part of a sealed file a plaintext range needs.
type Range struct {
	// Offset and Length are the sealed bytes to read (from the file's
	// start).
	Offset, Length int64
	// First is the first chunk's index, LastIdx the file's last chunk.
	First   uint64
	LastIdx int64
	// Skip is the plaintext to drop from the first chunk; Want the bytes
	// to give (-1: to the end).
	Skip, Want int64
}

// RangeOf maps a plaintext range (offset, length -1 for to the end) of a
// sealed file of sealedSize bytes to the sealed bytes it needs. An offset
// at or past the end gives Want 0.
func RangeOf(h *Header, sealedSize, offset, length int64) (Range, error) {
	plain, err := PlainSize(sealedSize, h.Exp, h.Len())
	if err != nil {
		return Range{}, err
	}
	c := h.ChunkSize()
	chunks := (plain + c - 1) / c
	if chunks == 0 {
		chunks = 1
	}
	if offset >= plain {
		return Range{LastIdx: chunks - 1}, nil
	}
	end := plain
	if length >= 0 && offset+length < plain {
		end = offset + length
	}
	first, lastNeeded := offset/c, (end-1)/c
	start := h.Len() + first*(c+TagLen)
	stop := h.Len() + (lastNeeded+1)*(c+TagLen)
	if stop > sealedSize {
		stop = sealedSize
	}
	want := end - offset
	if length < 0 {
		want = -1
	}
	return Range{Offset: start, Length: stop - start, First: uint64(first), LastIdx: chunks - 1,
		Skip: offset - first*c, Want: want}, nil
}

// DecryptRange opens the chunks of a range, src reading from r.Offset.
func DecryptRange(src io.Reader, c *Cipher, r Range) io.Reader {
	return newDec(src, c, r.First, r.LastIdx, r.Skip, r.Want)
}

func newDec(src io.Reader, c *Cipher, first uint64, lastIdx, skip, want int64) *decReader {
	size := int(c.H.ChunkSize()) + TagLen
	return &decReader{src: src, c: c, in: make([]byte, size), pbuf: make([]byte, 0, size), i: first, lastIdx: lastIdx, skip: skip, left: want}
}

func (d *decReader) Read(p []byte) (int, error) {
	for len(d.out) == 0 {
		if d.err != nil {
			return 0, d.err
		}
		if d.done || d.left == 0 {
			return 0, io.EOF
		}
		d.fill()
	}
	n := copy(p, d.out)
	d.out = d.out[n:]
	return n, nil
}

// fill reads and opens the next chunk.
func (d *decReader) fill() {
	n := copy(d.in, d.peek)
	d.peek = d.peek[:0]
	m, err := io.ReadFull(d.src, d.in[n:])
	n += m
	var last bool
	switch {
	case err == io.EOF || err == io.ErrUnexpectedEOF:
		// The stream ended: this chunk must be the last one.
		last = true
		if d.lastIdx >= 0 && int64(d.i) != d.lastIdx {
			d.err = ErrOpen
			return
		}
	case err != nil:
		d.err = err
		return
	case d.lastIdx >= 0:
		last = int64(d.i) == d.lastIdx
	default:
		var one [1]byte
		k, err := io.ReadFull(d.src, one[:])
		switch {
		case err == io.EOF:
			last = true
		case err != nil:
			d.err = err
			return
		default:
			d.peek = append(d.peek, one[:k]...)
		}
	}
	plain, err := d.c.OpenChunk(d.pbuf[:0], d.i, last, d.in[:n])
	if err != nil {
		d.err = err
		return
	}
	if last {
		d.done = true
	}
	d.i++
	if d.skip > 0 {
		s := min(d.skip, int64(len(plain)))
		plain, d.skip = plain[s:], d.skip-s
	}
	if d.left >= 0 && int64(len(plain)) > d.left {
		plain = plain[:d.left]
	}
	if d.left >= 0 {
		d.left -= int64(len(plain))
	}
	d.out = plain
	if last && d.lastIdx < 0 {
		// Anything after the last chunk means the file was extended.
		var one [1]byte
		if k, _ := io.ReadFull(d.src, one[:]); k > 0 {
			d.out, d.err = nil, ErrOpen
		}
	}
}
