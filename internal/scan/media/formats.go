package media

import (
	"bytes"
	"encoding/binary"
)

// The structure of each accepted format, walked to its last byte.

var pngMagic = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}

// newPNG: the signature, then chunks (length, type, data, CRC) up to IEND,
// with nothing after it.
func newPNG() *stepper {
	st := &stepper{need: 8}
	first := true
	st.step = func(b []byte) (int, int64, bool) {
		if first {
			first = false
			return 8, 0, bytes.Equal(b, pngMagic)
		}
		n := binary.BigEndian.Uint32(b[:4])
		typ := b[4:8]
		if n > 1<<31-1 || !letters(typ) {
			return 0, 0, false
		}
		if string(typ) == "IEND" {
			st.done = true
			// Its CRC, then the end of the file.
			return 0, int64(n) + 4, n == 0
		}
		return 8, int64(n) + 4, true
	}
	return st
}

func letters(b []byte) bool {
	for _, c := range b {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z') {
			return false
		}
	}
	return true
}

// newGIF: the header and screen descriptor (with its colour table), then
// extensions and images made of sub-blocks, then the trailer byte 0x3B and
// nothing after it.
func newGIF() *stepper {
	st := &stepper{need: 13}
	// state: 0 header, 1 block introducer, 2 extension label, 3 sub-block
	// length, 4 image descriptor, 5 LZW code size.
	state := 0
	st.step = func(b []byte) (int, int64, bool) {
		switch state {
		case 0:
			state = 1
			return 1, colourTable(b[10]), true
		case 1:
			switch b[0] {
			case 0x21:
				state = 2
				return 1, 0, true
			case 0x2C:
				state = 4
				return 9, 0, true
			case 0x3B:
				st.done = true
				return 0, 0, true
			}
			return 0, 0, false
		case 2:
			state = 3
			return 1, 0, true
		case 3:
			if b[0] == 0 {
				state = 1
				return 1, 0, true
			}
			return 1, int64(b[0]), true
		case 4:
			state = 5
			return 1, colourTable(b[8]), true
		case 5:
			if b[0] < 2 || b[0] > 11 {
				return 0, 0, false
			}
			state = 3
			return 1, 0, true
		}
		return 0, 0, false
	}
	return st
}

// colourTable is the length of the colour table a GIF packed-fields byte
// announces.
func colourTable(packed byte) int64 {
	if packed&0x80 == 0 {
		return 0
	}
	return 3 << ((packed & 7) + 1)
}

// newRIFF: one or more top-level RIFF chunks (an AVI over 1 GB adds
// "AVIX" ones), each exactly as long as it says, padded to an even
// length, and the file ending at the end of one.
func newRIFF() *stepper {
	st := &stepper{need: 12}
	first := ""
	st.step = func(b []byte) (int, int64, bool) {
		if string(b[:4]) != "RIFF" {
			return 0, 0, false
		}
		form := string(b[8:12])
		switch {
		case first == "":
			first = form
		case first == "AVI " && form == "AVIX":
			// The further parts of an AVI over 1 GB.
		default:
			return 0, 0, false
		}
		n := int64(binary.LittleEndian.Uint32(b[4:8]))
		if n < 4 {
			return 0, 0, false
		}
		st.done = true
		return 12, n - 4 + n&1, true
	}
	return st
}

// isoBrands are the ISO media file types skipped, by the major brand of
// their file-type box, with the media type they are.
var isoBrands = map[string]string{
	"isom": "video/mp4", "iso2": "video/mp4", "iso4": "video/mp4", "iso5": "video/mp4", "iso6": "video/mp4",
	"mp41": "video/mp4", "mp42": "video/mp4", "avc1": "video/mp4", "M4V ": "video/mp4", "mmp4": "video/mp4",
	"MSNV": "video/mp4", "dash": "video/mp4", "qt  ": "video/quicktime",
	"3gp4": "video/3gpp", "3gp5": "video/3gpp", "3gp6": "video/3gpp", "3g2a": "video/3gpp2",
	"M4A ": "audio/mp4", "M4B ": "audio/mp4",
	"heic": "image/heic", "heix": "image/heic", "heim": "image/heic", "heis": "image/heic", "hevc": "image/heic",
	"mif1": "image/heif", "msf1": "image/heif", "avif": "image/avif", "avis": "image/avif",
	"crx ": "image/x-canon-cr3",
}

