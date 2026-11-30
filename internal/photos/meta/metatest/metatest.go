// Package metatest writes made-up photos and videos with the metadata
// Photos reads: JPEGs with EXIF (dates and zones, GPS, orientation,
// camera, Apple's Live Photo identifier), HEIC containers, RAW-like TIFFs
// with an embedded preview, and QuickTime movies with Apple's keys.
//
// Tests and the sample library generator use it, so no test needs a real
// person's photo, and every case (a zone-less date, a GPS clock, a picture
// on its side) is written on purpose. Test-only code: nothing in the
// server imports it.
package metatest

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"math/rand/v2"
	"time"
)

// Photo describes a made-up photo.
type Photo struct {
	W, H int
	// Seed decides the picture (colours, shapes), so two photos differ.
	Seed uint64
	// Quality of the JPEG (default 85).
	Quality int
	// Taken is the camera's wall-clock time ("" leaves EXIF dates out).
	Taken  time.Time
	Offset string // "+02:00"; "" writes none
	// GPS, with its clock (UTC) when GPSTime is not zero.
	GPS        bool
	Lat, Lon   float64
	GPSTime    time.Time
	Orient     int // EXIF orientation, 0 writes none
	Make       string
	Model      string
	LiveID     string // Apple maker note 0x0011
	NoEXIF     bool
	Noise      bool // texture like a real photo (bigger file)
	Exposure   [2]uint32
	FNumber    [2]uint32
	ISO        uint16
	LensModel  string
	ExtraIFD0  []Tag
	ExtraExif  []Tag
	Thumbnail  []byte // an IFD1 JPEG thumbnail
	SkipPixels bool   // EXIF only, no JPEG picture (for containers)
}

// Picture draws the photo's pixels: soft gradients and circles in the
// seed's colours, with optional noise so it compresses like a camera's.
func (p Photo) Picture() image.Image {
	rng := rand.New(rand.NewPCG(p.Seed, p.Seed^0x9e3779b97f4a7c15))
	img := image.NewRGBA(image.Rect(0, 0, p.W, p.H))
	c1 := [3]float64{rng.Float64() * 255, rng.Float64() * 255, rng.Float64() * 255}
	c2 := [3]float64{rng.Float64() * 255, rng.Float64() * 255, rng.Float64() * 255}
	type circle struct {
		x, y, r float64
		c       [3]float64
	}
	var cs []circle
	for i := 0; i < 4; i++ {
		cs = append(cs, circle{rng.Float64() * float64(p.W), rng.Float64() * float64(p.H),
			(0.1 + rng.Float64()*0.3) * float64(min(p.W, p.H)), [3]float64{rng.Float64() * 255, rng.Float64() * 255, rng.Float64() * 255}})
	}
	for y := 0; y < p.H; y++ {
		t := float64(y) / float64(max(p.H-1, 1))
		for x := 0; x < p.W; x++ {
			var c [3]float64
			for k := 0; k < 3; k++ {
				c[k] = c1[k]*(1-t) + c2[k]*t
			}
			for _, s := range cs {
				dx, dy := float64(x)-s.x, float64(y)-s.y
				if d := math.Sqrt(dx*dx + dy*dy); d < s.r {
					a := 1 - d/s.r
					for k := 0; k < 3; k++ {
						c[k] = c[k]*(1-a) + s.c[k]*a
					}
				}
			}
			if p.Noise {
				n := (rng.Float64() - 0.5) * 40
				for k := 0; k < 3; k++ {
					c[k] += n
				}
			}
			img.SetRGBA(x, y, color.RGBA{clamp(c[0]), clamp(c[1]), clamp(c[2]), 255})
		}
	}
	return img
}

func clamp(v float64) uint8 { return uint8(max(0, min(255, v))) }

// JPEG writes the photo as a JPEG file with its EXIF.
func (p Photo) JPEG() []byte {
	q := p.Quality
	if q == 0 {
		q = 85
	}
	var pic bytes.Buffer
	_ = jpeg.Encode(&pic, p.Picture(), &jpeg.Options{Quality: q})
	b := pic.Bytes()
	if p.NoEXIF {
		return b
	}
	app1 := append([]byte("Exif\x00\x00"), p.TIFF()...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(app1)+2))
	out := append([]byte{0xFF, 0xD8}, seg...)
	out = append(out, app1...)
	return append(out, b[2:]...)
}

// Tag is one IFD entry to write.
type Tag struct {
	ID    uint16
	Type  uint16 // 2 ascii, 3 short, 4 long, 5 rational, 7 undefined
	Value any    // string, []uint16, []uint32, [][2]uint32, []byte
}

