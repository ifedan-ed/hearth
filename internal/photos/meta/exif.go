package meta

// EXIF is a TIFF structure: a header naming the byte order, then
// directories (IFDs) of 12-byte entries, each a tag, a type, a count and
// either the value itself (4 bytes or less) or an offset to it. Offsets
// are from the TIFF header's start, which is the file's start in a TIFF
// or RAW and somewhere inside a JPEG's APP1 or a HEIC's Exif item; tiff
// below holds that base.

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

// tiff is one TIFF structure being read: the reader, where it starts in
// the file, and its byte order.
type tiff struct {
	r    io.ReaderAt
	base int64 // the file offset of the TIFF header
	size int64 // bytes readable from base
	bo   binary.ByteOrder
	// seen guards against IFD loops (an offset pointing back).
	seen map[int64]bool
}

// entry is one IFD entry.
type entry struct {
	tag, typ uint16
	count    uint32
	raw      [4]byte // the value, or its offset
}

// maxEntries bounds one IFD; real ones have tens. maxDirs bounds the IFDs
// read of one file, and so how deep SubIFDs may lie within each other:
// walkMain calls itself for each, and real files have a handful.
const (
	maxEntries = 1000
	maxDirs    = 64
)

func newTIFF(r io.ReaderAt, base, size int64) (*tiff, int64, error) {
	h, err := readAt(r, base+size, base, 8)
	if err != nil {
		return nil, 0, err
	}
	t := &tiff{r: r, base: base, size: size, seen: map[int64]bool{}}
	switch string(h[:2]) {
	case "II":
		t.bo = binary.LittleEndian
	case "MM":
		t.bo = binary.BigEndian
	default:
		return nil, 0, fmt.Errorf("meta: not a TIFF header")
	}
	return t, int64(t.bo.Uint32(h[4:8])), nil
}

// ifd reads the directory at off and the offset of the next one.
func (t *tiff) ifd(off int64) ([]entry, int64, error) {
	if off <= 0 || t.seen[off] || len(t.seen) >= maxDirs {
		return nil, 0, errBounds
	}
	t.seen[off] = true
	cb, err := readAt(t.r, t.base+t.size, t.base+off, 2)
	if err != nil {
		return nil, 0, err
	}
	n := int64(t.bo.Uint16(cb))
	if n == 0 || n > maxEntries {
		return nil, 0, errBounds
	}
	b, err := readAt(t.r, t.base+t.size, t.base+off+2, n*12+4)
	if err != nil {
		// Some writers cut the "next IFD" word: read the entries alone.
		if b, err = readAt(t.r, t.base+t.size, t.base+off+2, n*12); err != nil {
			return nil, 0, err
		}
		b = append(b, 0, 0, 0, 0)
	}
	out := make([]entry, n)
	for i := range out {
		e := b[i*12:]
		out[i] = entry{tag: t.bo.Uint16(e), typ: t.bo.Uint16(e[2:]), count: t.bo.Uint32(e[4:])}
		copy(out[i].raw[:], e[8:12])
	}
	return out, int64(t.bo.Uint32(b[n*12:])), nil
}

// typeSize is the size of one value of an EXIF type.
func typeSize(typ uint16) int64 {
	switch typ {
	case 1, 2, 6, 7: // byte, ascii, sbyte, undefined
		return 1
	case 3, 8: // short, sshort
		return 2
	case 4, 9, 11, 13: // long, slong, float, ifd
		return 4
	case 5, 10, 12: // rational, srational, double
		return 8
	}
	return 0
}

// data is an entry's value bytes, inline or at its offset (at most 64 KB).
func (t *tiff) data(e entry) ([]byte, error) {
	n := typeSize(e.typ) * int64(e.count)
	if n == 0 || n > 64<<10 {
		return nil, errBounds
	}
	if n <= 4 {
		return e.raw[:n], nil
	}
	return readAt(t.r, t.base+t.size, t.base+int64(t.bo.Uint32(e.raw[:])), n)
}

