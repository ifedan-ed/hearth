package meta

// ISO base media files: HEIC, HEIF and AVIF pictures, MP4, MOV and 3GP
// videos. Everything is a box: a size, a four-letter type, then its body,
// which may hold more boxes. Only headers are read while walking; a box's
// body is read only when it is one of the few small ones used here, so a
// two-hour video costs a few reads.

import (
	"encoding/binary"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

// box is one box: its type and where its body lies in the file.
type box struct {
	typ       string
	off, size int64 // body
}

// maxBoxes bounds the boxes looked at in one container.
const maxBoxes = 4096

// boxes lists the boxes between start and end.
func boxes(r io.ReaderAt, start, end int64) []box {
	var out []box
	for off := start; off+8 <= end && len(out) < maxBoxes; {
		h, err := readAt(r, end, off, 8)
		if err != nil {
			break
		}
		n := int64(binary.BigEndian.Uint32(h))
		typ := string(h[4:8])
		hdr := int64(8)
		switch n {
		case 0: // to the end
			n = end - off
		case 1: // a 64-bit size follows
			x, err := readAt(r, end, off+8, 8)
			if err != nil {
				return out
			}
			n, hdr = int64(binary.BigEndian.Uint64(x)), 16
		}
		if n < hdr || off+n > end {
			// A truncated last box: keep what is inside the file.
			if off+hdr <= end && n >= hdr {
				out = append(out, box{typ: typ, off: off + hdr, size: end - off - hdr})
			}
			break
		}
		out = append(out, box{typ: typ, off: off + hdr, size: n - hdr})
		off += n
	}
	return out
}

func find(bs []box, typ string) (box, bool) {
	for _, b := range bs {
		if b.typ == typ {
			return b, true
		}
	}
	return box{}, false
}

// body reads a small box's body (at most 1 MB).
func body(r io.ReaderAt, size int64, b box) ([]byte, error) {
	if b.size > 1<<20 {
		return nil, errBounds
	}
	return readAt(r, size, b.off, b.size)
}

// readISOBMFF reads a HEIF picture or a QuickTime/MP4 video.
func readISOBMFF(r io.ReaderAt, size int64) (Info, error) {
	top := boxes(r, 0, size)
	if m, ok := find(top, "moov"); ok {
		return readMovie(r, size, m), nil
	}
	if m, ok := find(top, "meta"); ok {
		return readHEIF(r, size, m)
	}
	return Info{}, ErrUnknown
}

// ------------------------------------------------------------- HEIF --

// readHEIF reads the primary picture's size and rotation and its EXIF
// item.
func readHEIF(r io.ReaderAt, size int64, meta box) (Info, error) {
	// meta is a full box: four bytes of version and flags first.
	kids := boxes(r, meta.off+4, meta.off+meta.size)
	primary := uint32(0)
	if b, ok := find(kids, "pitm"); ok {
		if d, err := body(r, size, b); err == nil && len(d) >= 6 {
			if d[0] == 0 {
				primary = uint32(binary.BigEndian.Uint16(d[4:]))
			} else if len(d) >= 8 {
				primary = binary.BigEndian.Uint32(d[4:])
			}
		}
	}
	exifItem := uint32(0)
	if b, ok := find(kids, "iinf"); ok {
		exifItem = heifExifItem(r, size, b)
	}
	locs := map[uint32][2]int64{}
	if b, ok := find(kids, "iloc"); ok {
		if d, err := body(r, size, b); err == nil {
			locs = heifLocations(d)
		}
	}
	var res *exifResult
	if loc, ok := locs[exifItem]; ok && exifItem != 0 && loc[1] > 4 {
		if d, err := readAt(r, size, loc[0], 4); err == nil {
			skip := int64(binary.BigEndian.Uint32(d))
			if skip >= 0 && 4+skip < loc[1] {
				if x, err := readTIFF(r, loc[0]+4+skip, loc[1]-4-skip); err == nil {
					res = x
				}
			}
		}
	}
	if res == nil {
		res = &exifResult{info: Info{Orientation: 1}}
	}
	res.previewLen = 0
	info := res.finish()
	// HEIF carries its own rotation (irot) that decoders apply; the EXIF
	// orientation beside it is for information only. So the shown size
	// is the primary item's ispe turned by irot, and orientation is 1.
	info.Orientation = 1
	if b, ok := find(kids, "iprp"); ok {
		if w, h, turns, ok := heifPrimarySize(r, size, b, primary); ok {
			if turns%2 == 1 {
				w, h = h, w
			}
			info.Width, info.Height = w, h
		}
	}
	return info, nil
}

// heifExifItem finds the id of the item of type "Exif".
func heifExifItem(r io.ReaderAt, size int64, iinf box) uint32 {
	d, err := readAt(r, size, iinf.off, min(iinf.size, 8))
	if err != nil || len(d) < 6 {
		return 0
	}
	start := iinf.off + 6
	if d[0] != 0 {
		start = iinf.off + 8
	}
	for _, e := range boxes(r, start, iinf.off+iinf.size) {
		if e.typ != "infe" {
			continue
		}
		b, err := body(r, size, e)
		if err != nil || len(b) < 12 {
			continue
		}
		switch b[0] { // version
		case 2:
			if string(b[8:12]) == "Exif" {
				return uint32(binary.BigEndian.Uint16(b[4:]))
			}
		case 3:
			if len(b) >= 14 && string(b[10:14]) == "Exif" {
				return binary.BigEndian.Uint32(b[4:])
			}
		}
	}
	return 0
}

// heifLocations reads iloc: each item's first extent (file offset and
// length). Items built from several extents or stored in idat are left
// out (EXIF never is in practice).
func heifLocations(d []byte) map[uint32][2]int64 {
	out := map[uint32][2]int64{}
	if len(d) < 8 {
		return out
	}
	v := d[0]
	offSize, lenSize := int(d[4]>>4), int(d[4]&15)
	baseSize, idxSize := int(d[5]>>4), 0
	if v == 1 || v == 2 {
		idxSize = int(d[5] & 15)
	}
	p := 6
	var count int
	if v < 2 {
		count, p = int(binary.BigEndian.Uint16(d[p:])), p+2
	} else {
		if len(d) < p+4 {
			return out
		}
		count, p = int(binary.BigEndian.Uint32(d[p:])), p+4
	}
	num := func(n int) (int64, bool) {
		if n == 0 {
			return 0, true
		}
		if p+n > len(d) || (n != 4 && n != 8) {
			return 0, false
		}
		var x int64
		if n == 4 {
			x = int64(binary.BigEndian.Uint32(d[p:]))
		} else {
			x = int64(binary.BigEndian.Uint64(d[p:]))
		}
		p += n
		return x, true
	}
	for i := 0; i < count && i < 100000; i++ {
		var id uint32
		if v < 2 {
			if p+2 > len(d) {
				return out
			}
			id, p = uint32(binary.BigEndian.Uint16(d[p:])), p+2
		} else {
			if p+4 > len(d) {
				return out
			}
			id, p = binary.BigEndian.Uint32(d[p:]), p+4
		}
		method := 0
		if v == 1 || v == 2 {
			if p+2 > len(d) {
				return out
			}
			method, p = int(binary.BigEndian.Uint16(d[p:])&15), p+2
		}
		if p+2 > len(d) {
			return out
		}
		p += 2 // data reference index
		base, ok := num(baseSize)
		if !ok || p+2 > len(d) {
			return out
		}
		extents := int(binary.BigEndian.Uint16(d[p:]))
		p += 2
		for e := 0; e < extents; e++ {
			if _, ok := num(idxSize); !ok {
				return out
			}
			off, ok1 := num(offSize)
			ln, ok2 := num(lenSize)
			if !ok1 || !ok2 {
				return out
			}
			if e == 0 && extents == 1 && method == 0 {
				out[id] = [2]int64{base + off, ln}
			}
		}
	}
	return out
}

// heifPrimarySize reads the primary item's ispe and irot through ipma.
func heifPrimarySize(r io.ReaderAt, size int64, iprp box, primary uint32) (int, int, int, bool) {
	kids := boxes(r, iprp.off, iprp.off+iprp.size)
	ipco, ok1 := find(kids, "ipco")
	ipma, ok2 := find(kids, "ipma")
	if !ok1 || !ok2 {
		return 0, 0, 0, false
	}
	props := boxes(r, ipco.off, ipco.off+ipco.size)
	d, err := body(r, size, ipma)
	if err != nil || len(d) < 8 {
		return 0, 0, 0, false
	}
	v, flags := d[0], d[3]
	n := int(binary.BigEndian.Uint32(d[4:]))
	p := 8
	for i := 0; i < n && i < 100000; i++ {
		var id uint32
		if v < 1 {
			if p+2 > len(d) {
				break
			}
			id, p = uint32(binary.BigEndian.Uint16(d[p:])), p+2
		} else {
			if p+4 > len(d) {
				break
			}
			id, p = binary.BigEndian.Uint32(d[p:]), p+4
		}
		if p >= len(d) {
			break
		}
		cnt := int(d[p])
		p++
		var idx []int
		for j := 0; j < cnt; j++ {
			if flags&1 == 1 {
				if p+2 > len(d) {
					return 0, 0, 0, false
				}
				idx, p = append(idx, int(binary.BigEndian.Uint16(d[p:])&0x7FFF)), p+2
			} else {
				if p+1 > len(d) {
					return 0, 0, 0, false
				}
				idx, p = append(idx, int(d[p]&0x7F)), p+1
			}
		}
		if id != primary {
			continue
		}
		w, h, turns := 0, 0, 0
		for _, k := range idx {
			if k < 1 || k > len(props) {
				continue
			}
			pb := props[k-1]
			b, err := body(r, size, pb)
			if err != nil {
				continue
			}
			switch pb.typ {
			case "ispe":
				if len(b) >= 12 {
					w, h = int(binary.BigEndian.Uint32(b[4:])), int(binary.BigEndian.Uint32(b[8:]))
				}
			case "irot":
				if len(b) >= 1 {
					turns = int(b[0] & 3)
				}
			}
		}
		return w, h, turns, w > 0 && h > 0
	}
	return 0, 0, 0, false
}

// ------------------------------------------------------------ video --

// epoch1904 is QuickTime's epoch.
var epoch1904 = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)