// TIFF writes the EXIF as a big-endian TIFF structure.
func (p Photo) TIFF() []byte {
	var ifd0, exif, gps []Tag
	if p.Make != "" {
		ifd0 = append(ifd0, Tag{0x010F, 2, p.Make})
	}
	if p.Model != "" {
		ifd0 = append(ifd0, Tag{0x0110, 2, p.Model})
	}
	if p.Orient != 0 {
		ifd0 = append(ifd0, Tag{0x0112, 3, []uint16{uint16(p.Orient)}})
	}
	ifd0 = append(ifd0, p.ExtraIFD0...)
	if !p.Taken.IsZero() {
		exif = append(exif, Tag{0x9003, 2, p.Taken.Format("2006:01:02 15:04:05")}, Tag{0x9004, 2, p.Taken.Format("2006:01:02 15:04:05")})
	}
	if p.Offset != "" {
		exif = append(exif, Tag{0x9011, 2, p.Offset})
	}
	if p.Exposure[1] != 0 {
		exif = append(exif, Tag{0x829A, 5, [][2]uint32{p.Exposure}})
	}
	if p.FNumber[1] != 0 {
		exif = append(exif, Tag{0x829D, 5, [][2]uint32{p.FNumber}})
	}
	if p.ISO != 0 {
		exif = append(exif, Tag{0x8827, 3, []uint16{p.ISO}})
	}
	if p.LensModel != "" {
		exif = append(exif, Tag{0xA434, 2, p.LensModel})
	}
	if p.LiveID != "" {
		exif = append(exif, Tag{0x927C, 7, AppleMakerNote(p.LiveID)})
	}
	exif = append(exif, p.ExtraExif...)
	if p.GPS {
		la, lo := math.Abs(p.Lat), math.Abs(p.Lon)
		ns, ew := "N", "E"
		if p.Lat < 0 {
			ns = "S"
		}
		if p.Lon < 0 {
			ew = "W"
		}
		gps = append(gps, Tag{1, 2, ns}, Tag{2, 5, dms(la)}, Tag{3, 2, ew}, Tag{4, 5, dms(lo)})
		if !p.GPSTime.IsZero() {
			u := p.GPSTime.UTC()
			gps = append(gps, Tag{7, 5, [][2]uint32{{uint32(u.Hour()), 1}, {uint32(u.Minute()), 1}, {uint32(u.Second()), 1}}},
				Tag{0x1D, 2, u.Format("2006:01:02")})
		}
	}
	return WriteTIFF(ifd0, exif, gps, p.Thumbnail)
}

func dms(v float64) [][2]uint32 {
	d := math.Floor(v)
	m := math.Floor((v - d) * 60)
	s := ((v-d)*60 - m) * 60
	return [][2]uint32{{uint32(d), 1}, {uint32(m), 1}, {uint32(math.Round(s * 10000)), 10000}}
}

// AppleMakerNote is an Apple maker note holding only the content
// identifier (tag 0x0011), offsets counted from the note's start.
func AppleMakerNote(id string) []byte {
	var b bytes.Buffer
	b.WriteString("Apple iOS\x00")
	b.Write([]byte{0, 1})
	b.WriteString("MM")
	// The IFD at offset 14: one entry, the string after it.
	val := append([]byte(id), 0)
	e := make([]byte, 2+12+4)
	binary.BigEndian.PutUint16(e, 1)
	binary.BigEndian.PutUint16(e[2:], 0x0011)
	binary.BigEndian.PutUint16(e[4:], 2)
	binary.BigEndian.PutUint32(e[6:], uint32(len(val)))
	binary.BigEndian.PutUint32(e[10:], uint32(14+len(e)))
	b.Write(e)
	b.Write(val)
	return b.Bytes()
}

// WriteTIFF lays out IFD0 (with pointers to the EXIF and GPS IFDs when
// they have entries) and an optional IFD1 thumbnail, big-endian.
func WriteTIFF(ifd0, exif, gps []Tag, thumb []byte) []byte {
	w := &tiffWriter{}
	w.buf.WriteString("MM\x00*")
	w.u32(8)
	// Pointers are patched once their targets are placed.
	if len(exif) > 0 {
		ifd0 = append(ifd0, Tag{0x8769, 4, []uint32{0}})
	}
	if len(gps) > 0 {
		ifd0 = append(ifd0, Tag{0x8825, 4, []uint32{0}})
	}
	ptr0 := w.ifd(ifd0)
	if len(exif) > 0 {
		w.patch(ptr0[0x8769], uint32(w.buf.Len()))
		w.ifd(exif)
	}
	if len(gps) > 0 {
		w.patch(ptr0[0x8825], uint32(w.buf.Len()))
		w.ifd(gps)
	}
	if len(thumb) > 0 {
		w.patch(w.next0, uint32(w.buf.Len()))
		ptr1 := w.ifd([]Tag{{0x0103, 3, []uint16{6}}, {0x0201, 4, []uint32{0}}, {0x0202, 4, []uint32{uint32(len(thumb))}}})
		w.patch(ptr1[0x0201], uint32(w.buf.Len()))
		w.buf.Write(thumb)
	}
	return w.buf.Bytes()
}