// uint reads the first value of a short or long entry.
func (t *tiff) uint(e entry) (int64, bool) {
	switch e.typ {
	case 3:
		return int64(t.bo.Uint16(e.raw[:])), true
	case 4, 13:
		return int64(t.bo.Uint32(e.raw[:])), true
	case 1:
		return int64(e.raw[0]), true
	}
	return 0, false
}

// str reads an ASCII entry, trimmed of NULs and spaces.
func (t *tiff) str(e entry) string {
	if e.typ != 2 && e.typ != 7 {
		return ""
	}
	b, err := t.data(e)
	if err != nil {
		return ""
	}
	return text(b)
}

// text is a file's bytes as text the database takes: up to the first NUL,
// what is valid UTF-8 of it, trimmed.
func text(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return strings.TrimSpace(strings.ToValidUTF8(string(b), ""))
}

// rationals reads an entry's rational values as floats.
func (t *tiff) rationals(e entry) []float64 {
	if e.typ != 5 && e.typ != 10 {
		return nil
	}
	b, err := t.data(e)
	if err != nil {
		return nil
	}
	out := make([]float64, 0, e.count)
	for i := 0; i+8 <= len(b); i += 8 {
		num, den := t.bo.Uint32(b[i:]), t.bo.Uint32(b[i+4:])
		if e.typ == 10 {
			if den == 0 {
				out = append(out, 0)
				continue
			}
			out = append(out, float64(int32(num))/float64(int32(den)))
			continue
		}
		if den == 0 {
			out = append(out, 0)
			continue
		}
		out = append(out, float64(num)/float64(den))
	}
	return out
}

// Tags read (EXIF 2.32, TIFF 6, DNG).
const (
	tagSubfileType  = 0x00FE
	tagWidth        = 0x0100
	tagHeight       = 0x0101
	tagCompression  = 0x0103
	tagMake         = 0x010F
	tagModel        = 0x0110
	tagStripOffsets = 0x0111
	tagOrientation  = 0x0112
	tagStripCounts  = 0x0117
	tagSoftware     = 0x0131
	tagDateTime     = 0x0132
	tagSubIFDs      = 0x014A
	tagJPEGOffset   = 0x0201
	tagJPEGLength   = 0x0202
	tagExposure     = 0x829A
	tagFNumber      = 0x829D
	tagExifIFD      = 0x8769
	tagGPSIFD       = 0x8825
	tagISO          = 0x8827
	tagOriginal     = 0x9003
	tagDigitized    = 0x9004
	tagOffset       = 0x9010
	tagOffsetOrig   = 0x9011
	tagFocalLength  = 0x920A
	tagMakerNote    = 0x927C
	tagPixelX       = 0xA002
	tagPixelY       = 0xA003
	tagFocal35      = 0xA405
	tagLensMake     = 0xA433
	tagLensModel    = 0xA434
	// GPS IFD.
	gpsLatRef  = 1
	gpsLat     = 2
	gpsLonRef  = 3
	gpsLon     = 4
	gpsAltRef  = 5
	gpsAlt     = 6
	gpsTime    = 7
	gpsDate    = 0x1D
	appleLive  = 0x0011 // Apple maker note: the content identifier
	maxSubIFDs = 8
)

// exifResult collects what the IFDs say, before deciding the date.
type exifResult struct {
	info            Info
	original        string // DateTimeOriginal
	digitized       string
	modified        string // IFD0 DateTime
	offsetOrig      string
	offset          string
	gpsDate         string
	gpsTime         []float64
	width, height   int64 // PixelX/YDimension, or IFD0's size
	previewOff      int64
	previewLen      int64
	previewFromBase int64 // the TIFF base the preview offset is relative to
}