// newISO: top-level boxes (size, type; size 1 means a 64-bit size follows,
// size 0 "to the end of the file", allowed for the last box only), each of
// a printable four-character type, the file ending at the end of one.
func newISO() walker {
	st := &stepper{need: 8}
	toEnd := false
	large := false
	var typ [4]byte
	st.step = func(b []byte) (int, int64, bool) {
		if toEnd {
			return 0, 0, false
		}
		if large {
			large = false
			n := binary.BigEndian.Uint64(b)
			if n < 16 || n > 1<<62 {
				return 0, 0, false
			}
			st.done = true
			return 8, int64(n) - 16, true
		}
		n := binary.BigEndian.Uint32(b[:4])
		copy(typ[:], b[4:8])
		if !printable(typ[:]) {
			return 0, 0, false
		}
		switch {
		case n == 1:
			large = true
			st.done = false
			return 8, 0, true
		case n == 0:
			// The rest of the file is this box: it ends wherever the file
			// does, so nothing could be appended after it, but nothing
			// but this box may follow either.
			toEnd = true
			st.done = true
			return 1, 1<<62 - 1, true
		case n < 8:
			return 0, 0, false
		}
		st.done = true
		return 8, int64(n) - 8, true
	}
	return &isoStepper{stepper: st, toEnd: &toEnd}
}

// isoStepper ends cleanly in the middle of a box that runs "to the end of
// the file".
type isoStepper struct {
	*stepper
	toEnd *bool
}

func (s *isoStepper) end() bool {
	if *s.toEnd {
		return true
	}
	return s.stepper.end()
}

func printable(b []byte) bool {
	for _, c := range b {
		if c < 0x20 || c > 0x7E {
			return false
		}
	}
	return true
}

// newOgg: pages ("OggS", version 0, a segment table) one after another to
// the end, the first carrying Opus, Vorbis, Theora or FLAC.
func newOgg() *stepper {
	st := &stepper{need: 27}
	state := 0 // 0 page header, 1 segment table, 2 first payload's start
	first := true
	var payload int64
	st.step = func(b []byte) (int, int64, bool) {
		switch state {
		case 0:
			if string(b[:4]) != "OggS" || b[4] != 0 {
				return 0, 0, false
			}
			st.done = false
			state = 1
			return int(b[26]), 0, b[26] > 0
		case 1:
			payload = 0
			for _, x := range b {
				payload += int64(x)
			}
			if first {
				first = false
				if payload < 8 {
					return 0, 0, false
				}
				state = 2
				return 8, 0, true
			}
			state = 0
			st.done = true
			return 27, payload, true
		case 2:
			if !bytes.HasPrefix(b, []byte("OpusHead")) && !bytes.HasPrefix(b, []byte("\x01vorbis")) &&
				!bytes.HasPrefix(b, []byte("\x80theora")) && !bytes.HasPrefix(b, []byte("\x7fFLAC")) {
				return 0, 0, false
			}
			state = 0
			st.done = true
			return 27, payload - 8, true
		}
		return 0, 0, false
	}
	return st
}

// jpegWalker follows a JPEG: SOI, then marker segments (each as long as
// its length says), entropy-coded data after each start of scan (where a
// 0xFF is always followed by a stuffed zero, a restart marker or the next
// marker), up to EOI, which must be the file's last two bytes.
type jpegWalker struct {
	state   int // see the constants below
	skip    int
	length  [2]byte
	lenRead int
	ended   bool
}

const (
	jpSOI       = iota // the first two bytes
	jpSOI2             // after 0xFF of SOI
	jpMarker           // expecting 0xFF
	jpCode             // after 0xFF: the marker's code (or more 0xFF fill)
	jpLength           // reading a segment's two length bytes
	jpSkip             // inside a segment's body
	jpEntropy          // inside entropy-coded data
	jpEntropyFF        // entropy data, just after 0xFF
	jpScanHead         // SOS's header body, then entropy data
)

