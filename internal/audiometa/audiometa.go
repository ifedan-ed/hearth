// Package audiometa reads what an audiobook's player needs from an audio
// file without decoding it: its tags (title, album, author, narrator,
// track and disc numbers), how long it is, its chapters, and where its
// cover picture lies in the file. It reads MP4 (.m4b, .m4a), MP3, FLAC
// and Ogg (Opus, Vorbis).
//
// The files are people's uploads and may be hostile, so every read is
// bounded: a parser asks for small pieces by offset (src), each piece and
// the sum of all pieces have ceilings, every count read from the file
// (boxes, frames, chapters, comments) has one too, and a length that
// points outside the file ends the walk. Nothing is ever read whole, no
// program is started, and a cover is only located (offset and length),
// never copied. A file that makes no sense gives ErrNotAudio; one that
// makes sense in part gives what could be read.
package audiometa

import (
	"errors"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// Formats.
const (
	FormatMP4  = "mp4"
	FormatMP3  = "mp3"
	FormatFLAC = "flac"
	FormatOgg  = "ogg"
)

// The ceilings.
const (
	// maxPiece is the most one read may ask for, and maxTotal the most
	// all reads of one file may sum to.
	maxPiece = 1 << 20
	maxTotal = 48 << 20
	// maxReads bounds how many pieces one file is read in.
	maxReads = 20000
	// MaxChapters is the most chapters kept from one file.
	MaxChapters = 3000
	// maxText is the longest tag kept, in bytes as stored.
	maxText = 2048
	// maxRunes is the longest tag returned.
	maxRunes = 300
	// MaxCover is the largest cover picture located.
	MaxCover = 16 << 20
)

// ErrNotAudio means the bytes are not one of the formats read here, or
// are too damaged to tell.
var ErrNotAudio = errors.New("audiometa: not an audio file that can be read")

// errBudget ends a parse that asked for more than the ceilings allow.
var errBudget = errors.New("audiometa: too much to read")

// Info is what was read from one file.
type Info struct {
	Format string
	// Codec is the stream's kind where the container says it: an MP4's
	// sample entry ("mp4a", "alac", "fLaC"), an Ogg's codec in small
	// letters (Opus, Vorbis).
	Codec string
	// Protected: the audio is encrypted by a store (an MP4 whose sample
	// entry is drms or aavd); it cannot be played.
	Protected bool

	Title, Album, Artist, AlbumArtist, Composer, Narrator string
	Track, Disc                                           int
	Duration                                              time.Duration
	Chapters                                              []Chapter
	// Cover is where the embedded cover picture lies, or nil.
	Cover *Picture
}

// Chapter is a named place in a file.
type Chapter struct {
	Title string
	Start time.Duration
}

// Picture is a cover inside a file: Length bytes at Offset, of type Mime
// (image/jpeg, image/png or image/webp, by its first bytes).
type Picture struct {
	Offset, Length int64
	Mime           string
}

// Read reads a file of size bytes through r.
func Read(r io.ReaderAt, size int64) (Info, error) {
	s := &src{r: r, size: size}
	head, err := s.read(0, 12)
	if err != nil || len(head) < 12 {
		return Info{}, ErrNotAudio
	}
	var info Info
	switch {
	case string(head[4:8]) == "ftyp":
		info, err = readMP4(s)
	case string(head[:4]) == "fLaC":
		info, err = readFLAC(s, 0)
	case string(head[:4]) == "OggS":
		info, err = readOgg(s)
	case string(head[:3]) == "ID3":
		// A tag in front of FLAC frames is not the standard's, but files
		// have it.
		end := id3End(head)
		if b, _ := s.read(end, 4); string(b) == "fLaC" {
			info, err = readFLAC(s, end)
			break
		}
		info, err = readMP3(s)
	case head[0] == 0xFF && head[1]&0xE0 == 0xE0:
		info, err = readMP3(s)
	default:
		return Info{}, ErrNotAudio
	}
	if err != nil {
		return Info{}, ErrNotAudio
	}
	if info.Duration < 0 {
		info.Duration = 0
	}
	return info, nil
}

// src is the file as the parsers read it: pieces by offset, counted
// against the ceilings.
type src struct {
	r     io.ReaderAt
	size  int64
	total int64
	reads int
}

// read returns up to n bytes at off: fewer at the file's end, none past
// it. Asking for more than a piece, or more in all than a file's budget,
// is an error.
func (s *src) read(off int64, n int) ([]byte, error) {
	if off < 0 || n < 0 || n > maxPiece {
		return nil, errBudget
	}
	if off >= s.size {
		return nil, nil
	}
	if int64(n) > s.size-off {
		n = int(s.size - off)
	}
	s.total += int64(n)
	s.reads++
	if s.total > maxTotal || s.reads > maxReads {
		return nil, errBudget
	}
	buf := make([]byte, n)
	got, err := s.r.ReadAt(buf, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf[:got], nil
}

// be32, be16 and be64 read big-endian numbers; short input reads as 0.
func be16(b []byte) int {
	if len(b) < 2 {
		return 0
	}
	return int(b[0])<<8 | int(b[1])
}

func be32(b []byte) uint32 {
	if len(b) < 4 {
		return 0
	}
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

func be64(b []byte) uint64 {
	if len(b) < 8 {
		return 0
	}
	return uint64(be32(b))<<32 | uint64(be32(b[4:]))
}

func le32(b []byte) uint32 {
	if len(b) < 4 {
		return 0
	}
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

// seconds turns units at a rate into a duration, without overflow for
// any 64-bit count.
func seconds(units uint64, rate uint32) time.Duration {
	if rate == 0 {
		return 0
	}
	whole := units / uint64(rate)
	if whole > 1000*3600 {
		// More than a thousand hours is a damaged header, not a book.
		return 0
	}
	rest := units % uint64(rate)
	return time.Duration(whole)*time.Second + time.Duration(rest*uint64(time.Second)/uint64(rate))
}

// clean makes a tag's text presentable: valid UTF-8, no control
// characters, trimmed, of a bounded length.
func clean(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7F || r == 0xFEFF {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > maxRunes {
		s = string([]rune(s)[:maxRunes])
	}
	return s
}

// latin1 reads ISO 8859-1 bytes as text.
func latin1(b []byte) string {
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return string(r)
}

// utf16Text reads UTF-16 with a byte order mark, or in the order given
// when it has none.
func utf16Text(b []byte, big bool) string {
	if len(b) >= 2 {
		switch {
		case b[0] == 0xFE && b[1] == 0xFF:
			big, b = true, b[2:]
		case b[0] == 0xFF && b[1] == 0xFE:
			big, b = false, b[2:]
		}
	}
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		if big {
			u = append(u, uint16(b[i])<<8|uint16(b[i+1]))
		} else {
			u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
		}
	}
	return string(utf16.Decode(u))
}

// number reads a track or disc number: "3" or "3/12".
func number(s string) int {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "/")
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 || n > 100000 {
		return 0
	}
	return n
}

// pictureMime names a picture by its first bytes, or "" when it is not
// one a browser is given.
func pictureMime(b []byte) string {
	switch {
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return "image/jpeg"
	case len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n":
		return "image/png"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}

// PictureMime names a picture file by its first bytes (JPEG, PNG or
// WebP), or "".
func PictureMime(head []byte) string { return pictureMime(head) }

// picture locates a cover at off of n bytes, if it is a picture of a
// size worth keeping.
func (s *src) picture(off, n int64) *Picture {
	if n < 16 || n > MaxCover || off < 0 || off+n > s.size {
		return nil
	}
	head, err := s.read(off, 12)
	if err != nil {
		return nil
	}
	if m := pictureMime(head); m != "" {
		return &Picture{Offset: off, Length: n, Mime: m}
	}
	return nil
}

// setTag puts a Vorbis-style comment (FLAC, Ogg) into info.
func (info *Info) setTag(key, value string) {
	value = clean(value)
	if value == "" {
		return
	}
	switch strings.ToUpper(key) {
	case "TITLE":
		info.Title = value
	case "ALBUM":
		info.Album = value
	case "ARTIST":
		info.Artist = value
	case "ALBUMARTIST", "ALBUM ARTIST":
		info.AlbumArtist = value
	case "COMPOSER":
		info.Composer = value
	case "NARRATOR", "NARRATEDBY", "NARRATED BY", "READER":
		info.Narrator = value
	case "TRACKNUMBER", "TRACK":
		info.Track = number(value)
	case "DISCNUMBER", "DISC":
		info.Disc = number(value)
	}
}

// vorbisComments reads a Vorbis comment block (FLAC's and Ogg's are the
// same) from b, which may be cut short: what is whole is kept.
func (info *Info) vorbisComments(b []byte) {
	if len(b) < 8 {
		return
	}
	vendor := int64(le32(b))
	if vendor > int64(len(b)-8) {
		return
	}
	b = b[4+vendor:]
	count := le32(b)
	b = b[4:]
	for i := uint32(0); i < count && i < 4096 && len(b) >= 4; i++ {
		n := int64(le32(b))
		b = b[4:]
		if n > int64(len(b)) {
			return
		}
		// A long comment is a picture or lyrics: not a tag kept here.
		if n <= maxText {
			if k, v, ok := strings.Cut(string(b[:n]), "="); ok {
				info.setTag(k, v)
			}
		}
		b = b[n:]
	}
}
