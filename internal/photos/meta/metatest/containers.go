package metatest

import (
	"bytes"
	"encoding/binary"
	"time"
)

// bx writes one box.
func bx(typ string, parts ...[]byte) []byte {
	var b bytes.Buffer
	n := 8
	for _, p := range parts {
		n += len(p)
	}
	_ = binary.Write(&b, binary.BigEndian, uint32(n))
	b.WriteString(typ)
	for _, p := range parts {
		b.Write(p)
	}
	return b.Bytes()
}

func u16(v uint16) []byte { b := make([]byte, 2); binary.BigEndian.PutUint16(b, v); return b }
func u32(v uint32) []byte { b := make([]byte, 4); binary.BigEndian.PutUint32(b, v); return b }

// HEIC writes a HEIF container with a primary item of w x h (stored size),
// turned by irot quarter turns, and the photo's EXIF as an Exif item. The
// coded picture itself is left out: the metadata reader never decodes.
func (p Photo) HEIC(turns int) []byte {
	exifPayload := append(u32(6), append([]byte("Exif\x00\x00"), p.TIFF()...)...)
	ftyp := bx("ftyp", []byte("heic"), u32(0), []byte("mif1heic"))
	pitm := bx("pitm", []byte{0, 0, 0, 0}, u16(1))
	infe := func(id uint16, typ string) []byte {
		return bx("infe", []byte{2, 0, 0, 0}, u16(id), u16(0), []byte(typ), []byte{0})
	}
	iinf := bx("iinf", []byte{0, 0, 0, 0}, u16(2), infe(1, "hvc1"), infe(2, "Exif"))
	ispe := bx("ispe", []byte{0, 0, 0, 0}, u32(uint32(p.W)), u32(uint32(p.H)))
	irot := bx("irot", []byte{byte(turns & 3)})
	ipco := bx("ipco", ispe, irot)
	ipma := bx("ipma", []byte{0, 0, 0, 0}, u32(1), u16(1), []byte{2, 1, 2})
	iprp := bx("iprp", ipco, ipma)
	// iloc v0, offset 4 bytes, length 4 bytes, base 0: item 2 (Exif) at
	// an offset patched below; item 1 a single empty extent.
	ilocBody := func(exifAt uint32) []byte {
		var b bytes.Buffer
		b.Write([]byte{0, 0, 0, 0, 0x44, 0x00})
		b.Write(u16(2))
		b.Write(u16(1))
		b.Write(u16(0))
		b.Write(u16(1))
		b.Write(u32(0))
		b.Write(u32(0))
		b.Write(u16(2))
		b.Write(u16(0))
		b.Write(u16(1))
		b.Write(u32(exifAt))
		b.Write(u32(uint32(len(exifPayload))))
		return b.Bytes()
	}
	hdlr := bx("hdlr", []byte{0, 0, 0, 0}, u32(0), []byte("pict"), make([]byte, 12), []byte{0})
	build := func(exifAt uint32) []byte {
		meta := bx("meta", []byte{0, 0, 0, 0}, hdlr, pitm, bx("iloc", ilocBody(exifAt)), iinf, iprp)
		return append(ftyp, meta...)
	}
	head := build(0)
	at := uint32(len(head) + 8) // after the mdat header
	head = build(at)
	return append(head, bx("mdat", exifPayload)...)
}

// Movie describes a made-up QuickTime movie.
type Movie struct {
	W, H     int
	Duration time.Duration
	// Created is the instant in mvhd (UTC); zero writes 0.
	Created time.Time
	// Apple's keys ("" leaves one out).
	CreationDate string // "2024-06-01T18:30:12+0200"
	Location     string // "+37.3318-122.0312+012.345/"
	LiveID       string
	Make, Model  string
	// Quarter turn in the track matrix.
	Turned bool
	// Android's udta location.
	XYZ string
}

// MOV writes the movie's boxes (no media data: the reader never decodes).
func (m Movie) MOV() []byte {
	const scale = 600
	created := uint32(0)
	if !m.Created.IsZero() {
		created = uint32(m.Created.Unix() + 2082844800)
	}
	dur := uint32(m.Duration * scale / time.Second)
	mvhd := bx("mvhd", []byte{0, 0, 0, 0}, u32(created), u32(created), u32(scale), u32(dur), make([]byte, 80))
	matrix := func() []byte {
		var b bytes.Buffer
		a, bb, c, d := uint32(0x10000), uint32(0), uint32(0), uint32(0x10000)
		if m.Turned {
			a, bb, c, d = 0, 0x10000, 0xFFFF0000, 0
		}
		for _, v := range []uint32{a, bb, 0, c, d, 0, 0, 0, 0x40000000} {
			b.Write(u32(v))
		}
		return b.Bytes()
	}
	tkhd := bx("tkhd", []byte{0, 0, 0, 3}, u32(created), u32(created), u32(1), u32(0), u32(dur), make([]byte, 16), matrix(),
		u32(uint32(m.W)<<16), u32(uint32(m.H)<<16))
	hdlr := bx("hdlr", []byte{0, 0, 0, 0}, u32(0), []byte("vide"), make([]byte, 12), []byte{0})
	trak := bx("trak", tkhd, bx("mdia", hdlr))
	var keys, vals [][]byte
	add := func(k, v string) {
		if v == "" {
			return
		}
		keys = append(keys, bx("mdta", []byte(k))) // size + "mdta" + key, as the keys box wants
		data := bx("data", u32(1), u32(0), []byte(v))
		vals = append(vals, bx(string(u32(uint32(len(keys)))), data))
	}
	add("com.apple.quicktime.creationdate", m.CreationDate)
	add("com.apple.quicktime.location.ISO6709", m.Location)
	add("com.apple.quicktime.content.identifier", m.LiveID)
	add("com.apple.quicktime.make", m.Make)
	add("com.apple.quicktime.model", m.Model)
	parts := [][]byte{mvhd, trak}
	if len(keys) > 0 {
		kb := append([]byte{0, 0, 0, 0}, u32(uint32(len(keys)))...)
		for _, k := range keys {
			kb = append(kb, k...)
		}
		mhdlr := bx("hdlr", []byte{0, 0, 0, 0}, u32(0), []byte("mdta"), make([]byte, 12), []byte{0})
		ilst := bx("ilst", vals...)
		parts = append(parts, bx("meta", mhdlr, bx("keys", kb), ilst))
	}
	if m.XYZ != "" {
		xyz := bx("\xa9xyz", u16(uint16(len(m.XYZ))), u16(0x15c7), []byte(m.XYZ))
		parts = append(parts, bx("udta", xyz))
	}
	ftyp := bx("ftyp", []byte("qt  "), u32(0), []byte("qt  "))
	return append(append(ftyp, bx("mdat")...), bx("moov", parts...)...)
}
