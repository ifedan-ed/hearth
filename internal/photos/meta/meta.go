// Package meta reads what a photo or video says about itself: when it was
// taken (with its time zone where the file says it), its size and
// orientation, the camera, where (GPS), the identifier that pairs a Live
// Photo's still with its video, and a RAW's embedded JPEG preview.
//
// It reads in Go, from the file's headers only (a few kilobytes of a
// JPEG, the boxes of a HEIC or a video, the IFDs of a RAW), never the
// picture data. The plan (docs/photos.md, 6.2) named ExifTool; Hearth's
// image is distroless with no Perl, and a pool of Perl processes is more
// to keep safe than the few hundred lines that read the tags Photos uses.
// What this package does not read (Google's motion photo markers, XMP
// sidecars, maker notes beyond Apple's identifier) is for the steps that
// need it.
//
// Everything here is defensive: files come from anyone. Every offset is
// checked against the file's size, every count bounded, and a file that
// lies is answered with what could be read, never a panic or a long read.
package meta

import (
	"bytes"
	"errors"
	"io"
	"time"
)

// Info is what a file says about itself. Zero values mean "not said".
type Info struct {
	// Width and Height as shown: after Orientation is applied.
	Width, Height int
	// Orientation is EXIF's 1-8 (1 upright); videos give 1 and their
	// rotation is already in Width and Height.
	Orientation int
	// Taken is when, as the camera's clock showed it (wall-clock time,
	// in no zone: its Location is UTC but means nothing). HasTaken says
	// whether the file said it at all.
	Taken    time.Time
	HasTaken bool
	// Offset is the time zone's offset in minutes when the file says it
	// (EXIF's OffsetTimeOriginal, a video's ISO 8601 date) or it could be
	// worked out from the GPS clock; HasOffset says which.
	Offset    int
	HasOffset bool
	// Instant is set instead of a wall-clock time by formats that store
	// UTC (a video's mvhd): Taken is then Instant in UTC and HasOffset is
	// false.
	Instant bool
	// Duration of a video.
	Duration time.Duration
	// Camera.
	Make, Model, Lens, Software string
	// Exposure and the rest worth showing, as read (ExposureTime "1/120",
	// FNumber 1.8, ISO 100, FocalLength 4.2, FocalLength35 26).
	Exposure      string
	FNumber       float64
	ISO           int
	FocalLength   float64
	FocalLength35 int
	// Where; HasGPS says whether the file said it.
	Latitude, Longitude, Altitude float64
	HasGPS                        bool
	// LiveID is Apple's content identifier: equal on a Live Photo's
	// still (maker note 0x0011) and its video
	// (com.apple.quicktime.content.identifier).
	LiveID string
	// RAW: the largest embedded JPEG (offset and length in the file).
	PreviewOffset int64
	PreviewLength int64
	// Video: the file is a video container with a video track.
	Video bool
}

// Kinds of container, from the file's first bytes (never its name).
const (
	formatUnknown = iota
	formatJPEG
	formatTIFF // TIFF, and the RAW formats built on it (DNG, NEF, CR2, ARW, ORF, RW2, PEF)
	formatPNG
	formatGIF
	formatWebP
	formatISOBMFF // HEIC, HEIF, AVIF, MP4, MOV, 3GP
	formatCR3
)

// ErrUnknown is a file this package cannot read: not a picture or video
// container it knows.
var ErrUnknown = errors.New("meta: unknown format")

// maxHeader bounds how much of a file is read for headers that come
// first (JPEG markers before the picture, a PNG's chunks): EXIF is at most
// 64 KB per segment, and APP segments in real files stay well under this.
const maxHeader = 1 << 20

// Read reads a file's own description from r (size bytes long).
func Read(r io.ReaderAt, size int64) (Info, error) {
	var head [16]byte
	n, _ := r.ReadAt(head[:], 0)
	switch sniff(head[:n]) {
	case formatJPEG:
		return readJPEG(r, size)
	case formatTIFF:
		return readTIFFFile(r, size)
	case formatPNG:
		return readPNG(r, size)
	case formatGIF:
		return readGIF(head[:n])
	case formatWebP:
		return readWebP(r, size)
	case formatISOBMFF:
		return readISOBMFF(r, size)
	case formatCR3:
		// Canon's CR3 is ISOBMFF with its own boxes: its dates and preview
		// are not read yet (the plan's RAW is "where cheap").
		return Info{Orientation: 1}, nil
	}
	return Info{}, ErrUnknown
}

func sniff(b []byte) int {
	switch {
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return formatJPEG
	case len(b) >= 4 && (bytes.Equal(b[:4], []byte("II*\x00")) || bytes.Equal(b[:4], []byte("MM\x00*")) ||
		bytes.Equal(b[:4], []byte("IIRO")) || bytes.Equal(b[:4], []byte("IIU\x00"))):
		// IIRO: Olympus ORF; IIU: Panasonic RW2.
		return formatTIFF
	case len(b) >= 8 && bytes.Equal(b[:8], []byte("\x89PNG\r\n\x1a\n")):
		return formatPNG
	case len(b) >= 6 && (bytes.Equal(b[:6], []byte("GIF87a")) || bytes.Equal(b[:6], []byte("GIF89a"))):
		return formatGIF
	case len(b) >= 12 && bytes.Equal(b[:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")):
		return formatWebP
	case len(b) >= 12 && bytes.Equal(b[4:8], []byte("ftyp")):
		if bytes.Equal(b[8:12], []byte("crx ")) {
			return formatCR3
		}
		return formatISOBMFF
	case len(b) >= 8 && (bytes.Equal(b[4:8], []byte("moov")) || bytes.Equal(b[4:8], []byte("mdat")) ||
		bytes.Equal(b[4:8], []byte("wide")) || bytes.Equal(b[4:8], []byte("free"))):
		// Old QuickTime files without ftyp.
		return formatISOBMFF
	}
	return formatUnknown
}

// readAt reads exactly n bytes at off, refusing reads past size.
func readAt(r io.ReaderAt, size, off, n int64) ([]byte, error) {
	if off < 0 || n < 0 || off+n > size || n > 64<<20 {
		return nil, errBounds
	}
	b := make([]byte, n)
	if _, err := r.ReadAt(b, off); err != nil && !(errors.Is(err, io.EOF) && n == 0) {
		if errors.Is(err, io.EOF) {
			return nil, errBounds
		}
		return nil, err
	}
	return b, nil
}

var errBounds = errors.New("meta: offset outside the file")

// swapped reports whether an EXIF orientation turns the picture on its
// side (width and height exchange places when shown).
func swapped(o int) bool { return o >= 5 && o <= 8 }

// shown applies the orientation to the stored size.
func (i *Info) shown(w, h int) {
	if swapped(i.Orientation) {
		w, h = h, w
	}
	i.Width, i.Height = w, h
}

// Instant is the moment the file was taken: the wall-clock time less the
// offset when known; the wall-clock time read as UTC otherwise (so photos
// without a zone still sort by their own clock).
func (i Info) InstantUTC() time.Time {
	if i.HasOffset {
		return i.Taken.Add(-time.Duration(i.Offset) * time.Minute)
	}
	return i.Taken
}
