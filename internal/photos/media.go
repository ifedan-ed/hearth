package photos

import (
	"math"
	"strings"
)

// The types Photos shows. Decided by the file's type as Files names it
// (by extension), so an indexer never opens a file to learn it is not a
// photo; the metadata reader then sniffs the real container.
var (
	// stillTypes are pictures that can be the visible half of a pair (a
	// Live Photo's still, the JPEG beside a RAW).
	stillTypes  = []string{"image/jpeg", "image/heic", "image/heif", "image/avif", "image/png", "image/webp", "image/tiff"}
	otherImages = []string{"image/gif", "image/bmp"}
	// rawTypes are camera RAW files: shown by their embedded preview.
	rawTypes = []string{"image/x-adobe-dng", "image/x-canon-cr2", "image/x-canon-cr3", "image/x-nikon-nef", "image/x-sony-arw",
		"image/x-olympus-orf", "image/x-panasonic-rw2", "image/x-fuji-raf", "image/x-pentax-pef"}
	videoTypes = []string{"video/mp4", "video/quicktime", "video/3gpp", "video/webm", "video/x-msvideo", "video/mp2t", "video/x-matroska"}
)

// mediaTypes is every type Photos indexes.
var mediaTypes = func() []string {
	var all []string
	for _, l := range [][]string{stillTypes, otherImages, rawTypes, videoTypes} {
		all = append(all, l...)
	}
	return all
}()

// IsMedia reports whether a file of this type belongs in Photos.
func IsMedia(mime string) bool {
	for _, t := range mediaTypes {
		if t == mime {
			return true
		}
	}
	return false
}

func isRAW(mime string) bool {
	for _, t := range rawTypes {
		if t == mime {
			return true
		}
	}
	return false
}

func isVideo(mime string) bool { return strings.HasPrefix(mime, "video/") }

// ShapeOf is a picture's shape in one byte: its aspect ratio (as shown) on
// a log scale from 1:8 (0) to 8:1 (255), 128 square. The same formula as
// the database's photo_shape and the web's shapeRatio: the timeline's
// spine sends one of these per photo, so the browser lays out a hundred
// thousand photos from 100 KB.
func ShapeOf(w, h int) int {
	if w <= 0 || h <= 0 {
		return 128
	}
	v := math.Round((math.Log2(float64(w)/float64(h)) + 3) / 6 * 255)
	return int(max(0, min(255, v)))
}