type tiffWriter struct {
	buf   bytes.Buffer
	next0 int // where IFD0's "next IFD" word is
	ifds  int
}

func (w *tiffWriter) u32(v uint32) { _ = binary.Write(&w.buf, binary.BigEndian, v) }

func (w *tiffWriter) patch(at int, v uint32) {
	binary.BigEndian.PutUint32(w.buf.Bytes()[at:], v)
}

// ifd writes one IFD with its out-of-line values after it, returning
// where each tag's value word is (to patch pointers).
func (w *tiffWriter) ifd(tags []Tag) map[uint16]int {
	pos := map[uint16]int{}
	start := w.buf.Len()
	n := len(tags)
	dataAt := start + 2 + n*12 + 4
	var data bytes.Buffer
	var ifd bytes.Buffer
	_ = binary.Write(&ifd, binary.BigEndian, uint16(n))
	for i, t := range tags {
		val, count := encode(t)
		e := make([]byte, 12)
		binary.BigEndian.PutUint16(e, t.ID)
		binary.BigEndian.PutUint16(e[2:], t.Type)
		binary.BigEndian.PutUint32(e[4:], count)
		if len(val) <= 4 {
			copy(e[8:], val)
		} else {
			binary.BigEndian.PutUint32(e[8:], uint32(dataAt+data.Len()))
			data.Write(val)
			if data.Len()%2 == 1 {
				data.WriteByte(0)
			}
		}
		pos[t.ID] = start + 2 + i*12 + 8
		ifd.Write(e)
	}
	if w.ifds == 0 {
		w.next0 = start + 2 + n*12
	}
	w.ifds++
	ifd.Write([]byte{0, 0, 0, 0})
	w.buf.Write(ifd.Bytes())
	w.buf.Write(data.Bytes())
	return pos
}

func encode(t Tag) ([]byte, uint32) {
	var b bytes.Buffer
	switch v := t.Value.(type) {
	case string:
		b.WriteString(v)
		b.WriteByte(0)
		return b.Bytes(), uint32(b.Len())
	case []byte:
		return v, uint32(len(v))
	case []uint16:
		for _, x := range v {
			_ = binary.Write(&b, binary.BigEndian, x)
		}
		return b.Bytes(), uint32(len(v))
	case []uint32:
		for _, x := range v {
			_ = binary.Write(&b, binary.BigEndian, x)
		}
		return b.Bytes(), uint32(len(v))
	case [][2]uint32:
		for _, x := range v {
			_ = binary.Write(&b, binary.BigEndian, x[0])
			_ = binary.Write(&b, binary.BigEndian, x[1])
		}
		return b.Bytes(), uint32(len(v))
	}
	panic(fmt.Sprintf("metatest: tag %#x: unsupported value %T", t.ID, t.Value))
}

// RAW writes a TIFF-based "RAW" (as DNG and NEF are): IFD0 with the
// camera, EXIF with the date, and a SubIFD holding an embedded JPEG
// preview of the photo, the way cameras store theirs.
func (p Photo) RAW() []byte {
	prev := p
	prev.NoEXIF = true
	jp := prev.JPEG()
	// Lay out: header, IFD0 (Make, Model, Orientation, ExifIFD, SubIFDs),
	// EXIF IFD, SubIFD (compression 7, strip = the JPEG), the JPEG.
	var exif []Tag
	if !p.Taken.IsZero() {
		exif = append(exif, Tag{0x9003, 2, p.Taken.Format("2006:01:02 15:04:05")})
	}
	if p.Offset != "" {
		exif = append(exif, Tag{0x9011, 2, p.Offset})
	}
	ifd0 := []Tag{{0x00FE, 4, []uint32{1}}, {0x010F, 2, orDefault(p.Make, "Testcam")}, {0x0110, 2, orDefault(p.Model, "R1")}}
	if p.Orient != 0 {
		ifd0 = append(ifd0, Tag{0x0112, 3, []uint16{uint16(p.Orient)}})
	}
	ifd0 = append(ifd0, Tag{0x8769, 4, []uint32{0}}, Tag{0x014A, 4, []uint32{0}})
	w := &tiffWriter{}
	w.buf.WriteString("MM\x00*")
	w.u32(8)
	ptr := w.ifd(ifd0)
	w.patch(ptr[0x8769], uint32(w.buf.Len()))
	w.ifd(exif)
	w.patch(ptr[0x014A], uint32(w.buf.Len()))
	sub := w.ifd([]Tag{{0x00FE, 4, []uint32{0}}, {0x0100, 4, []uint32{uint32(p.W)}}, {0x0101, 4, []uint32{uint32(p.H)}},
		{0x0103, 3, []uint16{7}}, {0x0111, 4, []uint32{0}}, {0x0117, 4, []uint32{uint32(len(jp))}}})
	w.patch(sub[0x0111], uint32(w.buf.Len()))
	w.buf.Write(jp)
	return w.buf.Bytes()
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
