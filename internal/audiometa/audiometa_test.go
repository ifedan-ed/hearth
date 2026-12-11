package audiometa_test

import (
	"bytes"
	"image/color"
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"hearth/internal/audiometa"
	"hearth/internal/audiometa/audiogen"
)

var cover = audiogen.PNG(8, 8, color.RGBA{R: 200, G: 80, B: 40, A: 255})

func read(t *testing.T, data []byte) audiometa.Info {
	t.Helper()
	info, err := audiometa.Read(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return info
}

// near says whether a duration is within tol of want seconds.
func near(d time.Duration, want, tol float64) bool {
	return math.Abs(d.Seconds()-want) <= tol
}

// coverIs checks that the located picture is the picture written.
func coverIs(t *testing.T, data []byte, p *audiometa.Picture) {
	t.Helper()
	if p == nil {
		t.Fatal("no cover located")
	}
	if p.Mime != "image/png" || !bytes.Equal(data[p.Offset:p.Offset+p.Length], cover) {
		t.Errorf("cover: %s, %d bytes at %d", p.Mime, p.Length, p.Offset)
	}
}

var bookTags = audiogen.Tags{Title: "The Lighthouse", Album: "The Lighthouse", Artist: "Ada Példa", Composer: "Noor Reader", Track: 2, Disc: 1, Cover: cover}

var bookChapters = []audiogen.Chapter{{Title: "Opening", Start: 0}, {Title: "The Stairs", Start: 20}, {Title: "Ünïcode Lamp", Start: 45.5}}

// TestM4B: an .m4b's tags, length, cover and chapters, from a chapter
// track and from Nero's list, with the movie box first and last.
func TestM4B(t *testing.T) {
	for _, c := range []struct {
		name string
		m    audiogen.M4B
	}{
		{"chapter track", audiogen.M4B{}},
		{"movie box last", audiogen.M4B{MoovLast: true}},
		{"nero", audiogen.M4B{Nero: true}},
		{"aac entry", audiogen.M4B{Codec: "mp4a"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.m.Tags, c.m.Seconds, c.m.Chapters = bookTags, 60, bookChapters
			data := c.m.Bytes()
			info := read(t, data)
			if info.Format != audiometa.FormatMP4 || info.Protected {
				t.Errorf("format %q protected %v", info.Format, info.Protected)
			}
			if info.Title != "The Lighthouse" || info.Artist != "Ada Példa" || info.Composer != "Noor Reader" || info.Track != 2 || info.Disc != 1 {
				t.Errorf("tags: %+v", info)
			}
			if !near(info.Duration, 60, 0.01) {
				t.Errorf("duration %v", info.Duration)
			}
			coverIs(t, data, info.Cover)
			if len(info.Chapters) != 3 {
				t.Fatalf("chapters: %+v", info.Chapters)
			}
			for i, want := range bookChapters {
				if info.Chapters[i].Title != want.Title || !near(info.Chapters[i].Start, want.Start, 0.002) {
					t.Errorf("chapter %d: %+v, want %+v", i, info.Chapters[i], want)
				}
			}
		})
	}
	// A store's encrypted audio is named as such.
	if info := read(t, audiogen.M4B{Seconds: 5, Codec: "drms"}.Bytes()); !info.Protected {
		t.Error("drms not seen as protected")
	}
	// A book without chapters has none.
	if info := read(t, audiogen.M4B{Seconds: 5}.Bytes()); len(info.Chapters) != 0 || !near(info.Duration, 5, 0.01) {
		t.Errorf("plain: %+v", info)
	}
}

// TestMP3: ID3v2.3 (UTF-16) and 2.4 (UTF-8) tags, the narrator's own
// tag, the cover, and the length from an Info block and from the bit
// rate alone.
func TestMP3(t *testing.T) {
	tags := audiogen.Tags{Title: "Kapitel Übung", Album: "Folder Book", Artist: "Ada Példa", AlbumArtist: "Ada P.", Composer: "C. Poser", Narrator: "Noor Reader", Track: 7, Disc: 2, Cover: cover}
	for _, m := range []audiogen.MP3{{Info: true}, {V24: true}, {Info: true, V24: true}, {}} {
		m.Tags, m.Seconds = tags, 90
		data := m.Bytes()
		info := read(t, data)
		if info.Format != audiometa.FormatMP3 || info.Title != tags.Title || info.Album != tags.Album || info.Artist != tags.Artist ||
			info.AlbumArtist != tags.AlbumArtist || info.Composer != tags.Composer || info.Narrator != tags.Narrator || info.Track != 7 || info.Disc != 2 {
			t.Errorf("%+v: tags %+v", m, info)
		}
		if !near(info.Duration, 90, 0.1) {
			t.Errorf("info %v v24 %v: duration %v", m.Info, m.V24, info.Duration)
		}
		coverIs(t, data, info.Cover)
	}
	// No tag at all: still an MP3 with its length.
	if info := read(t, audiogen.MP3{Seconds: 30, NoTag: true}.Bytes()); !near(info.Duration, 30, 0.1) || info.Title != "" {
		t.Errorf("untagged: %+v", info)
	}
}

// TestFLACAndOgg: FLAC's blocks, and Ogg (Opus, Vorbis).
func TestFLACAndOgg(t *testing.T) {
	tags := audiogen.Tags{Title: "Part One", Album: "A Book", Artist: "Ada", Narrator: "Noor", Track: 1, Cover: cover}
	data := audiogen.FLAC(tags, 12)
	info := read(t, data)
	if info.Format != audiometa.FormatFLAC || info.Title != "Part One" || info.Narrator != "Noor" || info.Track != 1 || !near(info.Duration, 12, 0.01) {
		t.Errorf("flac: %+v", info)
	}
	coverIs(t, data, info.Cover)

	info = read(t, audiogen.OggOpus(tags, 9))
	if info.Format != audiometa.FormatOgg || info.Codec != "opus" || info.Title != "Part One" || info.Album != "A Book" || !near(info.Duration, 9, 0.01) {
		t.Errorf("ogg: %+v", info)
	}
	info = read(t, audiogen.VorbisHead(tags, 33))
	if info.Codec != "vorbis" || info.Artist != "Ada" || !near(info.Duration, 33, 0.01) {
		t.Errorf("vorbis: %+v", info)
	}
}

// counting counts what is read through it.
type counting struct {
	r     *bytes.Reader
	bytes int64
	reads int
}

func (c *counting) ReadAt(p []byte, off int64) (int, error) {
	c.bytes += int64(len(p))
	c.reads++
	return c.r.ReadAt(p, off)
}

// TestBoundedReads: a long book is read in a few small pieces, never
// whole, wherever its movie box is.
func TestBoundedReads(t *testing.T) {
	var chapters []audiogen.Chapter
	for i := range 40 {
		chapters = append(chapters, audiogen.Chapter{Title: "Chapter", Start: float64(i) * 600})
	}
	for _, last := range []bool{false, true} {
		data := audiogen.M4B{Tags: bookTags, Seconds: 8 * 3600, Chapters: chapters, MoovLast: last}.Bytes()
		c := &counting{r: bytes.NewReader(data)}
		info, err := audiometa.Read(c, int64(len(data)))
		if err != nil || len(info.Chapters) != 40 || !near(info.Duration, 8*3600, 0.01) {
			t.Fatalf("read: %v %d chapters %v", err, len(info.Chapters), info.Duration)
		}
		if c.bytes > 64<<10 || c.reads > 400 {
			t.Errorf("movie box last %v: %d bytes in %d reads of a %d byte file", last, c.bytes, c.reads, len(data))
		}
	}
}

// TestHostile: files that lie about their lengths, loop, nest without
// end or are noise neither panic nor read much; each ends with an error
// or with what could be read.
func TestHostile(t *testing.T) {
	good := [][]byte{
		audiogen.M4B{Tags: bookTags, Seconds: 30, Chapters: bookChapters}.Bytes(),
		audiogen.M4B{Tags: bookTags, Seconds: 30, Chapters: bookChapters, Nero: true, MoovLast: true}.Bytes(),
		audiogen.MP3{Tags: bookTags, Seconds: 10, Info: true}.Bytes(),
		audiogen.MP3{Tags: bookTags, Seconds: 10, V24: true}.Bytes(),
		audiogen.FLAC(bookTags, 5),
		audiogen.OggOpus(bookTags, 3),
	}
	check := func(name string, data []byte) {
		c := &counting{r: bytes.NewReader(data)}
		start := time.Now()
		info, _ := audiometa.Read(c, int64(len(data)))
		if c.bytes > 49<<20 {
			t.Errorf("%s: read %d bytes", name, c.bytes)
		}
		if time.Since(start) > 5*time.Second {
			t.Errorf("%s: took %v", name, time.Since(start))
		}
		if len(info.Chapters) > audiometa.MaxChapters {
			t.Errorf("%s: %d chapters", name, len(info.Chapters))
		}
		if p := info.Cover; p != nil && (p.Offset < 0 || p.Length <= 0 || p.Offset+p.Length > int64(len(data))) {
			t.Errorf("%s: cover outside the file: %+v", name, p)
		}
	}
	rng := rand.New(rand.NewPCG(7, 11))
	for gi, g := range good {
		// Every prefix length class: cut short.
		for _, n := range []int{0, 1, 7, 8, 11, 12, 13, 40, len(g) / 3, len(g) / 2, len(g) - 1} {
			if n <= len(g) {
				check("cut", g[:n])
			}
		}
		// Bytes changed at random, many times; lengths set to the
		// largest and smallest values.
		for round := range 400 {
			d := bytes.Clone(g)
			for range 1 + round%6 {
				i := rng.IntN(len(d))
				switch round % 4 {
				case 0:
					d[i] = byte(rng.IntN(256))
				case 1:
					d[i] = 0xFF
				case 2:
					d[i] = 0
				default:
					// Four bytes at once: a length field's worth.
					for k := i; k < i+4 && k < len(d); k++ {
						d[k] = []byte{0xFF, 0x7F, 0x00, 0x80}[rng.IntN(4)]
					}
				}
			}
			check("changed "+string(rune('a'+gi)), d)
		}
	}
	// Noise under each format's first bytes.
	for _, head := range []string{"\x00\x00\x00\x20ftypM4B ", "fLaC", "OggS", "ID3\x04\x00\x00\x7f\x7f\x7f\x7f", "\xff\xfb\x90\x64"} {
		d := make([]byte, 1<<20)
		for i := range d {
			d[i] = byte(rng.IntN(256))
		}
		copy(d, head)
		check("noise", d)
	}
	// A movie box that holds itself, as deep as the file is long.
	var nest []byte
	for range 5000 {
		nest = append(nest, 0x7F, 0xFF, 0xFF, 0xFF, 'm', 'o', 'o', 'v')
	}
	check("nest", append([]byte("\x00\x00\x00\x10ftypM4B \x00\x00\x00\x00"), nest...))
	// A chapter table that claims four thousand million rows.
	big := audiogen.M4B{Seconds: 5, Chapters: bookChapters}.Bytes()
	if i := bytes.Index(big, []byte("stts")); i > 0 {
		at := bytes.LastIndex(big, []byte("stts"))
		copy(big[at+8:], []byte{0xFF, 0xFF, 0xFF, 0xFF})
		check("rows", big)
	}
	if _, err := audiometa.Read(bytes.NewReader([]byte("just some words, long enough to look at")), 39); err == nil {
		t.Error("text read as audio")
	}
}