// readMovie reads a QuickTime or MP4 movie: length, picture size and
// rotation, the creation time, Apple's keys (creation date with its zone,
// location, the Live Photo identifier) and a location in udta.
func readMovie(r io.ReaderAt, size int64, moov box) Info {
	info := Info{Orientation: 1}
	kids := boxes(r, moov.off, moov.off+moov.size)
	if b, ok := find(kids, "mvhd"); ok {
		if d, err := readAt(r, size, b.off, min(b.size, 32)); err == nil && len(d) >= 20 {
			var created uint64
			var scale uint32
			var dur uint64
			if d[0] == 1 && len(d) >= 32 {
				created, scale, dur = binary.BigEndian.Uint64(d[4:]), binary.BigEndian.Uint32(d[20:]), binary.BigEndian.Uint64(d[24:])
			} else {
				created, scale, dur = uint64(binary.BigEndian.Uint32(d[4:])), binary.BigEndian.Uint32(d[12:]), uint64(binary.BigEndian.Uint32(d[16:]))
			}
			if scale > 0 && dur < math.MaxInt64/uint64(time.Second) {
				info.Duration = time.Duration(dur) * time.Second / time.Duration(scale)
			}
			// Zero, or before 1970: not set (cameras write 0 or 1904).
			if created > 2082844800 && created < 2082844800+7258118400 {
				info.Taken, info.HasTaken, info.Instant = epoch1904.Add(time.Duration(created)*time.Second), true, true
			}
		}
	}
	for _, t := range kids {
		if t.typ != "trak" {
			continue
		}
		if w, h, ok := videoTrack(r, size, t); ok {
			info.Width, info.Height, info.Video = w, h, true
			break
		}
	}
	keys := map[string]string{}
	if m, ok := find(kids, "meta"); ok {
		movieKeys(r, size, m, keys)
	}
	if u, ok := find(kids, "udta"); ok {
		ub := boxes(r, u.off, u.off+u.size)
		if x, ok := find(ub, "\xa9xyz"); ok {
			if d, err := body(r, size, x); err == nil && len(d) > 4 {
				keys["xyz"] = string(d[4:])
			}
		}
		if m, ok := find(ub, "meta"); ok {
			movieKeys(r, size, m, keys)
		}
	}
	if v := keys["com.apple.quicktime.creationdate"]; v != "" {
		if t, off, ok := isoDate(v); ok {
			info.Taken, info.HasTaken, info.Instant = t, true, false
			info.Offset, info.HasOffset = off, true
		}
	}
	loc := keys["com.apple.quicktime.location.ISO6709"]
	if loc == "" {
		loc = keys["xyz"]
	}
	if la, lo, alt, ok := iso6709(loc); ok {
		info.Latitude, info.Longitude, info.Altitude, info.HasGPS = la, lo, alt, true
	}
	info.LiveID = keys["com.apple.quicktime.content.identifier"]
	info.Make = keys["com.apple.quicktime.make"]
	info.Model = keys["com.apple.quicktime.model"]
	info.Software = keys["com.apple.quicktime.software"]
	return info
}