func (j *jpegWalker) write(p []byte) bool {
	for len(p) > 0 {
		if j.ended {
			return false
		}
		switch j.state {
		case jpSOI:
			if p[0] != 0xFF {
				return false
			}
			j.state, p = jpSOI2, p[1:]
		case jpSOI2:
			if p[0] != 0xD8 {
				return false
			}
			j.state, p = jpMarker, p[1:]
		case jpMarker:
			if p[0] != 0xFF {
				return false
			}
			j.state, p = jpCode, p[1:]
		case jpCode:
			c := p[0]
			p = p[1:]
			switch {
			case c == 0xFF:
				// Fill bytes before a marker.
			case c == 0xD9:
				j.ended = true
			case c >= 0xD0 && c <= 0xD7 || c == 0x01:
				j.state = jpMarker
			case c == 0x00 || c == 0xD8:
				return false
			default:
				j.state, j.lenRead = jpLength, 0
				if c == 0xDA {
					j.state = -jpLength // SOS: entropy data follows its header
				}
			}
		case jpLength, -jpLength:
			j.length[j.lenRead] = p[0]
			j.lenRead++
			p = p[1:]
			if j.lenRead == 2 {
				n := int(binary.BigEndian.Uint16(j.length[:]))
				if n < 2 {
					return false
				}
				j.skip = n - 2
				if j.state == -jpLength {
					j.state = jpScanHead
				} else {
					j.state = jpSkip
				}
			}
		case jpSkip, jpScanHead:
			k := min(j.skip, len(p))
			j.skip -= k
			p = p[k:]
			if j.skip == 0 {
				if j.state == jpScanHead {
					j.state = jpEntropy
				} else {
					j.state = jpMarker
				}
			}
		case jpEntropy:
			i := bytes.IndexByte(p, 0xFF)
			if i < 0 {
				return true
			}
			j.state, p = jpEntropyFF, p[i+1:]
		case jpEntropyFF:
			c := p[0]
			switch {
			case c == 0x00 || c >= 0xD0 && c <= 0xD7:
				j.state, p = jpEntropy, p[1:]
			case c == 0xFF:
				p = p[1:]
			default:
				// The next marker: handled as any other.
				j.state = jpCode
			}
		}
	}
	return true
}

func (j *jpegWalker) end() bool { return j.ended }

// tripwire looks for what other programs would find inside a file that
// walks as a picture or a video: a zip's end record in the last 64 KB
// (where zip readers look, so an archive hidden anywhere a zip reader
// would open it), a RAR or 7-Zip signature anywhere (their readers search
// for it), a PDF header in the first kilobyte (PDF readers accept one
// there). Any of them sends the file to the scanner.
type tripwire struct {
	n    int64
	tail []byte // the last tailLen bytes
	hit  bool
}

// tailLen covers a zip's end record (22 bytes) and its longest comment.
const tailLen = 22 + 65535

var anywhere = [][]byte{[]byte("Rar!\x1a\x07"), []byte("7z\xbc\xaf\x27\x1c")}

func (t *tripwire) Write(p []byte) {
	if t.hit {
		return
	}
	// Signatures across the border of two writes: look at the end of the
	// tail kept plus the new bytes.
	keep := 8
	start := max(0, len(t.tail)-keep)
	joined := append(append([]byte(nil), t.tail[start:]...), p...)
	for _, sig := range anywhere {
		if bytes.Contains(joined, sig) {
			t.hit = true
			return
		}
	}
	if t.n < 1024 {
		first := append(append([]byte(nil), t.tail...), p[:min(len(p), int(1024-t.n))]...)
		if bytes.Contains(first, []byte("%PDF-")) {
			t.hit = true
			return
		}
	}
	t.n += int64(len(p))
	if len(p) >= tailLen {
		t.tail = append(t.tail[:0], p[len(p)-tailLen:]...)
		return
	}
	t.tail = append(t.tail, p...)
	if over := len(t.tail) - tailLen; over > 0 {
		t.tail = append(t.tail[:0], t.tail[over:]...)
	}
}

// clear says nothing was found, the end record included.
func (t *tripwire) clear() bool {
	return !t.hit && !bytes.Contains(t.tail, []byte("PK\x05\x06"))
}
