package officerepair

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"path"
	"strings"
	"unicode/utf8"
)

// Step 1: the zip. Every office file of today is a zip of parts; most
// damage seen in practice is to the zip itself (a download or a copy cut
// short, a disk that lost the end of a file, a sync client that wrote
// half), and the parts before the damage are usually whole.
//
// salvage reads every part it can. With a readable central directory (the
// index at the end of a zip) it reads each entry through it and checks its
// CRC; an entry that fails is read again from its local header, keeping
// the bytes before the fault. With no usable directory (cut short, or
// overwritten) it walks the file for local headers, as a zip is written
// front to back with each entry's header before its data, and inflates
// each entry until its stream ends or breaks.
//
// What it never does: trust a size the file states without a ceiling, or
// keep an entry whose name could climb out of the package (the name is a
// part name, never a path on disk, but such a name is a sign of a crafted
// file, and no office program writes one).

// part is one entry of the package as recovered.
type part struct {
	name string
	data []byte
	// damaged: data is only the part's beginning (its stream was cut or
	// broke); the bytes there are good, the rest is lost.
	damaged bool
	// corrupt: the stream broke rather than ended early, so the bytes
	// just before the break may already be wrong (an inflater fed bad
	// input writes plausible text for a while before it fails).
	corrupt bool
	// raw, when set, is an intact entry copied to the output as it is
	// stored (compressed), without inflating it again: pictures and other
	// binary parts of a file whose directory is good. data is nil then.
	raw *zip.File
	// stored is the entry an XML part was read from whole; while its data
	// is unchanged it is copied as stored, not deflated again (setData
	// clears it).
	stored *zip.File
}

// salvaged is what step 1 found.
type salvaged struct {
	parts []*part
	// directory: the central directory was read (false: the file was
	// walked for local headers).
	directory bool
	// badEntries counts entries whose content broke (damaged parts and
	// ones with nothing left).
	badEntries int
	// lostEntries counts entries that left nothing at all.
	lostEntries int
}

// Local header and data descriptor signatures.
const (
	sigLocal      = 0x04034b50
	sigDescriptor = 0x08074b50
	localHeadLen  = 30
)

// salvage reads src (size bytes) within lim.
func salvage(src io.ReaderAt, size int64, lim Limits) (*salvaged, error) {
	if size > lim.MaxInput {
		return nil, ErrTooLarge
	}
	if zr, err := zip.NewReader(src, size); err == nil && len(zr.File) > 0 {
		return fromDirectory(src, size, zr, lim)
	}
	return walk(src, size, lim)
}

// fromDirectory reads the entries a good central directory names.
func fromDirectory(src io.ReaderAt, size int64, zr *zip.Reader, lim Limits) (*salvaged, error) {
	if len(zr.File) > lim.MaxParts {
		return nil, ErrTooLarge
	}
	s := &salvaged{directory: true}
	b := budget{lim: lim}
	seen := map[string]bool{}
	for _, f := range zr.File {
		name, ok := partName(f.Name)
		if !ok || seen[strings.ToLower(name)] || strings.HasSuffix(f.Name, "/") {
			continue
		}
		if f.UncompressedSize64 > uint64(lim.MaxPart) {
			return nil, ErrTooLarge
		}
		p := &part{name: name}
		if !textual(name) && f.Method == zip.Deflate || !textual(name) && f.Method == zip.Store {
			// A binary part is kept as stored once its CRC is proved, so
			// a picture is never inflated into memory to be deflated again.
			// It counts all the same: many entries may lead to the same
			// packed bytes, each inflated here.
			if err := b.take(int(f.UncompressedSize64)); err != nil {
				return nil, err
			}
			if err := verify(f); err == nil {
				p.raw = f
				seen[strings.ToLower(name)] = true
				s.parts = append(s.parts, p)
				continue
			}
		}
		data, err := readEntry(f, lim.MaxPart)
		if err != nil {
			// The directory's entry is bad; its local header may still
			// lead to the good beginning of the data.
			off, oerr := f.DataOffset()
			if oerr != nil {
				s.badEntries++
				s.lostEntries++
				continue
			}
			data, _, err = inflateAt(src, size, off, f.Method, int64(f.CompressedSize64), lim.MaxPart)
			if errors.Is(err, ErrTooLarge) {
				return nil, err
			}
			p.damaged = true
			p.corrupt = !errors.Is(err, io.ErrUnexpectedEOF)
			s.badEntries++
			if len(data) == 0 {
				s.lostEntries++
				continue
			}
		}
		if err := b.take(len(data)); err != nil {
			return nil, err
		}
		p.data = data
		if !p.damaged && f.Name == name {
			// Read whole with its CRC proved: while data stays as read,
			// the entry is copied to the output as stored.
			p.stored = f
		}
		seen[strings.ToLower(name)] = true
		s.parts = append(s.parts, p)
	}
	return s, nil
}

