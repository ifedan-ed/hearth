package audiometa

import (
	"time"
)

// MP4 (.m4b, .m4a): the movie box's durations, the audio track's sample
// entry, the iTunes tags under udta/meta/ilst, and the chapters, which
// audiobooks keep in one of two places: a text track the audio track
// names as its chapters (QuickTime's way, what Apple's and most tools
// write), or a chpl box under udta (Nero's way). The first wins when a
// file has both.
//
// The boxes are walked by their headers only: the sample tables of a long
// book's audio track run to megabytes and are never read. Only the
// chapter track's tables are, and they have a row per chapter.

// maxBoxes bounds the boxes looked at in one file, and maxDepth how deep
// they nest.
const (
	maxBoxes = 20000
	maxDepth = 12
)

// box is one box: its type and where its body lies.
type box struct {
	typ       string
	body, end int64
}

// mp4 is one parse.
type mp4 struct {
	s     *src
	boxes int
	info  Info
	// movie is mvhd's duration, used when no audio track gives one.
	movie time.Duration
	// tracks as read, to find the audio track and the chapter track.
	tracks []mp4Track
	// nero are chpl's chapters.
	nero []Chapter
}

// mp4Track is what is kept of one trak.
type mp4Track struct {
	id       uint32
	handler  string
	codec    string
	scale    uint32
	duration uint64
	// chap are the track ids this track names as its chapters.
	chap []uint32
	// Where its sample tables lie (stbl's children).
	stts, stsc, stsz, stco, co64 box
}

// children calls fn for each box between off and end.
func (p *mp4) children(off, end int64, fn func(b box) error) error {
	for off+8 <= end {
		p.boxes++
		if p.boxes > maxBoxes {
			return errBudget
		}
		h, err := p.s.read(off, 16)
		if err != nil {
			return err
		}
		if len(h) < 8 {
			return nil
		}
		size := int64(be32(h))
		head := int64(8)
		switch size {
		case 0:
			size = end - off
		case 1:
			if len(h) < 16 {
				return nil
			}
			big := be64(h[8:])
			if big > uint64(end-off) {
				return nil
			}
			size, head = int64(big), 16
		}
		if size < head || size > end-off {
			// A length that leaves its parent: the walk ends here with
			// what was read.
			return nil
		}
		if err := fn(box{typ: string(h[4:8]), body: off + head, end: off + size}); err != nil {
			return err
		}
		off += size
	}
	return nil
}

func readMP4(s *src) (Info, error) {
	p := &mp4{s: s, info: Info{Format: FormatMP4}}
	found := false
	err := p.children(0, s.size, func(b box) error {
		if b.typ == "moov" && !found {
			found = true
			return p.moov(b)
		}
		return nil
	})
	if err != nil {
		return Info{}, err
	}
	if !found {
		return Info{}, ErrNotAudio
	}
	p.finish()
	return p.info, nil
}

func (p *mp4) moov(m box) error {
	return p.children(m.body, m.end, func(b box) error {
		switch b.typ {
		case "mvhd":
			scale, dur, err := p.timeHeader(b)
			if err != nil {
				return err
			}
			p.movie = seconds(dur, scale)
		case "trak":
			if len(p.tracks) >= 64 {
				return nil
			}
			var t mp4Track
			if err := p.trak(b, &t, 1); err != nil {
				return err
			}
			p.tracks = append(p.tracks, t)
		case "udta":
			return p.udta(b)
		}
		return nil
	})
}

// timeHeader reads the timescale and duration of an mvhd or mdhd.
func (p *mp4) timeHeader(b box) (uint32, uint64, error) {
	h, err := p.s.read(b.body, 36)
	if err != nil || len(h) < 20 {
		return 0, 0, err
	}
	if h[0] == 1 {
		if len(h) < 32 {
			return 0, 0, nil
		}
		return be32(h[20:]), be64(h[24:]), nil
	}
	dur := uint64(be32(h[16:]))
	if dur == 0xFFFFFFFF {
		dur = 0 // "unknown"
	}
	return be32(h[12:]), dur, nil
}