// readTIFF reads a TIFF structure's IFD0, its EXIF and GPS directories,
// IFD1 and SubIFDs (for a RAW's previews).
func readTIFF(r io.ReaderAt, base, size int64) (*exifResult, error) {
	t, first, err := newTIFF(r, base, size)
	if err != nil {
		return nil, err
	}
	res := &exifResult{info: Info{Orientation: 1}}
	ifd0, next, err := t.ifd(first)
	if err != nil {
		return nil, err
	}
	t.walkMain(ifd0, res, true)
	// IFD1 (a thumbnail in JPEG; previews in some RAWs) and on.
	for i := 0; next > 0 && i < 4; i++ {
		var es []entry
		if es, next, err = t.ifd(next); err != nil {
			break
		}
		t.walkMain(es, res, false)
	}
	return res, nil
}

// walkMain reads one main IFD (IFD0, IFD1, a SubIFD).
func (t *tiff) walkMain(es []entry, res *exifResult, first bool) {
	var jpegOff, jpegLen, stripOff, stripLen, compression int64
	var w, h int64
	for _, e := range es {
		switch e.tag {
		case tagMake:
			if first {
				res.info.Make = t.str(e)
			}
		case tagModel:
			if first {
				res.info.Model = t.str(e)
			}
		case tagSoftware:
			if first {
				res.info.Software = t.str(e)
			}
		case tagOrientation:
			if v, ok := t.uint(e); ok && first && v >= 1 && v <= 8 {
				res.info.Orientation = int(v)
			}
		case tagDateTime:
			if first {
				res.modified = t.str(e)
			}
		case tagWidth:
			w, _ = t.uint(e)
		case tagHeight:
			h, _ = t.uint(e)
		case tagCompression:
			compression, _ = t.uint(e)
		case tagJPEGOffset:
			jpegOff, _ = t.uint(e)
		case tagJPEGLength:
			jpegLen, _ = t.uint(e)
		case tagStripOffsets:
			if e.count == 1 {
				stripOff, _ = t.uint(e)
			}
		case tagStripCounts:
			if e.count == 1 {
				stripLen, _ = t.uint(e)
			}
		case tagExifIFD:
			if off, ok := t.uint(e); ok {
				if sub, _, err := t.ifd(off); err == nil {
					t.walkExif(sub, res)
				}
			}
		case tagGPSIFD:
			if off, ok := t.uint(e); ok {
				if sub, _, err := t.ifd(off); err == nil {
					t.walkGPS(sub, res)
				}
			}
		case tagSubIFDs:
			b, err := t.data(e)
			if err != nil {
				continue
			}
			for i := 0; i+4 <= len(b) && i/4 < maxSubIFDs; i += 4 {
				var off int64
				if e.typ == 3 {
					off = int64(t.bo.Uint16(b[i:]))
				} else {
					off = int64(t.bo.Uint32(b[i:]))
				}
				if sub, _, err := t.ifd(off); err == nil {
					t.walkMain(sub, res, false)
				}
			}
		}
	}
	if first && res.width == 0 && w > 0 && h > 0 {
		res.width, res.height = w, h
	}
	// An embedded JPEG: the old-style pointer, or a single strip compressed
	// as JPEG (Compression 6 or 7). The largest wins: that is the preview,
	// the others are thumbnails.
	cand := func(off, n int64) {
		if off > 0 && n > res.previewLen && off+n <= t.size && t.isJPEG(off) {
			res.previewOff, res.previewLen, res.previewFromBase = off, n, t.base
		}
	}
	cand(jpegOff, jpegLen)
	if compression == 6 || compression == 7 {
		cand(stripOff, stripLen)
	}
}

func (t *tiff) isJPEG(off int64) bool {
	b, err := readAt(t.r, t.base+t.size, t.base+off, 2)
	return err == nil && b[0] == 0xFF && b[1] == 0xD8
}

