package archive

import (
	"archive/zip"
	"encoding/binary"
	"io"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	kflate "github.com/klauspost/compress/flate"
)

// Writing zips, streamed: each entry goes out as it is read, its sizes in
// a data descriptor after it, so nothing is gathered first and an
// archive of any size takes the same memory. Plain entries are Go's
// archive/zip; encrypted ones are written raw (CreateRaw) as WinZip AES-256
// AE-2 (aes.go), compressed first, as 7-Zip writes them.

// WriteOptions say how a zip is written.
type WriteOptions struct {
	// Password, when set, encrypts every file (AES-256); folders' names,
	// as in every zip, stay readable.
	Password string
	// Store keeps every file as it is (no compression): fastest, and what
	// media and archives get anyway (Stored).
	Store bool
}

// Writer writes one zip.
type Writer struct {
	zw  *zip.Writer
	opt WriteOptions
}

// NewWriter starts a zip on w.
func NewWriter(w io.Writer, opt WriteOptions) *Writer {
	zw := zip.NewWriter(w)
	// klauspost's deflater is about twice as fast as the standard one at
	// the same level, for archives of the same size within a percent.
	zw.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) {
		return kflate.NewWriter(w, kflate.DefaultCompression)
	})
	return &Writer{zw: zw, opt: opt}
}

// Dir adds a folder (name without the trailing slash).
func (w *Writer) Dir(name string, mtime time.Time) error {
	_, err := w.zw.CreateHeader(&zip.FileHeader{Name: name + "/", Modified: mtime})
	return err
}

// File adds a file with r's bytes, read to its end; it answers how many.
func (w *Writer) File(name string, mtime time.Time, r io.Reader) (int64, error) {
	method := uint16(zip.Deflate)
	if w.opt.Store || Stored(name) {
		method = zip.Store
	}
	if w.opt.Password == "" {
		fw, err := w.zw.CreateHeader(&zip.FileHeader{Name: name, Method: method, Modified: mtime})
		if err != nil {
			return 0, err
		}
		return io.Copy(fw, r)
	}
	return w.encrypted(name, mtime, method, r)
}

// encrypted writes an AES-256 entry: compress, then encrypt, then MAC.
func (w *Writer) encrypted(name string, mtime time.Time, method uint16, r io.Reader) (int64, error) {
	fh := &zip.FileHeader{
		Name: name, Method: methodAES,
		// Encrypted, sizes after the data.
		Flags:          0x1 | 0x8,
		ReaderVersion:  51, // what AES needs, as 7-Zip writes it
		CreatorVersion: 3<<8 | 51,
		Extra:          append(aesField(method), extTime(mtime)...),
	}
	if !isASCII(name) && utf8.ValidString(name) {
		fh.Flags |= 0x800 // the name is UTF-8
	}
	fh.ModifiedTime, fh.ModifiedDate = msDosTime(mtime)
	raw, err := w.zw.CreateRaw(fh)
	if err != nil {
		return 0, err
	}
	aw, err := newAESWriter(raw, w.opt.Password)
	if err != nil {
		return 0, err
	}
	var body io.WriteCloser = nopCloser{aw}
	if method == zip.Deflate {
		if body, err = kflate.NewWriter(aw, kflate.DefaultCompression); err != nil {
			return 0, err
		}
	}
	n, err := io.Copy(body, r)
	if err != nil {
		return n, err
	}
	if err := body.Close(); err != nil {
		return n, err
	}
	if err := aw.Close(); err != nil {
		return n, err
	}
	// AE-2: the CRC stays 0. archive/zip keeps fh and writes these in
	// the data descriptor and the directory when the next entry starts
	// (or at Close).
	fh.CompressedSize64, fh.UncompressedSize64 = uint64(aw.n), uint64(n)
	fh.CompressedSize, fh.UncompressedSize = clamp32(aw.n), clamp32(n)
	return n, nil
}

// Close writes the directory.
func (w *Writer) Close() error { return w.zw.Close() }

// Stored reports whether a file is already compressed (pictures, media,
// archives, office files), so compressing it again would cost time for
// nothing.
func Stored(name string) bool { return stored[strings.ToLower(path.Ext(name))] }

var stored = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".heic": true, ".avif": true, ".mp4": true, ".mov": true,
	".mkv": true, ".webm": true, ".mp3": true, ".m4a": true, ".ogg": true, ".opus": true, ".flac": true, ".zip": true,
	".gz": true, ".tgz": true, ".bz2": true, ".7z": true, ".rar": true, ".xz": true, ".zst": true, ".docx": true, ".xlsx": true, ".pptx": true,
	".odt": true, ".ods": true, ".odp": true, ".epub": true, ".pdf": true,
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

func clamp32(n int64) uint32 {
	if n >= 0xffffffff {
		return 0xffffffff
	}
	return uint32(n)
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// msDosTime is a time in the zip header's MS-DOS form (two-second steps,
// years 1980 to 2107), as archive/zip writes it for plain entries.
func msDosTime(t time.Time) (uint16, uint16) {
	if t.Year() < 1980 {
		t = time.Date(1980, 1, 1, 0, 0, 0, 0, t.Location())
	}
	return uint16(t.Hour()<<11 | t.Minute()<<5 | t.Second()>>1),
		uint16((t.Year()-1980)<<9 | int(t.Month())<<5 | t.Day())
}

// extTime is the "extended timestamp" field (0x5455) with the time in
// Unix seconds, which archive/zip adds to plain entries and 7-Zip and
// Info-ZIP read first.
func extTime(t time.Time) []byte {
	b := make([]byte, 9)
	binary.LittleEndian.PutUint16(b, 0x5455)
	binary.LittleEndian.PutUint16(b[2:], 5)
	b[4] = 1
	binary.LittleEndian.PutUint32(b[5:], uint32(t.Unix()))
	return b
}