// videoTrack reads a track's shown size when it is a video track.
func videoTrack(r io.ReaderAt, size int64, trak box) (int, int, bool) {
	kids := boxes(r, trak.off, trak.off+trak.size)
	mdia, ok := find(kids, "mdia")
	if !ok {
		return 0, 0, false
	}
	hdlr, ok := find(boxes(r, mdia.off, mdia.off+mdia.size), "hdlr")
	if !ok {
		return 0, 0, false
	}
	if d, err := readAt(r, size, hdlr.off, min(hdlr.size, 12)); err != nil || len(d) < 12 || string(d[8:12]) != "vide" {
		return 0, 0, false
	}
	tkhd, ok := find(kids, "tkhd")
	if !ok {
		return 0, 0, false
	}
	d, err := body(r, size, tkhd)
	if err != nil || len(d) < 84 {
		return 0, 0, false
	}
	p := 4 + 20 // version 0: times, id, reserved, duration
	if d[0] == 1 {
		p = 4 + 32
	}
	p += 16 // reserved, layer, group, volume, reserved
	if p+44 > len(d) {
		return 0, 0, false
	}
	a, b := int32(binary.BigEndian.Uint32(d[p:])), int32(binary.BigEndian.Uint32(d[p+4:]))
	w, h := int(binary.BigEndian.Uint32(d[p+36:])>>16), int(binary.BigEndian.Uint32(d[p+40:])>>16)
	// The matrix turns the picture: a quarter turn has a = 0, b = +-1.
	if a == 0 && b != 0 {
		w, h = h, w
	}
	return w, h, w > 0 && h > 0
}