// verify reads an entry through and lets archive/zip check its CRC and
// size, keeping nothing.
func verify(f *zip.File) error {
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	_, err = io.Copy(io.Discard, r)
	return err
}

// readEntry inflates one entry with its CRC checked.
func readEntry(f *zip.File, max int64) ([]byte, error) {
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	// (No room is made beforehand: the size stated is only the file's word.)
	var buf bytes.Buffer
	n, err := io.Copy(&buf, io.LimitReader(r, max+1))
	if n > max {
		return nil, ErrTooLarge
	}
	return buf.Bytes(), err
}

// walk finds the entries by their local headers, for a zip whose central
// directory is gone or unreadable.
func walk(src io.ReaderAt, size int64, lim Limits) (*salvaged, error) {
	s := &salvaged{}
	b := budget{lim: lim}
	seen := map[string]int{}
	for off := int64(0); off+localHeadLen <= size; {
		at := findSig(src, size, off, sigLocal)
		if at < 0 {
			break
		}
		h, ok := readLocal(src, size, at)
		if !ok {
			off = at + 4
			continue
		}
		if len(s.parts) >= lim.MaxParts {
			return nil, ErrTooLarge
		}
		csize := int64(-1)
		if h.flags&8 == 0 {
			csize = int64(h.csize)
		}
		data, consumed, err := inflateAt(src, size, h.dataAt, h.method, csize, lim.MaxPart)
		if errors.Is(err, ErrTooLarge) {
			return nil, err
		}
		// What was inflated counts, kept or not (a name twice, a header
		// found inside another entry's data).
		if err := b.take(len(data)); err != nil {
			return nil, err
		}
		damaged := err != nil || (h.flags&8 == 0 && crc32.ChecksumIEEE(data) != h.crc)
		// The next header is looked for after this entry's data when its
		// end is known, else just after this header (a broken stream says
		// nothing reliable about where the next entry starts).
		next := h.dataAt
		switch {
		case !damaged && consumed > 0:
			next = h.dataAt + consumed
		case csize > 0 && !damaged:
			next = h.dataAt + csize
		}
		if next <= at {
			next = at + 4
		}
		off = next
		name, ok := partName(h.name)
		if !ok || strings.HasSuffix(h.name, "/") {
			continue
		}
		if damaged {
			s.badEntries++
			if len(data) == 0 {
				s.lostEntries++
				continue
			}
		}
		key := strings.ToLower(name)
		if i, dup := seen[key]; dup {
			// A name twice (an entry rewritten in place by a broken
			// writer): the whole copy wins over a damaged one.
			if s.parts[i].damaged && !damaged {
				s.parts[i] = &part{name: name, data: data}
			}
			continue
		}
		seen[key] = len(s.parts)
		s.parts = append(s.parts, &part{name: name, data: data, damaged: damaged, corrupt: damaged && !errors.Is(err, io.ErrUnexpectedEOF)})
	}
	if len(s.parts) == 0 {
		return nil, ErrNotOffice
	}
	return s, nil
}

// local is a local file header as read.
type local struct {
	name          string
	method, flags uint16
	crc           uint32
	csize         uint32
	dataAt        int64
}

// readLocal reads the local header at off; false when what is there does
// not look like one (a signature that happens to occur inside data).
func readLocal(src io.ReaderAt, size, off int64) (*local, bool) {
	var hd [localHeadLen]byte
	if _, err := src.ReadAt(hd[:], off); err != nil {
		return nil, false
	}
	le := binary.LittleEndian
	h := &local{
		flags:  le.Uint16(hd[6:]),
		method: le.Uint16(hd[8:]),
		crc:    le.Uint32(hd[14:]),
		csize:  le.Uint32(hd[18:]),
	}
	nlen, xlen := int64(le.Uint16(hd[26:])), int64(le.Uint16(hd[28:]))
	if nlen == 0 || nlen > 1024 || (h.method != zip.Store && h.method != zip.Deflate) {
		return nil, false
	}
	name := make([]byte, nlen)
	if _, err := src.ReadAt(name, off+localHeadLen); err != nil || !utf8.Valid(name) || bytes.IndexByte(name, 0) >= 0 {
		return nil, false
	}
	h.name = string(name)
	h.dataAt = off + localHeadLen + nlen + xlen
	if h.dataAt > size {
		return nil, false
	}
	return h, true
}