// trak reads one track, going down through mdia, minf and stbl.
func (p *mp4) trak(parent box, t *mp4Track, depth int) error {
	if depth > maxDepth {
		return nil
	}
	return p.children(parent.body, parent.end, func(b box) error {
		switch b.typ {
		case "tkhd":
			h, err := p.s.read(b.body, 24)
			if err != nil {
				return err
			}
			if len(h) >= 24 && h[0] == 1 {
				t.id = be32(h[20:])
			} else if len(h) >= 16 {
				t.id = be32(h[12:])
			}
		case "tref":
			return p.children(b.body, b.end, func(r box) error {
				if r.typ != "chap" {
					return nil
				}
				ids, err := p.s.read(r.body, int(min(r.end-r.body, 64)))
				if err != nil {
					return err
				}
				for i := 0; i+4 <= len(ids); i += 4 {
					t.chap = append(t.chap, be32(ids[i:]))
				}
				return nil
			})
		case "mdhd":
			var err error
			t.scale, t.duration, err = p.timeHeader(b)
			return err
		case "hdlr":
			h, err := p.s.read(b.body, 12)
			if err != nil {
				return err
			}
			if len(h) >= 12 {
				t.handler = string(h[8:12])
			}
		case "stsd":
			h, err := p.s.read(b.body, 16)
			if err != nil {
				return err
			}
			if len(h) >= 16 {
				t.codec = string(h[12:16])
			}
		case "stts":
			t.stts = b
		case "stsc":
			t.stsc = b
		case "stsz":
			t.stsz = b
		case "stco":
			t.stco = b
		case "co64":
			t.co64 = b
		case "mdia", "minf", "stbl":
			return p.trak(b, t, depth+1)
		}
		return nil
	})
}

// udta reads the tags and Nero's chapters.
func (p *mp4) udta(u box) error {
	return p.children(u.body, u.end, func(b box) error {
		switch b.typ {
		case "meta":
			// meta is a full box (four bytes of version and flags) in MP4
			// and a plain one in QuickTime files: told apart by where the
			// first child's type is.
			body := b.body + 4
			if h, err := p.s.read(b.body, 8); err == nil && len(h) == 8 && string(h[4:8]) == "hdlr" {
				body = b.body
			}
			return p.children(body, b.end, func(c box) error {
				if c.typ == "ilst" {
					return p.ilst(c)
				}
				return nil
			})
		case "chpl":
			return p.chpl(b)
		}
		return nil
	})
}

// ilst reads the iTunes tags: each item holds a data box whose first
// eight bytes are its type and locale.
func (p *mp4) ilst(l box) error {
	return p.children(l.body, l.end, func(item box) error {
		return p.children(item.body, item.end, func(d box) error {
			if d.typ != "data" || d.end-d.body < 8 {
				return nil
			}
			at, n := d.body+8, d.end-d.body-8
			if item.typ == "covr" {
				if p.info.Cover == nil {
					p.info.Cover = p.s.picture(at, n)
				}
				return nil
			}
			if n > maxText {
				return nil
			}
			v, err := p.s.read(at, int(n))
			if err != nil {
				return err
			}
			switch item.typ {
			case "\xa9nam":
				p.info.Title = clean(string(v))
			case "\xa9alb":
				p.info.Album = clean(string(v))
			case "\xa9ART":
				p.info.Artist = clean(string(v))
			case "aART":
				p.info.AlbumArtist = clean(string(v))
			case "\xa9wrt":
				p.info.Composer = clean(string(v))
			case "\xa9nrt":
				p.info.Narrator = clean(string(v))
			case "trkn":
				if len(v) >= 4 {
					p.info.Track = be16(v[2:])
				}
			case "disk":
				if len(v) >= 4 {
					p.info.Disc = be16(v[2:])
				}
			}
			return nil
		})
	})
}

// chpl reads Nero's chapter list: a count, then for each chapter its
// start in units of 100 ns and a title of up to 255 bytes.
func (p *mp4) chpl(b box) error {
	n := min(b.end-b.body, maxPiece)
	d, err := p.s.read(b.body, int(n))
	if err != nil || len(d) < 5 {
		return err
	}
	at := 4
	if d[0] == 1 {
		at = 8
	}
	if at >= len(d) {
		return nil
	}
	count := int(d[at])
	at++
	for i := 0; i < count && at+9 <= len(d); i++ {
		start := be64(d[at:])
		tl := int(d[at+8])
		at += 9
		if at+tl > len(d) {
			break
		}
		p.nero = append(p.nero, Chapter{Title: clean(string(d[at : at+tl])), Start: seconds(start, 10_000_000)})
		at += tl
	}
	return nil
}

// finish chooses the audio track and the chapters.
func (p *mp4) finish() {
	var audio *mp4Track
	for i := range p.tracks {
		if p.tracks[i].handler == "soun" {
			audio = &p.tracks[i]
			break
		}
	}
	p.info.Duration = p.movie
	if audio != nil {
		p.info.Codec = audio.codec
		p.info.Protected = audio.codec == "drms" || audio.codec == "aavd" || audio.codec == "enca"
		if d := seconds(audio.duration, audio.scale); d > 0 {
			p.info.Duration = d
		}
	}
	// The chapter track: one a track names in tref/chap.
	for i := range p.tracks {
		for _, id := range p.tracks[i].chap {
			for j := range p.tracks {
				if p.tracks[j].id == id && j != i && len(p.info.Chapters) == 0 {
					p.info.Chapters = p.textChapters(&p.tracks[j])
				}
			}
		}
	}
	if len(p.info.Chapters) == 0 {
		p.info.Chapters = p.nero
	}
	p.info.Chapters = tidyChapters(p.info.Chapters, p.info.Duration)
}

