package audiometa

import (
	"bytes"
	"strings"
)

// MP3: the ID3v2 tag in front (versions 2.2, 2.3 and 2.4), then the
// first audio frame, whose header gives the bit rate and whose Xing,
// Info or VBRI block, when it has one, gives the number of frames. A
// file with neither is taken as constant bit rate: its length is its
// audio bytes over that rate. An ID3v1 tag at the end fills in what the
// front tag lacks.

// maxFrames bounds the tag frames looked at.
const maxFrames = 2000

// id3End is where an ID3v2 tag whose ten-byte header is h ends.
func id3End(h []byte) int64 {
	if len(h) < 10 || string(h[:3]) != "ID3" {
		return 0
	}
	end := int64(10) + int64(synchsafe(h[6:10]))
	if h[3] == 4 && h[5]&0x10 != 0 {
		end += 10 // a footer
	}
	return end
}

// synchsafe reads four bytes of seven bits each.
func synchsafe(b []byte) uint32 {
	return uint32(b[0]&0x7F)<<21 | uint32(b[1]&0x7F)<<14 | uint32(b[2]&0x7F)<<7 | uint32(b[3]&0x7F)
}

func readMP3(s *src) (Info, error) {
	info := Info{Format: FormatMP3}
	head, err := s.read(0, 10)
	if err != nil {
		return Info{}, err
	}
	audio := int64(0)
	if len(head) == 10 && string(head[:3]) == "ID3" {
		audio = id3End(head)
		if err := readID3(s, head, min(audio, s.size), &info); err != nil {
			return Info{}, err
		}
	}
	end := s.size
	if tail, err := s.read(s.size-128, 128); err == nil && len(tail) == 128 && string(tail[:3]) == "TAG" {
		end -= 128
		id3v1(tail, &info)
	}
	// The first frame: within the first 64 KB after the tag (padding and
	// stray bytes come before it in some files).
	buf, err := s.read(audio, 64<<10)
	if err != nil {
		return Info{}, err
	}
	at := -1
	var h mpegHeader
	for i := 0; i+4 <= len(buf); i++ {
		if buf[i] != 0xFF || buf[i+1]&0xE0 != 0xE0 {
			continue
		}
		c, ok := parseMPEG(buf[i:])
		if !ok {
			continue
		}
		// A real frame is followed by another of the same kind; the
		// buffer's end is taken on trust.
		if next := i + c.length; next+4 <= len(buf) {
			n, ok := parseMPEG(buf[next:])
			if !ok || n.rate != c.rate || n.layer != c.layer {
				continue
			}
		}
		at, h = i, c
		break
	}
	if at < 0 {
		return Info{}, ErrNotAudio
	}
	first := buf[at:]
	frames := uint32(0)
	if x := 4 + h.side; x+12 <= len(first) && (string(first[x:x+4]) == "Xing" || string(first[x:x+4]) == "Info") {
		if be32(first[x+4:])&1 != 0 {
			frames = be32(first[x+8:])
		}
	} else if len(first) >= 36+18 && string(first[36:40]) == "VBRI" {
		frames = be32(first[36+14:])
	}
	switch {
	case frames > 0:
		info.Duration = seconds(uint64(frames)*uint64(h.samples), uint32(h.rate))
	case h.bitrate > 0:
		if n := end - audio - int64(at); n > 0 {
			info.Duration = seconds(uint64(n)*8, uint32(h.bitrate))
		}
	}
	return info, nil
}

// mpegHeader is an audio frame's header, as far as a length needs it.
type mpegHeader struct {
	layer   int
	bitrate int // bits a second
	rate    int // samples a second
	samples int // samples in a frame
	length  int // bytes in this frame
	side    int // bytes of side information (layer III)
}

