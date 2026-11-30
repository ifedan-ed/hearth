package meta

import (
	"bytes"
	"encoding/binary"
	"io"
)

// readJPEG walks a JPEG's markers up to the picture data: APP1 holds the
// EXIF, a SOF marker the stored size.
func readJPEG(r io.ReaderAt, size int64) (Info, error) {
	var res *exifResult
	w, h := 0, 0
	walkJPEG(r, 0, min(size, maxHeader), func(marker byte, off, n int64) bool {
		switch {
		case marker == 0xE1 && res == nil && n > 14:
			if b, err := readAt(r, size, off, 6); err == nil && string(b) == "Exif\x00\x00" {
				if x, err := readTIFF(r, off+6, n-6); err == nil {
					res = x
				}
			}
		case isSOF(marker) && n >= 5:
			if b, err := readAt(r, size, off, 5); err == nil {
				h, w = int(binary.BigEndian.Uint16(b[1:])), int(binary.BigEndian.Uint16(b[3:]))
			}
			return false // the size is the last thing needed
		}
		return true
	})
	if res == nil {
		res = &exifResult{info: Info{Orientation: 1}}
	}
	// The JPEG's own size is the truth (EXIF's PixelX/Y is often the
	// camera's, before an edit cropped it).
	if w > 0 && h > 0 {
		res.width, res.height = int64(w), int64(h)
	}
	// A JPEG's embedded thumbnail is not a RAW preview.
	res.previewLen = 0
	return res.finish(), nil
}

// isSOF reports a start-of-frame marker (every coding but DHT, JPG, DAC).
func isSOF(m byte) bool {
	return m >= 0xC0 && m <= 0xCF && m != 0xC4 && m != 0xC8 && m != 0xCC
}

// walkJPEG calls fn for each marker segment (its payload's offset and
// length) from start until the picture data or fn says stop.
func walkJPEG(r io.ReaderAt, start, end int64, fn func(marker byte, off, n int64) bool) {
	off := start + 2
	for off+4 <= end {
		b, err := readAt(r, end, off, 4)
		if err != nil || b[0] != 0xFF {
			return
		}
		m := b[1]
		if m == 0xFF { // fill byte
			off++
			continue
		}
		if m == 0xD8 || m == 0x01 || (m >= 0xD0 && m <= 0xD7) { // no length
			off += 2
			continue
		}
		if m == 0xDA || m == 0xD9 { // start of scan, end of image
			return
		}
		n := int64(binary.BigEndian.Uint16(b[2:])) - 2
		if n < 0 || off+4+n > end {
			return
		}
		if !fn(m, off+4, n) {
			return
		}
		off += 4 + n
	}
}

// jpegSize is the stored size of a JPEG inside a file (a RAW's preview).
func jpegSize(r io.ReaderAt, start, n int64) (int, int, bool) {
	w, h := 0, 0
	walkJPEG(r, start, start+min(n, maxHeader), func(marker byte, off, ln int64) bool {
		if isSOF(marker) && ln >= 5 {
			if b, err := readAt(r, start+n, off, 5); err == nil {
				h, w = int(binary.BigEndian.Uint16(b[1:])), int(binary.BigEndian.Uint16(b[3:]))
			}
			return false
		}
		return true
	})
	return w, h, w > 0 && h > 0
}

// readPNG reads IHDR's size and an eXIf chunk if there is one.
func readPNG(r io.ReaderAt, size int64) (Info, error) {
	res := &exifResult{info: Info{Orientation: 1}}
	off := int64(8)
	for i := 0; i < 1000 && off+8 <= min(size, maxHeader*8); i++ {
		b, err := readAt(r, size, off, 8)
		if err != nil {
			break
		}
		n := int64(binary.BigEndian.Uint32(b))
		typ := string(b[4:8])
		switch typ {
		case "IHDR":
			if d, err := readAt(r, size, off+8, 8); err == nil {
				res.width, res.height = int64(binary.BigEndian.Uint32(d)), int64(binary.BigEndian.Uint32(d[4:]))
			}
		case "eXIf":
			if x, err := readTIFF(r, off+8, n); err == nil {
				w, h := res.width, res.height
				res = x
				res.width, res.height = w, h
			}
		case "IDAT", "IEND":
			// EXIF after the picture data is allowed but rare; stop here.
			return res.finish(), nil
		}
		off += 12 + n
	}
	return res.finish(), nil
}

// readGIF reads the logical screen size.
func readGIF(head []byte) (Info, error) {
	i := Info{Orientation: 1}
	if len(head) >= 10 {
		i.Width, i.Height = int(binary.LittleEndian.Uint16(head[6:])), int(binary.LittleEndian.Uint16(head[8:]))
	}
	return i, nil
}

// readWebP reads the size (VP8, VP8L or VP8X) and an EXIF chunk.
func readWebP(r io.ReaderAt, size int64) (Info, error) {
	res := &exifResult{info: Info{Orientation: 1}}
	off := int64(12)
	var w, h int64
	for i := 0; i < 100 && off+8 <= size; i++ {
		b, err := readAt(r, size, off, 8)
		if err != nil {
			break
		}
		n := int64(binary.LittleEndian.Uint32(b[4:]))
		body := off + 8
		switch string(b[:4]) {
		case "VP8X":
			if d, err := readAt(r, size, body, 10); err == nil {
				w = 1 + (int64(d[4]) | int64(d[5])<<8 | int64(d[6])<<16)
				h = 1 + (int64(d[7]) | int64(d[8])<<8 | int64(d[9])<<16)
			}
		case "VP8 ":
			if d, err := readAt(r, size, body, 10); err == nil && w == 0 {
				w, h = int64(binary.LittleEndian.Uint16(d[6:])&0x3FFF), int64(binary.LittleEndian.Uint16(d[8:])&0x3FFF)
			}
		case "VP8L":
			if d, err := readAt(r, size, body, 5); err == nil && w == 0 && d[0] == 0x2F {
				v := binary.LittleEndian.Uint32(d[1:])
				w, h = int64(v&0x3FFF)+1, int64((v>>14)&0x3FFF)+1
			}
		case "EXIF":
			base := body
			// Some writers keep the JPEG-style "Exif\0\0" in front.
			if p, err := readAt(r, size, body, 6); err == nil && bytes.Equal(p, []byte("Exif\x00\x00")) {
				base += 6
			}
			if x, err := readTIFF(r, base, n-(base-body)); err == nil {
				res = x
			}
		}
		off = body + n + n%2
	}
	res.width, res.height = w, h
	res.previewLen = 0
	return res.finish(), nil
}
