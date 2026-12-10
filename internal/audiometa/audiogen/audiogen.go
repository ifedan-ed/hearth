// Package audiogen makes small, real audio files for tests: FLAC, an
// MP4 audiobook (.m4b) with chapters, tags and a cover, MP3 and Ogg.
// Every file is mostly silence, so an hour of audio is a few kilobytes,
// with a short tone where asked (a chapter's start), and each is written
// byte by byte here: no encoder, no program, the same bytes for the same
// arguments. Browsers play them (the .m4b holds FLAC, which the test
// browsers decode; a real one holds AAC, which the parser reads the same
// way), and internal/audiometa reads them back.
package audiogen

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
)

// Tags are the tags written into a file. Empty ones are left out.
type Tags struct {
	Title, Album, Artist, AlbumArtist, Composer, Narrator string
	Track, Disc                                           int
	// Cover is a picture's bytes (PNG makes one).
	Cover []byte
}

// PNG is a w by h picture of one colour.
func PNG(w, h int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, 255
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// FLAC's shape here: one channel, 16 bits, 8000 samples a second, in
// frames of 4000 samples, so a frame is half a second.
const (
	flacRate  = 8000
	flacBlock = 4000
	// FrameSeconds is how long one FLAC frame lasts: lengths are whole
	// numbers of it.
	FrameSeconds = 0.5
)

// crc8 is FLAC's header checksum (polynomial 0x07).
func crc8(b []byte) byte {
	var c byte
	for _, x := range b {
		c ^= x
		for range 8 {
			if c&0x80 != 0 {
				c = c<<1 ^ 0x07
			} else {
				c <<= 1
			}
		}
	}
	return c
}

// crc16 is FLAC's frame checksum (polynomial 0x8005).
func crc16(b []byte) uint16 {
	var c uint16
	for _, x := range b {
		c ^= uint16(x) << 8
		for range 8 {
			if c&0x8000 != 0 {
				c = c<<1 ^ 0x8005
			} else {
				c <<= 1
			}
		}
	}
	return c
}

// utf8Number is FLAC's frame number, written as UTF-8 writes a code
// point.
func utf8Number(n uint32) []byte {
	switch {
	case n < 0x80:
		return []byte{byte(n)}
	case n < 0x800:
		return []byte{0xC0 | byte(n>>6), 0x80 | byte(n&0x3F)}
	case n < 0x10000:
		return []byte{0xE0 | byte(n>>12), 0x80 | byte(n>>6&0x3F), 0x80 | byte(n&0x3F)}
	default:
		return []byte{0xF0 | byte(n>>18), 0x80 | byte(n>>12&0x3F), 0x80 | byte(n>>6&0x3F), 0x80 | byte(n&0x3F)}
	}
}

// flacFrame is frame n: silence (one constant sample for the whole
// frame), or a 440 Hz tone written sample by sample.
func flacFrame(n uint32, tone bool) []byte {
	f := []byte{0xFF, 0xF8, 0x74, 0x08}
	f = append(f, utf8Number(n)...)
	f = append(f, byte((flacBlock-1)>>8), byte((flacBlock-1)&0xFF))
	f = append(f, crc8(f))
	if tone {
		f = append(f, 0x02) // a verbatim subframe
		for i := range flacBlock {
			// Fading in and out over the frame, so it does not click.
			v := int16(6000 * math.Sin(math.Pi*float64(i)/flacBlock) * math.Sin(2*math.Pi*440*float64(i)/flacRate))
			f = append(f, byte(uint16(v)>>8), byte(uint16(v)))
		}
	} else {
		f = append(f, 0x00, 0x00, 0x00) // a constant subframe: sample 0
	}
	c := crc16(f)
	return append(f, byte(c>>8), byte(c))
}

// flacFrames are the frames of seconds of audio, with a tone in the
// frame that starts at each of tones (seconds), or in every frame when
// loud.
func flacFrames(seconds float64, tones []float64, loud bool) [][]byte {
	n := max(int(math.Round(seconds/FrameSeconds)), 1)
	at := map[int]bool{}
	for _, t := range tones {
		at[int(math.Round(t/FrameSeconds))] = true
	}
	out := make([][]byte, n)
	for i := range out {
		out[i] = flacFrame(uint32(i), loud || at[i])
	}
	return out
}

// streamInfo is FLAC's STREAMINFO block for frames.
func streamInfo(frames [][]byte) []byte {
	lo, hi := len(frames[0]), 0
	for _, f := range frames {
		lo, hi = min(lo, len(f)), max(hi, len(f))
	}
	samples := uint64(len(frames)) * flacBlock
	b := make([]byte, 34)
	binary.BigEndian.PutUint16(b[0:], flacBlock)
	binary.BigEndian.PutUint16(b[2:], flacBlock)
	b[4], b[5], b[6] = byte(lo>>16), byte(lo>>8), byte(lo)
	b[7], b[8], b[9] = byte(hi>>16), byte(hi>>8), byte(hi)
	// 20 bits of rate, 3 of channels less one, 5 of bits less one, 36 of
	// samples.
	v := uint64(flacRate)<<44 | uint64(0)<<41 | uint64(15)<<36 | samples
	binary.BigEndian.PutUint64(b[10:], v)
	return b
}

// vorbisComments is a Vorbis comment block for tags.
func vorbisComments(t Tags) []byte {
	var list []string
	add := func(k, v string) {
		if v != "" {
			list = append(list, k+"="+v)
		}
	}
	add("TITLE", t.Title)
	add("ALBUM", t.Album)
	add("ARTIST", t.Artist)
	add("ALBUMARTIST", t.AlbumArtist)
	add("COMPOSER", t.Composer)
	add("NARRATOR", t.Narrator)
	if t.Track > 0 {
		add("TRACKNUMBER", itoa(t.Track))
	}
	if t.Disc > 0 {
		add("DISCNUMBER", itoa(t.Disc))
	}
	var b []byte
	b = le32(b, 6)
	b = append(b, "hearth"...)
	b = le32(b, uint32(len(list)))
	for _, c := range list {
		b = le32(b, uint32(len(c)))
		b = append(b, c...)
	}
	return b
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var d []byte
	for ; n > 0; n /= 10 {
		d = append([]byte{byte('0' + n%10)}, d...)
	}
	return string(d)
}

func le32(b []byte, v uint32) []byte { return binary.LittleEndian.AppendUint32(b, v) }
func be32(b []byte, v uint32) []byte { return binary.BigEndian.AppendUint32(b, v) }
func be16(b []byte, v uint16) []byte { return binary.BigEndian.AppendUint16(b, v) }

// flacBlockHeader heads a metadata block of kind and length n.
func flacBlockHeader(kind byte, last bool, n int) []byte {
	if last {
		kind |= 0x80
	}
	return []byte{kind, byte(n >> 16), byte(n >> 8), byte(n)}
}

// FLAC is a FLAC file of seconds of audio (rounded to half seconds) with
// tags.
func FLAC(t Tags, seconds float64) []byte {
	frames := flacFrames(seconds, []float64{0}, false)
	out := []byte("fLaC")
	si := streamInfo(frames)
	out = append(out, flacBlockHeader(0, false, len(si))...)
	out = append(out, si...)
	if len(t.Cover) > 0 {
		var p []byte
		p = be32(p, 3) // front cover
		p = be32(p, 9)
		p = append(p, "image/png"...)
		p = be32(p, 0)
		p = append(p, make([]byte, 16)...)
		p = be32(p, uint32(len(t.Cover)))
		p = append(p, t.Cover...)
		out = append(out, flacBlockHeader(6, false, len(p))...)
		out = append(out, p...)
	}
	vc := vorbisComments(t)
	out = append(out, flacBlockHeader(4, true, len(vc))...)
	out = append(out, vc...)
	for _, f := range frames {
		out = append(out, f...)
	}
	return out
}