var (
	mpegRates = [4][3]int{{11025, 12000, 8000}, {}, {22050, 24000, 16000}, {44100, 48000, 32000}}
	// Bit rates in kbit/s by row: MPEG-1 layers I, II, III, then MPEG-2
	// and 2.5 layer I, and layers II and III.
	mpegBitrates = [5][16]int{
		{0, 32, 64, 96, 128, 160, 192, 224, 256, 288, 320, 352, 384, 416, 448},
		{0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384},
		{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320},
		{0, 32, 48, 56, 64, 80, 96, 112, 128, 144, 160, 176, 192, 224, 256},
		{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160},
	}
)

// parseMPEG reads a frame header; ok false when the four bytes are not
// one.
func parseMPEG(b []byte) (mpegHeader, bool) {
	if len(b) < 4 || b[0] != 0xFF || b[1]&0xE0 != 0xE0 {
		return mpegHeader{}, false
	}
	version := int(b[1]>>3) & 3 // 0: 2.5, 2: 2, 3: 1
	layerBits := int(b[1]>>1) & 3
	bi := int(b[2] >> 4)
	ri := int(b[2]>>2) & 3
	if version == 1 || layerBits == 0 || bi == 0 || bi == 15 || ri == 3 {
		return mpegHeader{}, false
	}
	h := mpegHeader{layer: 4 - layerBits, rate: mpegRates[version][ri]}
	pad := int(b[2]>>1) & 1
	mono := b[3]>>6 == 3
	row := h.layer - 1
	if version != 3 {
		row = 3
		if h.layer != 1 {
			row = 4
		}
	}
	h.bitrate = mpegBitrates[row][bi] * 1000
	switch h.layer {
	case 1:
		h.samples = 384
		h.length = (12*h.bitrate/h.rate + pad) * 4
	case 2:
		h.samples = 1152
		h.length = 144*h.bitrate/h.rate + pad
	default:
		h.samples = 1152
		if version != 3 {
			h.samples = 576
		}
		h.length = h.samples / 8 * h.bitrate / h.rate
		h.length += pad
		switch {
		case version == 3 && mono:
			h.side = 17
		case version == 3:
			h.side = 32
		case mono:
			h.side = 9
		default:
			h.side = 17
		}
	}
	if h.length < 4 {
		return mpegHeader{}, false
	}
	return h, true
}

// readID3 walks an ID3v2 tag's frames up to end.
func readID3(s *src, head []byte, end int64, info *Info) error {
	major, flags := head[3], head[5]
	if major < 2 || major > 4 {
		return nil
	}
	// The whole tag unsynchronised: text is put right as it is read, a
	// picture is left (its bytes in the file are not the picture's).
	unsync := flags&0x80 != 0
	off := int64(10)
	if flags&0x40 != 0 && major >= 3 {
		x, err := s.read(off, 4)
		if err != nil || len(x) < 4 {
			return err
		}
		if major == 4 {
			off += int64(synchsafe(x))
		} else {
			off += 4 + int64(be32(x))
		}
	}
	hl := int64(10)
	if major == 2 {
		hl = 6
	}
	for i := 0; i < maxFrames && off+hl <= end; i++ {
		h, err := s.read(off, int(hl))
		if err != nil {
			return err
		}
		if len(h) < int(hl) || h[0] == 0 {
			return nil // padding
		}
		var id string
		var size int64
		var fflags byte
		switch major {
		case 2:
			id, size = string(h[:3]), int64(h[3])<<16|int64(h[4])<<8|int64(h[5])
		case 3:
			id, size, fflags = string(h[:4]), int64(be32(h[4:])), 0
			if h[9]&0xC0 != 0 {
				fflags = 0x0C // compressed or encrypted
			}
		default:
			id, size, fflags = string(h[:4]), int64(synchsafe(h[4:8])), h[9]
		}
		body := off + hl
		off = body + size
		if size <= 0 || off > end {
			return nil
		}
		if fflags&0x0C != 0 {
			continue // compressed or encrypted: not read
		}
		frameUnsync := unsync || (major == 4 && fflags&0x02 != 0)
		if major == 4 && fflags&0x01 != 0 {
			body, size = body+4, size-4 // a data length in front
		}
		if size <= 0 {
			continue
		}
		switch id {
		case "APIC", "PIC":
			if info.Cover == nil && !frameUnsync {
				info.Cover = id3Picture(s, body, size, id == "PIC")
			}
			continue
		}
		if id[0] != 'T' || size > maxText {
			continue
		}
		b, err := s.read(body, int(size))
		if err != nil {
			return err
		}
		if frameUnsync {
			b = bytes.ReplaceAll(b, []byte{0xFF, 0x00}, []byte{0xFF})
		}
		if len(b) < 2 {
			continue
		}
		if id == "TXXX" || id == "TXX" {
			desc, value := id3Pair(b[0], b[1:])
			info.setTag(desc, value)
			continue
		}
		value := clean(id3Text(b[0], b[1:]))
		if value == "" {
			continue
		}
		switch id {
		case "TIT2", "TT2":
			info.Title = value
		case "TALB", "TAL":
			info.Album = value
		case "TPE1", "TP1":
			info.Artist = value
		case "TPE2", "TP2":
			info.AlbumArtist = value
		case "TCOM", "TCM":
			info.Composer = value
		case "TRCK", "TRK":
			info.Track = number(value)
		case "TPOS", "TPA":
			info.Disc = number(value)
		}
	}
	return nil
}

