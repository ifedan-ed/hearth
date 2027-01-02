// Package archive reads and writes the archive formats Files compresses to
// and extracts from: zip (plain, ZipCrypto and WinZip AES, read and
// written, AES-256 only when written), tar, and tar compressed with gzip,
// bzip2 or xz, and RAR (read only).
//
// Everything here is hostile-input code and is shaped by that:
//
//   - Nothing is read whole into memory: entries are streamed (Reader),
//     a zip's directory is the only thing kept, and the decoders whose
//     memory a file chooses (xz's and RAR's dictionaries) are capped
//     before they allocate (MaxDictionary).
//   - A name is never used as it is stored: Clean turns it into a safe
//     relative path or refuses it (zip-slip: "..", absolute paths, drive
//     letters), and links are never followed or made (Entry.Link).
//   - How much may come out is the caller's Guard (guard.go): bytes,
//     files and the ratio of what comes out to what went in.
//
// 7z is not read: the one pure-Go reader (bodgit/sevenzip) sizes slices
// from counts in the file's header without a bound (a 100-byte file can
// ask for 2^32 file records), which would take the jobs process down;
// docs/decisions.md, "Archives in Files", has the reasons and what would
// change that.
package archive

import (
	"errors"
	"io"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"hearth/internal/fault"
)

// Kind is an archive format.
type Kind string

// The formats read; KindZip is also the one written.
const (
	KindZip    Kind = "zip"
	KindTar    Kind = "tar"
	KindTarGz  Kind = "tar.gz"
	KindTarBz2 Kind = "tar.bz2"
	KindTarXz  Kind = "tar.xz"
	KindRar    Kind = "rar"
)

// suffixes maps a file name's ending to its kind, longest first so that
// ".tar.gz" wins over ".gz" (which alone is not an archive).
var suffixes = []struct {
	suffix string
	kind   Kind
}{
	{".tar.gz", KindTarGz}, {".tar.bz2", KindTarBz2}, {".tar.xz", KindTarXz},
	{".tgz", KindTarGz}, {".tbz2", KindTarBz2}, {".tbz", KindTarBz2}, {".txz", KindTarXz},
	{".zip", KindZip}, {".tar", KindTar}, {".rar", KindRar},
}

// KindOf is the kind a file's name says it is.
func KindOf(name string) (Kind, bool) {
	n := strings.ToLower(name)
	for _, s := range suffixes {
		if strings.HasSuffix(n, s.suffix) && len(n) > len(s.suffix) {
			return s.kind, true
		}
	}
	return "", false
}

// Base is a file's name without its archive ending ("Photos.tar.gz" is
// "Photos"): the folder "Extract to" makes.
func Base(name string) string {
	n := strings.ToLower(name)
	for _, s := range suffixes {
		if strings.HasSuffix(n, s.suffix) && len(n) > len(s.suffix) {
			return name[:len(name)-len(s.suffix)]
		}
	}
	return name
}

// Entry is one item in an archive, as Next found it.
type Entry struct {
	// Name is the name as stored (with "/" between parts); Path is it
	// made safe by Clean, "" when it cannot be (Unsafe).
	Name string
	Path string
	Dir  bool
	// Size is the bytes it holds when extracted, -1 when the archive does
	// not say (a RAR file whose size is unknown); Packed is what it takes
	// in the archive, -1 when not known per entry (tar inside a
	// compressor).
	Size   int64
	Packed int64
	MTime  time.Time
	// Encrypted: its bytes need the password.
	Encrypted bool
	// Link is a symbolic or hard link (or another special file): listed,
	// never extracted, so nothing can point out of the folder it lands in.
	Link bool
	// Unsafe: the name climbs out, is absolute or is otherwise not a
	// place inside the folder (zip-slip); never extracted.
	Unsafe bool
}

// Skipped says whether extracting leaves the entry out, and the entry is
// still listed so the person sees why.
func (e Entry) Skipped() bool { return e.Link || e.Unsafe }

// Reader walks an archive's entries in their stored order.
type Reader interface {
	// Next moves to the next entry: io.EOF after the last.
	Next() (Entry, error)
	// Open reads the entry Next moved to. A wrong password shows here (or
	// at the end of the bytes, when a format can only tell then), as
	// ErrWrongPassword.
	Open() (io.Reader, error)
	// Close lets go of what the reader holds.
	Close() error
}