// table reads a sample table's rows: a full box's version and flags,
// skip more bytes, a count, then count rows of width bytes. A table
// longer than a chapter track's can be is not one, and reads as empty.
func (p *mp4) table(b box, skip, width int) ([]byte, int) {
	if b.end == 0 {
		return nil, 0
	}
	h, err := p.s.read(b.body, 8+skip)
	if err != nil || len(h) < 8+skip {
		return nil, 0
	}
	count := int64(be32(h[4+skip:]))
	if count > MaxChapters || count*int64(width) > b.end-b.body-int64(8+skip) {
		return nil, 0
	}
	rows, err := p.s.read(b.body+int64(8+skip), int(count)*width)
	if err != nil || len(rows) < int(count)*width {
		return nil, 0
	}
	return rows, int(count)
}

// textChapters reads a chapter track: each sample is a title (two bytes
// of length, then the text), and the samples' durations give the starts.
func (p *mp4) textChapters(t *mp4Track) []Chapter {
	if t.scale == 0 {
		return nil
	}
	// Starts, from the durations (stts: runs of count and delta).
	var starts []uint64
	rows, n := p.table(t.stts, 0, 8)
	var at uint64
	for i := 0; i < n; i++ {
		count, delta := be32(rows[i*8:]), be32(rows[i*8+4:])
		for j := uint32(0); j < count; j++ {
			if len(starts) >= MaxChapters {
				break
			}
			starts = append(starts, at)
			at += uint64(delta)
		}
	}
	if len(starts) == 0 {
		return nil
	}
	// Sizes: one for all, or a row each.
	sizes := make([]uint32, len(starts))
	if h, err := p.s.read(t.stsz.body, 12); err == nil && len(h) == 12 && t.stsz.end > 0 {
		if uniform := be32(h[4:]); uniform != 0 {
			for i := range sizes {
				sizes[i] = uniform
			}
		} else if rows, n := p.table(t.stsz, 4, 4); n > 0 {
			for i := 0; i < n && i < len(sizes); i++ {
				sizes[i] = be32(rows[i*4:])
			}
		}
	}
	// Chunks' offsets, and how many samples each chunk holds (stsc: from
	// chunk first on, each chunk holds per samples).
	var chunks []int64
	if rows, n := p.table(t.stco, 0, 4); n > 0 {
		for i := 0; i < n; i++ {
			chunks = append(chunks, int64(be32(rows[i*4:])))
		}
	} else if rows, n := p.table(t.co64, 0, 8); n > 0 {
		for i := 0; i < n; i++ {
			chunks = append(chunks, int64(be64(rows[i*8:])&0x7FFFFFFFFFFFFFFF))
		}
	}
	runs, nruns := p.table(t.stsc, 0, 12)
	perChunk := func(chunk int) int {
		per := 1
		for i := 0; i < nruns; i++ {
			if int64(be32(runs[i*12:])) > int64(chunk)+1 {
				break
			}
			per = int(min(be32(runs[i*12+4:]), MaxChapters))
		}
		return per
	}
	out := make([]Chapter, 0, len(starts))
	sample := 0
	for c := 0; c < len(chunks) && sample < len(starts); c++ {
		off := chunks[c]
		for k := perChunk(c); k > 0 && sample < len(starts); k-- {
			out = append(out, Chapter{Title: p.textSample(off, int64(sizes[sample])), Start: seconds(starts[sample], t.scale)})
			off += int64(sizes[sample])
			sample++
		}
	}
	return out
}

// textSample reads one chapter title.
func (p *mp4) textSample(off, size int64) string {
	if size < 2 {
		return ""
	}
	b, err := p.s.read(off, int(min(size, maxText)))
	if err != nil || len(b) < 2 {
		return ""
	}
	n := min(be16(b), len(b)-2)
	text := b[2 : 2+n]
	if len(text) >= 2 && (text[0] == 0xFE && text[1] == 0xFF || text[0] == 0xFF && text[1] == 0xFE) {
		return clean(utf16Text(text, true))
	}
	return clean(string(text))
}

// tidyChapters keeps chapters that go forward in time and start before
// the end; an unnamed one stays unnamed (whoever shows it numbers it).
func tidyChapters(in []Chapter, total time.Duration) []Chapter {
	out := make([]Chapter, 0, len(in))
	var last time.Duration = -1
	for _, c := range in {
		if c.Start < 0 || c.Start <= last || (total > 0 && c.Start >= total) {
			continue
		}
		last = c.Start
		out = append(out, c)
	}
	if len(out) > MaxChapters {
		out = out[:MaxChapters]
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