// id3Text decodes a text frame's bytes in its encoding (0 ISO 8859-1,
// 1 UTF-16 with a mark, 2 UTF-16 big-endian, 3 UTF-8), up to the first
// end mark: version 2.4 may hold several values, and the first is kept.
func id3Text(enc byte, b []byte) string {
	var s string
	switch enc {
	case 1:
		s = utf16Text(b, false)
	case 2:
		s = utf16Text(b, true)
	case 3:
		s = string(b)
	default:
		s = latin1(b)
	}
	s, _, _ = strings.Cut(s, "\x00")
	return s
}

// id3Pair splits a TXXX frame into its description and value.
func id3Pair(enc byte, b []byte) (string, string) {
	wide := enc == 1 || enc == 2
	for i := 0; i < len(b); i++ {
		if b[i] != 0 {
			continue
		}
		if !wide {
			return id3Text(enc, b[:i]), id3Text(enc, b[i+1:])
		}
		if i%2 == 0 && i+1 < len(b) && b[i+1] == 0 {
			return id3Text(enc, b[:i]), id3Text(enc, b[i+2:])
		}
	}
	return "", ""
}

// id3Picture locates the picture inside an APIC frame (or version 2.2's
// PIC): after the encoding, the type's name, a kind byte and a
// description.
func id3Picture(s *src, body, size int64, old bool) *Picture {
	h, err := s.read(body, int(min(size, 1024)))
	if err != nil || len(h) < 8 {
		return nil
	}
	enc := h[0]
	at := 1
	if old {
		at += 3 // "JPG" or "PNG"
	} else {
		for at < len(h) && h[at] != 0 {
			at++
		}
		at++
	}
	at++ // the picture's kind
	// The description ends with one zero byte, or two in UTF-16.
	if enc == 1 || enc == 2 {
		for at+1 < len(h) && (h[at] != 0 || h[at+1] != 0) {
			at += 2
		}
		at += 2
	} else {
		for at < len(h) && h[at] != 0 {
			at++
		}
		at++
	}
	if at >= len(h) {
		return nil
	}
	return s.picture(body+int64(at), size-int64(at))
}

// id3v1 fills in what the front tag did not say from the 128 bytes at
// the end.
func id3v1(t []byte, info *Info) {
	field := func(b []byte) string {
		b, _, _ = bytes.Cut(b, []byte{0})
		return clean(latin1(b))
	}
	if info.Title == "" {
		info.Title = field(t[3:33])
	}
	if info.Artist == "" {
		info.Artist = field(t[33:63])
	}
	if info.Album == "" {
		info.Album = field(t[63:93])
	}
	if info.Track == 0 && t[125] == 0 && t[126] != 0 {
		info.Track = int(t[126])
	}
}