// movieKeys reads a meta box's keys and their values (QuickTime's
// keys + ilst, as Apple writes them) into out.
func movieKeys(r io.ReaderAt, size int64, m box, out map[string]string) {
	start := m.off
	// QuickTime's meta is a plain box, MP4's a full box: a full box has
	// four bytes of version and flags before its first child.
	if d, err := readAt(r, size, m.off, 8); err == nil && string(d[4:8]) != "hdlr" && string(d[4:8]) != "keys" {
		start += 4
	}
	kids := boxes(r, start, m.off+m.size)
	var names []string
	if k, ok := find(kids, "keys"); ok {
		d, err := body(r, size, k)
		if err == nil && len(d) >= 8 {
			n := int(binary.BigEndian.Uint32(d[4:]))
			p := 8
			for i := 0; i < n && i < 512 && p+8 <= len(d); i++ {
				ks := int(binary.BigEndian.Uint32(d[p:]))
				if ks < 8 || p+ks > len(d) {
					break
				}
				names = append(names, string(d[p+8:p+ks]))
				p += ks
			}
		}
	}
	ilst, ok := find(kids, "ilst")
	if !ok {
		return
	}
	for _, it := range boxes(r, ilst.off, ilst.off+ilst.size) {
		idx := int(binary.BigEndian.Uint32([]byte(it.typ)))
		if idx < 1 || idx > len(names) {
			continue
		}
		data, ok := find(boxes(r, it.off, it.off+it.size), "data")
		if !ok {
			continue
		}
		d, err := body(r, size, data)
		if err != nil || len(d) < 8 {
			continue
		}
		// Type 1 is UTF-8 text; the others used here are text too.
		if t := binary.BigEndian.Uint32(d) & 0xFFFFFF; t == 1 || t == 4 {
			out[names[idx-1]] = strings.TrimSpace(string(d[8:]))
		}
	}
}

// isoDate reads Apple's creation dates: "2024-06-01T18:30:12+0200",
// with or without a colon in the offset or fractions of seconds.
func isoDate(s string) (time.Time, int, bool) {
	for _, layout := range []string{"2006-01-02T15:04:05-0700", "2006-01-02T15:04:05-07:00", "2006-01-02T15:04:05.999999999-0700",
		"2006-01-02T15:04:05.999999999-07:00", "2006-01-02T15:04:05Z07:00"} {
		t, err := time.Parse(layout, s)
		if err == nil {
			_, off := t.Zone()
			local := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
			return local, off / 60, true
		}
	}
	return time.Time{}, 0, false
}

// iso6709 reads "+37.3318-122.0312+012.345/".
func iso6709(s string) (lat, lon, alt float64, ok bool) {
	s = strings.TrimSuffix(strings.TrimSpace(s), "/")
	var parts []string
	for i := 0; i < len(s); {
		j := i + 1
		for j < len(s) && s[j] != '+' && s[j] != '-' {
			j++
		}
		parts = append(parts, s[i:j])
		i = j
	}
	if len(parts) < 2 {
		return 0, 0, 0, false
	}
	la, err1 := strconv.ParseFloat(parts[0], 64)
	lo, err2 := strconv.ParseFloat(parts[1], 64)
	if err1 != nil || err2 != nil || la < -90 || la > 90 || lo < -180 || lo > 180 || (la == 0 && lo == 0) {
		return 0, 0, 0, false
	}
	if len(parts) > 2 {
		alt, _ = strconv.ParseFloat(parts[2], 64)
	}
	return la, lo, alt, true
}
