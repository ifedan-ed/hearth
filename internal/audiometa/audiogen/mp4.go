package audiogen

import "math"

// Chapter is a chapter of a generated book: its title and where it
// starts, in seconds.
type Chapter struct {
	Title string
	Start float64
}

// M4B describes an MP4 audiobook to make.
type M4B struct {
	Tags    Tags
	Seconds float64
	// Chapters, the first at 0. A tone marks each one's start.
	Chapters []Chapter
	// Codec is the audio track's sample entry: "" for FLAC, which plays;
	// anything else ("mp4a", "drms") names that entry over the same
	// bytes, for the parser's tests only.
	Codec string
	// Nero writes the chapters as a chpl box rather than a chapter
	// track.
	Nero bool
	// Loud writes a tone through the whole book rather than at the
	// chapters' starts alone: the file is then about 16 KB a second, as
	// large as a real book's, for tests of fetching it in ranges.
	Loud bool
	// MoovLast puts the movie box after the audio, as a file written in
	// one pass has it: a player must seek to the end before it can start.
	MoovLast bool
}

// box is an MP4 box of a type around its parts.
func box(typ string, parts ...[]byte) []byte {
	n := 8
	for _, p := range parts {
		n += len(p)
	}
	b := be32(nil, uint32(n))
	b = append(b, typ...)
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

// full is a box with a version and flags.
func full(typ string, version byte, flags uint32, parts ...[]byte) []byte {
	head := []byte{version, byte(flags >> 16), byte(flags >> 8), byte(flags)}
	return box(typ, append([][]byte{head}, parts...)...)
}

// u32s is numbers as big-endian 32-bit values.
func u32s(v ...uint32) []byte {
	var b []byte
	for _, x := range v {
		b = be32(b, x)
	}
	return b
}

var unityMatrix = u32s(0x00010000, 0, 0, 0, 0x00010000, 0, 0, 0, 0x40000000)

// Bytes writes the file.
func (m M4B) Bytes() []byte {
	starts := make([]float64, len(m.Chapters))
	for i, c := range m.Chapters {
		starts[i] = c.Start
	}
	frames := flacFrames(m.Seconds, starts, m.Loud)
	total := float64(len(frames)) * FrameSeconds
	// The chapter track's samples: two bytes of length, then the title.
	var titles [][]byte
	if !m.Nero {
		for _, c := range m.Chapters {
			titles = append(titles, append(be16(nil, uint16(len(c.Title))), c.Title...))
		}
	}
	var data []byte
	for _, t := range titles {
		data = append(data, t...)
	}
	textLen := len(data)
	for _, f := range frames {
		data = append(data, f...)
	}
	ftyp := box("ftyp", []byte("M4B "), u32s(0), []byte("M4B mp42isom"))
	moov := func(dataAt uint32) []byte {
		ms := uint32(math.Round(total * 1000))
		parts := [][]byte{
			full("mvhd", 0, 0, u32s(0, 0, 1000, ms, 0x00010000), []byte{1, 0}, make([]byte, 10), unityMatrix, make([]byte, 24), u32s(3)),
			m.audioTrack(frames, dataAt+uint32(textLen), len(titles) > 0),
		}
		if len(titles) > 0 {
			parts = append(parts, m.chapterTrack(titles, total, dataAt))
		}
		parts = append(parts, m.udta())
		return box("moov", parts...)
	}
	if m.MoovLast {
		out := append(ftyp, box("mdat", data)...)
		return append(out, moov(uint32(len(ftyp)+8))...)
	}
	size := len(moov(0))
	out := append(ftyp, moov(uint32(len(ftyp)+size+8))...)
	return append(out, box("mdat", data)...)
}

// track is a trak box: its header, then the media.
func track(id uint32, enabled bool, ms uint32, volume uint16, extra []byte, mdia []byte) []byte {
	flags := uint32(0)
	if enabled {
		flags = 7
	}
	tkhd := full("tkhd", 0, flags, u32s(0, 0, id, 0, ms, 0, 0), be16(be16(be16(be16(nil, 0), 0), volume), 0), unityMatrix, u32s(0, 0))
	return box("trak", tkhd, extra, mdia)
}

// media is an mdia box.
func media(scale, duration uint32, handler string, header, stbl []byte) []byte {
	dinf := box("dinf", full("dref", 0, 0, u32s(1), full("url ", 0, 1)))
	return box("mdia",
		full("mdhd", 0, 0, u32s(0, 0, scale, duration), []byte{0x55, 0xC4, 0, 0}),
		full("hdlr", 0, 0, u32s(0), []byte(handler), make([]byte, 12), []byte{0}),
		box("minf", header, dinf, stbl))
}

func (m M4B) audioTrack(frames [][]byte, dataAt uint32, chapters bool) []byte {
	codec := m.Codec
	if codec == "" {
		codec = "fLaC"
	}
	si := streamInfo(frames)
	entry := [][]byte{make([]byte, 6), be16(nil, 1), make([]byte, 8), be16(nil, 1), be16(nil, 16), u32s(0), u32s(flacRate << 16)}
	if codec == "fLaC" {
		entry = append(entry, full("dfLa", 0, 0, flacBlockHeader(0, true, len(si)), si))
	}
	sizes := u32s(0, uint32(len(frames)))
	for _, f := range frames {
		sizes = be32(sizes, uint32(len(f)))
	}
	stbl := box("stbl",
		full("stsd", 0, 0, u32s(1), box(codec, entry...)),
		full("stts", 0, 0, u32s(1, uint32(len(frames)), flacBlock)),
		full("stsc", 0, 0, u32s(1, 1, uint32(len(frames)), 1)),
		full("stsz", 0, 0, sizes),
		full("stco", 0, 0, u32s(1, dataAt)))
	var tref []byte
	if chapters {
		tref = box("tref", box("chap", u32s(2)))
	}
	samples := uint32(len(frames)) * flacBlock
	return track(1, true, samples/(flacRate/1000), 0x0100, tref,
		media(flacRate, samples, "soun", full("smhd", 0, 0, u32s(0)), stbl))
}

func (m M4B) chapterTrack(titles [][]byte, total float64, dataAt uint32) []byte {
	stts := u32s(uint32(len(titles)))
	sizes := u32s(0, uint32(len(titles)))
	for i, t := range titles {
		end := total
		if i+1 < len(m.Chapters) {
			end = m.Chapters[i+1].Start
		}
		stts = append(stts, u32s(1, uint32(math.Round((end-m.Chapters[i].Start)*1000)))...)
		sizes = be32(sizes, uint32(len(t)))
	}
	// QuickTime's text sample description, as the tools that write
	// chapter tracks have it.
	text := box("text", make([]byte, 6), be16(nil, 1), u32s(1, 0), make([]byte, 6+8+8), be16(nil, 0), be16(nil, 0), make([]byte, 1+2+6), []byte{0})
	stbl := box("stbl",
		full("stsd", 0, 0, u32s(1), text),
		full("stts", 0, 0, stts),
		full("stsc", 0, 0, u32s(1, 1, uint32(len(titles)), 1)),
		full("stsz", 0, 0, sizes),
		full("stco", 0, 0, u32s(1, dataAt)))
	ms := uint32(math.Round(total * 1000))
	gmhd := box("gmhd", full("gmin", 0, 0, be16(nil, 0x40), make([]byte, 6), u32s(0)), box("text", unityMatrix))
	return track(2, false, ms, 0, nil, media(1000, ms, "text", gmhd, stbl))
}

// udta holds the iTunes tags and, when asked, Nero's chapter list.
func (m M4B) udta() []byte {
	item := func(typ string, kind uint32, v []byte) []byte {
		if len(v) == 0 {
			return nil
		}
		return box(typ, box("data", u32s(kind, 0), v))
	}
	t := m.Tags
	var pair = func(n int) []byte {
		if n == 0 {
			return nil
		}
		return []byte{0, 0, byte(n >> 8), byte(n), 0, 0, 0, 0}
	}
	ilst := box("ilst",
		item("\xa9nam", 1, []byte(t.Title)), item("\xa9alb", 1, []byte(t.Album)), item("\xa9ART", 1, []byte(t.Artist)),
		item("aART", 1, []byte(t.AlbumArtist)), item("\xa9wrt", 1, []byte(t.Composer)), item("\xa9nrt", 1, []byte(t.Narrator)),
		item("trkn", 0, pair(t.Track)), item("disk", 0, pair(t.Disc)), item("covr", 14, t.Cover))
	parts := [][]byte{full("meta", 0, 0, full("hdlr", 0, 0, u32s(0), []byte("mdirappl"), make([]byte, 9)), ilst)}
	if m.Nero && len(m.Chapters) > 0 {
		list := []byte{byte(len(m.Chapters))}
		for _, c := range m.Chapters {
			at := uint64(math.Round(c.Start * 10_000_000))
			list = append(list, u32s(uint32(at>>32), uint32(at))...)
			list = append(list, byte(len(c.Title)))
			list = append(list, c.Title...)
		}
		parts = append(parts, full("chpl", 1, 0, u32s(0), list))
	}
	return box("udta", parts...)
}
