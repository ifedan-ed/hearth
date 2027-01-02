package archive

import (
	"archive/zip"
	"compress/bzip2"
	"encoding/binary"
	"errors"
	"hash"
	"hash/crc32"
	"io"
	"unicode/utf8"

	kflate "github.com/klauspost/compress/flate"
	"golang.org/x/text/encoding/charmap"
)

// Reading zips: Go's archive/zip reads the directory and the plain
// entries; the encrypted ones are read raw (OpenRaw) and decrypted here,
// ZipCrypto (zipcrypto.go) or WinZip AES (aes.go), then decompressed and,
// where the format keeps one, checked against their CRC-32.

// Zip compression methods besides Store and Deflate.
const (
	methodBzip2 = 12
	methodAES   = 99 // WinZip AES: the real method is in the 0x9901 extra field
)

// zipReader walks a zip's directory in its stored order.
type zipReader struct {
	r   *zip.Reader
	i   int
	cur *zip.File
	opt Options
}

func openZip(src Source, opt Options) (Reader, error) {
	if opt.MaxEntries > 0 {
		n, err := countDirectory(src, opt.MaxEntries)
		if err != nil {
			return nil, err
		}
		if n > opt.MaxEntries {
			return nil, ErrTooManyEntries
		}
	}
	r, err := zip.NewReader(src, src.Size())
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		// Names are judged by Clean, entry by entry, not by refusing the
		// whole archive; anything else means it is not a readable zip.
		return nil, ErrDamaged
	}
	// klauspost's inflater is about twice as fast as the standard one,
	// with the same answers.
	r.RegisterDecompressor(zip.Deflate, kflate.NewReader)
	return &zipReader{r: r, i: -1, opt: opt}, nil
}

func (z *zipReader) Next() (Entry, error) {
	z.i++
	if z.i >= len(z.r.File) {
		z.cur = nil
		return Entry{}, io.EOF
	}
	f := z.r.File[z.i]
	z.cur = f
	mode := f.Mode()
	name := f.Name
	if !utf8.ValidString(name) {
		// Without the flag for UTF-8 a name is in the old DOS letters
		// (every byte is one of them).
		name, _ = charmap.CodePage437.NewDecoder().String(name)
	}
	e := Entry{
		Name: name, Dir: mode.IsDir(), Size: int64(f.UncompressedSize64), Packed: int64(f.CompressedSize64),
		MTime: f.Modified, Encrypted: f.Flags&1 != 0,
		Link: !mode.IsDir() && !mode.IsRegular(),
	}
	if e.Dir {
		e.Size, e.Packed = 0, 0
	}
	return entryOf(e), nil
}

func (z *zipReader) Open() (io.Reader, error) {
	f := z.cur
	if f == nil {
		return nil, io.EOF
	}
	if f.Flags&1 == 0 {
		switch f.Method {
		case zip.Store, zip.Deflate:
			rc, err := f.Open()
			if err != nil {
				return nil, damaged(err)
			}
			return checkedErrors{rc}, nil
		case methodBzip2:
			raw, err := f.OpenRaw()
			if err != nil {
				return nil, ErrDamaged
			}
			return &crcReader{r: bzip2.NewReader(raw), h: crc32.NewIEEE(), want: f.CRC32, check: true}, nil
		}
		return nil, ErrUnsupported
	}
	if z.opt.Password == "" {
		return nil, ErrPassword
	}
	raw, err := f.OpenRaw()
	if err != nil {
		return nil, ErrDamaged
	}
	method, check := f.Method, true
	var plain io.Reader
	if f.Method == methodAES {
		ae, ok := aesExtra(f.Extra)
		if !ok {
			return nil, ErrUnsupported
		}
		method = ae.method
		// AE-2 leaves the CRC at 0 (its MAC checks the bytes); AE-1 keeps
		// it too.
		check = ae.version == 1
		plain, err = newAESReader(raw, int64(f.CompressedSize64), z.opt.Password, ae.strength)
	} else {
		// ZipCrypto's check byte is the CRC's high byte, or the time's
		// when the sizes come after the data (bit 3).
		verify := byte(f.CRC32 >> 24)
		if f.Flags&0x8 != 0 {
			verify = byte(f.ModifiedTime >> 8)
		}
		plain, err = newZipCryptoReader(raw, z.opt.Password, verify)
	}
	if err != nil {
		return nil, err
	}
	var body io.Reader
	switch method {
	case zip.Store:
		body = plain
	case zip.Deflate:
		body = kflate.NewReader(plain)
	case methodBzip2:
		body = bzip2.NewReader(plain)
	default:
		return nil, ErrUnsupported
	}
	c := &crcReader{r: body, h: crc32.NewIEEE(), want: f.CRC32, check: check, wrongIsPassword: f.Method != methodAES}
	if f.Method == methodAES {
		c.under = plain
	}
	return c, nil
}

func (z *zipReader) Close() error { return nil }