// walkExif reads the EXIF directory.
func (t *tiff) walkExif(es []entry, res *exifResult) {
	for _, e := range es {
		switch e.tag {
		case tagOriginal:
			res.original = t.str(e)
		case tagDigitized:
			res.digitized = t.str(e)
		case tagOffsetOrig:
			res.offsetOrig = t.str(e)
		case tagOffset:
			res.offset = t.str(e)
		case tagExposure:
			if v := t.rationals(e); len(v) == 1 && v[0] > 0 {
				res.info.Exposure = exposure(v[0])
			}
		case tagFNumber:
			if v := t.rationals(e); len(v) == 1 {
				res.info.FNumber = round1(v[0])
			}
		case tagISO:
			if v, ok := t.uint(e); ok {
				res.info.ISO = int(v)
			}
		case tagFocalLength:
			if v := t.rationals(e); len(v) == 1 {
				res.info.FocalLength = round1(v[0])
			}
		case tagFocal35:
			if v, ok := t.uint(e); ok {
				res.info.FocalLength35 = int(v)
			}
		case tagLensModel:
			res.info.Lens = t.str(e)
		case tagPixelX:
			if v, ok := t.uint(e); ok {
				res.width = v
			}
		case tagPixelY:
			if v, ok := t.uint(e); ok {
				res.height = v
			}
		case tagMakerNote:
			res.info.LiveID = t.appleLiveID(e)
		}
	}
}

// appleLiveID reads the content identifier from an Apple maker note:
// "Apple iOS\0", a version, "MM", then an IFD whose offsets count from
// the note's own start.
func (t *tiff) appleLiveID(e entry) string {
	if e.count < 16 || e.count > 64<<10 {
		return ""
	}
	start := int64(t.bo.Uint32(e.raw[:]))
	head, err := readAt(t.r, t.base+t.size, t.base+start, 16)
	if err != nil || string(head[:10]) != "Apple iOS\x00" || string(head[12:14]) != "MM" {
		return ""
	}
	note := &tiff{r: t.r, base: t.base + start, size: int64(e.count), bo: binary.BigEndian, seen: map[int64]bool{}}
	es, _, err := note.ifd(14)
	if err != nil {
		return ""
	}
	for _, x := range es {
		if x.tag == appleLive {
			return note.str(x)
		}
	}
	return ""
}

// walkGPS reads the GPS directory.
func (t *tiff) walkGPS(es []entry, res *exifResult) {
	var lat, lon []float64
	var latRef, lonRef string
	var alt []float64
	var altBelow bool
	for _, e := range es {
		switch e.tag {
		case gpsLatRef:
			latRef = t.str(e)
		case gpsLat:
			lat = t.rationals(e)
		case gpsLonRef:
			lonRef = t.str(e)
		case gpsLon:
			lon = t.rationals(e)
		case gpsAltRef:
			if v, ok := t.uint(e); ok {
				altBelow = v == 1
			}
		case gpsAlt:
			alt = t.rationals(e)
		case gpsTime:
			res.gpsTime = t.rationals(e)
		case gpsDate:
			res.gpsDate = t.str(e)
		}
	}
	if len(lat) == 3 && len(lon) == 3 {
		la := lat[0] + lat[1]/60 + lat[2]/3600
		lo := lon[0] + lon[1]/60 + lon[2]/3600
		if strings.EqualFold(latRef, "S") {
			la = -la
		}
		if strings.EqualFold(lonRef, "W") {
			lo = -lo
		}
		// 0,0 is what cameras write when they have no fix.
		if la >= -90 && la <= 90 && lo >= -180 && lo <= 180 && (la != 0 || lo != 0) {
			res.info.Latitude, res.info.Longitude, res.info.HasGPS = la, lo, true
			if len(alt) == 1 {
				res.info.Altitude = alt[0]
				if altBelow {
					res.info.Altitude = -alt[0]
				}
			}
		}
	}
}