// inflateAt reads one entry's data at off: stored data of csize bytes, or
// a deflate stream (to its end when csize is unknown, -1). It returns what
// it could read, how many stored bytes that took, and an error when the
// data broke or was cut short; what it returns before an error is good.
func inflateAt(src io.ReaderAt, size, off int64, method uint16, csize, max int64) ([]byte, int64, error) {
	end := size
	if csize >= 0 && off+csize < size {
		end = off + csize
	}
	sec := io.NewSectionReader(src, off, end-off)
	var r io.Reader
	var br *byteReader
	switch method {
	case zip.Store:
		if csize < 0 {
			// Stored with a data descriptor: the data runs to the
			// descriptor's signature.
			if d := findSig(src, size, off, sigDescriptor); d >= 0 {
				sec = io.NewSectionReader(src, off, d-off)
			}
		}
		r = sec
	case zip.Deflate:
		br = &byteReader{r: sec}
		fr := flate.NewReader(br)
		defer fr.Close()
		r = fr
	default:
		return nil, 0, errors.New("officerepair: unknown compression")
	}
	var buf bytes.Buffer
	n, err := io.Copy(&buf, io.LimitReader(r, max+1))
	if n > max {
		return nil, 0, ErrTooLarge
	}
	if method == zip.Store && csize >= 0 && int64(buf.Len()) < csize {
		err = io.ErrUnexpectedEOF
	}
	consumed := n
	if br != nil {
		consumed = br.n
	}
	return buf.Bytes(), consumed, err
}

// findSig finds the 4-byte little-endian signature sig at or after off,
// reading in blocks; -1 when there is none.
func findSig(src io.ReaderAt, size, off int64, sig uint32) int64 {
	var want [4]byte
	binary.LittleEndian.PutUint32(want[:], sig)
	const block = 64 << 10
	buf := make([]byte, block+3)
	for off < size {
		n, _ := src.ReadAt(buf, off)
		if n < 4 {
			return -1
		}
		if i := bytes.Index(buf[:n], want[:]); i >= 0 {
			return off + int64(i)
		}
		off += int64(n) - 3
	}
	return -1
}

// byteReader gives flate an io.ByteReader, so it reads exactly the bytes
// of the stream and never ahead into the next entry.
// It counts what it read: the stream's stored length, for finding the
// next entry.
type byteReader struct {
	r   io.Reader
	n   int64
	one [1]byte
}

func (b *byteReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.n += int64(n)
	return n, err
}

func (b *byteReader) ReadByte() (byte, error) {
	n, err := io.ReadFull(b.r, b.one[:])
	b.n += int64(n)
	return b.one[0], err
}

// partName turns an entry's name into a part name ("word/document.xml"):
// forward slashes, no leading slash, no "." or ".." steps, nothing empty.
// False for a name that cannot be a part.
func partName(name string) (string, bool) {
	n := strings.ReplaceAll(name, "\\", "/")
	n = strings.TrimLeft(n, "/")
	if n == "" || strings.ContainsRune(n, 0) || len(n) > 1024 {
		return "", false
	}
	for _, seg := range strings.Split(n, "/") {
		if seg == ".." || seg == "." {
			return "", false
		}
	}
	if c := path.Clean(n); c != n && c+"/" != n {
		return "", false
	}
	return n, true
}

// textual says whether a part is XML (read and repaired) rather than a
// binary part (kept as it is).
func textual(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".xml", ".rels", ".vml":
		return true
	}
	return name == "mimetype"
}

// budget holds the parts' total size under Limits.MaxTotal.
type budget struct {
	lim  Limits
	used int64
}

func (b *budget) take(n int) error {
	b.used += int64(n)
	if b.used > b.lim.MaxTotal {
		return ErrTooLarge
	}
	return nil
}

// setData replaces a part's content after a repair.
func (x *part) setData(b []byte) {
	x.data = b
	x.stored = nil
}