// checkedErrors turns archive/zip's errors (a bad checksum, a cut-off
// stream) into ErrDamaged as they are met.
type checkedErrors struct{ r io.Reader }

func (c checkedErrors) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	return n, damaged(err)
}

// crcReader checks the CRC-32 of what it reads when the stream ends. A
// mismatch after ZipCrypto (whose check byte lets a wrong password through
// once in 256) is a wrong password; anywhere else, damage.
type crcReader struct {
	r               io.Reader
	h               hash.Hash32
	want            uint32
	check           bool
	wrongIsPassword bool
	// under, for AES, is the decrypted stream: a decompressor stops at its
	// own last block, and the MAC is compared only at the stream's end.
	under io.Reader
}

func (c *crcReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.h.Write(p[:n])
	if errors.Is(err, io.EOF) {
		if c.check && c.h.Sum32() != c.want {
			if c.wrongIsPassword {
				return n, ErrWrongPassword
			}
			return n, ErrDamaged
		}
		if c.under != nil {
			if _, err := io.Copy(io.Discard, c.under); err != nil {
				return n, damaged(err)
			}
		}
		return n, io.EOF
	}
	if err != nil && c.wrongIsPassword && !isFault(err) {
		// Inflating bytes decrypted with the wrong key fails early.
		return n, ErrWrongPassword
	}
	return n, damaged(err)
}

// countDirectory counts a zip's directory records without keeping them,
// up to limit+1, so an archive whose directory would take the process's
// memory (archive/zip keeps every record) is refused first. It counts
// from each place archive/zip may start reading the directory (the
// offset the end record names, and where its size puts it, for a zip
// with something in front), on to where the records stop, as
// archive/zip reads them.
func countDirectory(src Source, limit int) (int, error) {
	size := src.Size()
	const endLen, maxComment = 22, 0xffff
	tail := min(size, endLen+maxComment)
	buf := make([]byte, tail)
	if _, err := src.ReadAt(buf, size-tail); err != nil && !errors.Is(err, io.EOF) {
		return 0, ErrDamaged
	}
	at := -1
	for i := len(buf) - endLen; i >= 0; i-- {
		if binary.LittleEndian.Uint32(buf[i:]) == 0x06054b50 {
			at = i
			break
		}
	}
	if at < 0 {
		return 0, ErrDamaged
	}
	end := buf[at:]
	dirSize := int64(binary.LittleEndian.Uint32(end[12:]))
	dirOff := int64(binary.LittleEndian.Uint32(end[16:]))
	dirEnd := size - tail + int64(at) // where the end record starts
	n := 0
	// A zip64 archive puts its own end record (and a locator to it) in
	// front, with the real size and offset. archive/zip follows it only
	// when the ordinary record is full, so what that one names is counted
	// too; and it sets memory aside for as many records as are named.
	if dirEnd >= 20 {
		var loc [20]byte
		if _, err := src.ReadAt(loc[:], dirEnd-20); err == nil && binary.LittleEndian.Uint32(loc[:]) == 0x07064b50 {
			off := int64(binary.LittleEndian.Uint64(loc[8:]))
			var rec [56]byte
			if off >= 0 && off <= size-56 {
				if _, err := src.ReadAt(rec[:], off); err == nil && binary.LittleEndian.Uint32(rec[:]) == 0x06064b50 {
					if binary.LittleEndian.Uint64(rec[32:]) > uint64(limit) {
						return limit + 1, nil
					}
					n = countAt(src, dirOff, dirSize, dirEnd, limit)
					dirSize = int64(binary.LittleEndian.Uint64(rec[40:]))
					dirOff = int64(binary.LittleEndian.Uint64(rec[48:]))
					dirEnd = off
				}
			}
		}
	}
	return max(n, countAt(src, dirOff, dirSize, dirEnd, limit)), nil
}

// countAt counts the records of a directory of dirSize bytes that an end
// record at dirEnd says is at dirOff, from both places that can mean.
func countAt(src Source, dirOff, dirSize, dirEnd int64, limit int) int {
	n := countFrom(src, dirOff, limit)
	if alt := dirEnd - dirSize; alt != dirOff {
		n = max(n, countFrom(src, alt, limit))
	}
	return n
}

// countFrom counts directory records from pos while their signature
// holds, stepping over each one's name, extra field and comment.
func countFrom(src Source, pos int64, limit int) int {
	var head [46]byte
	n := 0
	for pos >= 0 && pos+46 <= src.Size() && n <= limit {
		if _, err := src.ReadAt(head[:], pos); err != nil || binary.LittleEndian.Uint32(head[:]) != 0x02014b50 {
			break
		}
		n++
		pos += 46 + int64(binary.LittleEndian.Uint16(head[28:])) + int64(binary.LittleEndian.Uint16(head[30:])) + int64(binary.LittleEndian.Uint16(head[32:]))
	}
	return n
}