// Options are what opening an archive may need.
type Options struct {
	// Password, when the entries (or a RAR's names) are encrypted.
	Password string
	// MaxDictionary caps the memory a decoder may set aside because the
	// file asks for it (xz's and RAR's dictionaries); 0 is
	// DefaultMaxDictionary.
	MaxDictionary int64
	// MaxEntries, when set, refuses a zip whose directory holds more
	// records (ErrTooManyEntries) before it is read into memory.
	MaxEntries int
	// Check, when set, is asked again and again while the archive is
	// read, unpacked or stepped over; its error ends the work. A few
	// bytes of an archive can unpack to terabytes inside one Next, so a
	// caller who only looks at the clock between entries never does.
	Check func() error
}

// checked is r, asking check before every read.
type checked struct {
	r     io.Reader
	check func() error
}

func (c checked) Read(p []byte) (int, error) {
	if err := c.check(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// watched is r under the options' Check.
func (o Options) watched(r io.Reader) io.Reader {
	if o.Check == nil {
		return r
	}
	return checked{r, o.Check}
}

// DefaultMaxDictionary allows every dictionary 7-Zip, xz -9 and RAR's
// own defaults make (64 MB at most) with room, and refuses the 4 GB a
// crafted file can ask for.
const DefaultMaxDictionary = 256 << 20

func (o Options) maxDictionary() int64 {
	if o.MaxDictionary > 0 {
		return o.MaxDictionary
	}
	return DefaultMaxDictionary
}

// The refusals, in words a person can act on.
var (
	ErrPassword       = fault.New(403, "archive_password", "This archive needs its password")
	ErrWrongPassword  = fault.New(403, "archive_wrong_password", "Wrong password")
	ErrUnsupported    = fault.Invalid("archive_unsupported", "This archive uses a kind of compression or encryption Files cannot open")
	ErrDamaged        = fault.Invalid("archive_damaged", "This archive is damaged or not an archive")
	ErrDictionary     = fault.Invalid("archive_dictionary", "This archive needs more memory to open than Files allows")
	ErrTooManyEntries = fault.Invalid("archive_too_many", "This archive holds more files than Files extracts at once")
)

// Source is an archive's bytes: read at any place (a zip's directory is at
// its end) and of a known size.
type Source interface {
	io.ReaderAt
	Size() int64
}

// Open reads an archive of the given kind.
func Open(kind Kind, src Source, opt Options) (Reader, error) {
	switch kind {
	case KindZip:
		return openZip(src, opt)
	case KindTar, KindTarGz, KindTarBz2, KindTarXz:
		return openTar(kind, io.NewSectionReader(src, 0, src.Size()), opt)
	case KindRar:
		// The bytes read are enough to watch: the decoder reads on after
		// every few hundred MB it unpacks, however well they are packed.
		return openRar(opt.watched(io.NewSectionReader(src, 0, src.Size())), opt)
	}
	return nil, ErrUnsupported
}

// Clean makes a stored name a safe path inside the folder it is
// extracted to: parts separated by "/" (a backslash counts as one, as
// Windows tools write them), no empty, "." or ".." part, no drive letter
// or leading slash, no NUL or other control character, UTF-8 throughout.
// A "./" in front, which tar writes before every name of a folder packed
// as ".", is taken off.
// ok is false when
// no such path is the name's (the entry is Unsafe), never "fixed" into
// some other place.
func Clean(name string) (string, bool) {
	n := strings.ReplaceAll(name, `\`, "/")
	n = strings.TrimSuffix(strings.TrimPrefix(n, "./"), "/")
	if n == "" || strings.HasPrefix(n, "/") || !utf8.ValidString(n) {
		return "", false
	}
	// A drive ("C:", "C:/Windows") is a place outside the folder.
	if len(n) >= 2 && n[1] == ':' && ('a' <= n[0]|0x20 && n[0]|0x20 <= 'z') {
		return "", false
	}
	parts := strings.Split(n, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || strings.TrimSpace(p) == "" {
			return "", false
		}
		for _, r := range p {
			if r < 0x20 || r == 0x7f {
				return "", false
			}
		}
	}
	return path.Join(parts...), true
}

// entryOf fills in what every format's entry shares: the cleaned path and
// whether it is safe.
func entryOf(e Entry) Entry {
	p, ok := Clean(e.Name)
	e.Path, e.Unsafe = p, !ok
	if e.Unsafe {
		e.Path = ""
	}
	return e
}

// isFault reports whether err already says what went wrong in a person's
// words (one of the refusals above, or a Guard's).
func isFault(err error) bool {
	_, ok := fault.As(err)
	return ok
}

// damaged turns a decoder's own error into ErrDamaged, keeping refusals
// and the end of the stream as they are.
func damaged(err error) error {
	if err == nil || errors.Is(err, io.EOF) || isFault(err) {
		return err
	}
	return ErrDamaged
}