// finish decides the date and size from what was read.
func (res *exifResult) finish() Info {
	i := res.info
	if res.width > 0 && res.height > 0 && res.width < 1<<20 && res.height < 1<<20 {
		i.shown(int(res.width), int(res.height))
	}
	if res.previewLen > 0 {
		i.PreviewOffset, i.PreviewLength = res.previewFromBase+res.previewOff, res.previewLen
	}
	// The date: when the shutter opened, then when it was digitised, then
	// when the file was last written (some scanners and editors).
	for _, s := range []string{res.original, res.digitized, res.modified} {
		if t, ok := exifTime(s); ok {
			i.Taken, i.HasTaken = t, true
			break
		}
	}
	if !i.HasTaken {
		return i
	}
	// The zone: what the camera wrote (EXIF 2.31), else the difference
	// between the camera's clock and the GPS clock (always UTC), rounded
	// to a quarter hour, when the two are within a day.
	for _, s := range []string{res.offsetOrig, res.offset} {
		if m, ok := parseOffset(s); ok {
			i.Offset, i.HasOffset = m, true
			return i
		}
	}
	if utc, ok := gpsInstant(res.gpsDate, res.gpsTime); ok {
		d := i.Taken.Sub(utc)
		m := int(math.Round(d.Minutes()/15) * 15)
		if m >= -14*60 && m <= 14*60 {
			i.Offset, i.HasOffset = m, true
		}
	}
	return i
}

// exifTime reads "2024:06:01 18:30:12" (some writers use - or a T).
func exifTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if len(s) < 19 {
		return time.Time{}, false
	}
	s = s[:19]
	b := []byte(s)
	b[4], b[7] = ':', ':'
	if b[10] == 'T' {
		b[10] = ' '
	}
	t, err := time.Parse("2006:01:02 15:04:05", string(b))
	if err != nil || t.Year() < 1826 || t.Year() > 2200 {
		return time.Time{}, false
	}
	return t, true
}

// parseOffset reads "+02:00" or "-05:30" as minutes.
func parseOffset(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if len(s) != 6 || (s[0] != '+' && s[0] != '-') || s[3] != ':' {
		return 0, false
	}
	h, err1 := strconv.Atoi(s[1:3])
	m, err2 := strconv.Atoi(s[4:6])
	if err1 != nil || err2 != nil || h > 14 || m > 59 {
		return 0, false
	}
	v := h*60 + m
	if s[0] == '-' {
		v = -v
	}
	return v, true
}

// gpsInstant is the GPS clock's date and time, in UTC.
func gpsInstant(date string, hms []float64) (time.Time, bool) {
	if len(hms) != 3 {
		return time.Time{}, false
	}
	d, err := time.Parse("2006:01:02", strings.TrimSpace(date))
	if err != nil {
		return time.Time{}, false
	}
	secs := hms[0]*3600 + hms[1]*60 + hms[2]
	if secs < 0 || secs >= 86400 {
		return time.Time{}, false
	}
	return d.Add(time.Duration(secs * float64(time.Second))), true
}

// exposure writes a shutter time as people read it: "1/120", "2.5".
func exposure(v float64) string {
	if v < 1 {
		return "1/" + strconv.Itoa(int(math.Round(1/v)))
	}
	return strconv.FormatFloat(round1(v), 'f', -1, 64)
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// readTIFFFile reads a TIFF or a RAW built on TIFF.
func readTIFFFile(r io.ReaderAt, size int64) (Info, error) {
	res, err := readTIFF(r, 0, size)
	if err != nil {
		return Info{}, err
	}
	i := res.finish()
	// A RAW is shown as its preview: its size is the preview's, which is
	// the picture people see (the sensor's size includes masked edges).
	if i.PreviewLength > 0 {
		if w, h, ok := jpegSize(r, i.PreviewOffset, i.PreviewLength); ok {
			i.shown(w, h)
		}
	}
	return i, nil
}
