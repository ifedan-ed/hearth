package audiogen

import (
	"math"
	"unicode/utf16"
)

// MP3's shape here: MPEG-2 layer III, one channel, 16000 samples a
// second at 8 kbit/s, so a frame is 36 bytes and 36 ms. A frame whose
// side information and data are all zero decodes to silence.
const (
	mp3Frame = 36
	// MP3FrameSeconds is how long one MP3 frame lasts.
	MP3FrameSeconds = 0.036
)

var mp3Header = []byte{0xFF, 0xF3, 0x18, 0xC0}

// MP3 describes an MP3 file to make.
type MP3 struct {
	Tags    Tags
	Seconds float64
	// Info writes the first frame as an Info block naming the number of
	// frames, as encoders do; without it a reader works the length out
	// from the bit rate.
	Info bool
	// V24 writes the tag as ID3v2.4 with UTF-8 text; otherwise ID3v2.3
	// with UTF-16.
	V24 bool
	// NoTag leaves the tag out altogether.
	NoTag bool
}

// Bytes writes the file.
func (m MP3) Bytes() []byte {
	var out []byte
	if !m.NoTag {
		out = m.id3()
	}
	n := max(int(math.Round(m.Seconds/MP3FrameSeconds)), 1)
	if m.Info {
		f := make([]byte, mp3Frame)
		copy(f, mp3Header)
		copy(f[13:], "Info")
		copy(f[17:], u32s(1, uint32(n)))
		out = append(out, f...)
	}
	frame := make([]byte, mp3Frame)
	copy(frame, mp3Header)
	for range n {
		out = append(out, frame...)
	}
	return out
}

// id3 is the ID3v2 tag.
func (m MP3) id3() []byte {
	size := func(n int) []byte {
		if m.V24 {
			return synchsafe(n)
		}
		return u32s(uint32(n))
	}
	text := func(s string) []byte {
		if m.V24 {
			return append([]byte{3}, s...)
		}
		b := []byte{1, 0xFF, 0xFE}
		for _, u := range utf16.Encode([]rune(s)) {
			b = append(b, byte(u), byte(u>>8))
		}
		return b
	}
	var frames []byte
	add := func(id string, body []byte) {
		frames = append(frames, id...)
		frames = append(frames, size(len(body))...)
		frames = append(frames, 0, 0)
		frames = append(frames, body...)
	}
	str := func(id, v string) {
		if v != "" {
			add(id, text(v))
		}
	}
	t := m.Tags
	str("TIT2", t.Title)
	str("TALB", t.Album)
	str("TPE1", t.Artist)
	str("TPE2", t.AlbumArtist)
	str("TCOM", t.Composer)
	if t.Track > 0 {
		str("TRCK", itoa(t.Track))
	}
	if t.Disc > 0 {
		str("TPOS", itoa(t.Disc))
	}
	if t.Narrator != "" {
		add("TXXX", append([]byte("\x00NARRATOR\x00"), t.Narrator...))
	}
	if len(t.Cover) > 0 {
		add("APIC", append([]byte("\x00image/png\x00\x03\x00"), t.Cover...))
	}
	frames = append(frames, make([]byte, 64)...) // padding, as taggers leave
	version := byte(3)
	if m.V24 {
		version = 4
	}
	head := append([]byte{'I', 'D', '3', version, 0, 0}, synchsafe(len(frames))...)
	return append(head, frames...)
}

func synchsafe(n int) []byte {
	return []byte{byte(n >> 21 & 0x7F), byte(n >> 14 & 0x7F), byte(n >> 7 & 0x7F), byte(n & 0x7F)}
}

// oggCRC is Ogg's page checksum (polynomial 0x04C11DB7, no reflection).
func oggCRC(b []byte) uint32 {
	var c uint32
	for _, x := range b {
		c ^= uint32(x) << 24
		for range 8 {
			if c&0x80000000 != 0 {
				c = c<<1 ^ 0x04C11DB7
			} else {
				c <<= 1
			}
		}
	}
	return c
}

// oggPage is one page holding whole packets.
func oggPage(serial, seq uint32, granule uint64, kind byte, packets ...[]byte) []byte {
	var segs, body []byte
	for _, p := range packets {
		n := len(p)
		for ; n >= 255; n -= 255 {
			segs = append(segs, 255)
		}
		segs = append(segs, byte(n))
		body = append(body, p...)
	}
	h := append([]byte("OggS"), 0, kind)
	h = le32(le32(h, uint32(granule)), uint32(granule>>32))
	h = le32(le32(le32(h, serial), seq), 0)
	h = append(h, byte(len(segs)))
	h = append(h, segs...)
	h = append(h, body...)
	c := oggCRC(h)
	h[22], h[23], h[24], h[25] = byte(c), byte(c>>8), byte(c>>16), byte(c>>24)
	return h
}

// opusPreSkip is the samples a decoder drops at the start.
const opusPreSkip = 312

// OggOpus is an Ogg file of seconds of silence (whole seconds) with
// tags, in the codec its name says: one that plays.
func OggOpus(t Tags, seconds int) []byte {
	head := append([]byte("OpusHead"), 1, 1, byte(opusPreSkip&0xFF), byte(opusPreSkip>>8))
	head = le32(head, 48000)
	head = append(head, 0, 0, 0)
	out := oggPage(7, 0, 0, 2, head)
	out = append(out, oggPage(7, 1, 0, 0, append([]byte("OpusTags"), vorbisComments(t)...))...)
	// A 20 ms frame of silence, fifty to a page: a second a page.
	silence := []byte{0xF8, 0xFF, 0xFE}
	packets := make([][]byte, 50)
	for i := range packets {
		packets[i] = silence
	}
	for s := 1; s <= max(seconds, 1); s++ {
		kind := byte(0)
		if s == max(seconds, 1) {
			kind = 4 // the stream's last page
		}
		out = append(out, oggPage(7, uint32(s+1), uint64(s)*48000+opusPreSkip, kind, packets...)...)
	}
	return out
}

// VorbisHead is the start and end of an Ogg Vorbis file, enough to read
// its tags and length from and not enough to play: the codec's setup
// packet, which a decoder needs, is not written.
func VorbisHead(t Tags, seconds int) []byte {
	id := append([]byte("\x01vorbis"), 0, 0, 0, 0, 1)
	id = le32(id, 44100)
	id = append(id, make([]byte, 12)...)
	id = append(id, 0xB8, 1)
	out := oggPage(9, 0, 0, 2, id)
	out = append(out, oggPage(9, 1, 0, 0, append(append([]byte("\x03vorbis"), vorbisComments(t)...), 1))...)
	return append(out, oggPage(9, 2, uint64(seconds)*44100, 4, make([]byte, 32))...)
}
