// Package place decides where a photo lives in a person's files
// (docs/photos.md 2.1): the one function every way in uses (the
// importers now, phone backup next), so the same photo arriving twice by
// two routes lands at the same path and is recognised.
//
//		/Photos/2026/2026-11/IMG_4821.HEIC
//		/Photos/2026/2026-11/IMG_4821.MOV        the Live Photo's video
//		/Photos/2026/2026-11/IMG_4821 (3fa9c1).JPG   a camera's reused name
//
//	  - Year, then year-month, by the photo's own local date (the wall
//	    clock where it was taken: a photo taken at 23:50 on 31 December
//	    stays in December whatever the server's zone). A month is a few
//	    hundred files, which Files and every sync client handle; a day
//	    folder each would be thousands of tiny folders.
//	  - The original name, so names sort and pair (a Live Photo's two files
//	    and a RAW with its JPEG share a stem) and other tools understand
//	    them.
//	  - A clash (the same name in the same month with other content): the
//	    newcomer takes the first six characters of its SHA-256 before the
//	    extension, and a pair's files all take the still's. Deterministic,
//	    so a repeated upload or import lands on the same name, where a
//	    counter ("(2)") would depend on the order of arrival.
//
// Photos' own Upload (step 1) still writes where the person drops files;
// it moves onto Path with phone backup (step 3).
package place

import (
	"path"
	"strings"
	"time"
	"unicode/utf8"
)

// Path is where a photo named name, taken at local (its wall-clock time),
// goes under folder ("/Photos").
func Path(folder string, local time.Time, name string) string {
	return path.Join(folder, local.Format("2006"), local.Format("2006-01"), Name(name))
}

// Clash is the name a newcomer takes at p when p holds other content:
// the first six hex characters of sha256hex (its own, or its pair's
// still's) before the extension.
func Clash(p, sha256hex string) string {
	dir, name := path.Split(p)
	ext := path.Ext(name)
	if len(sha256hex) > 6 {
		sha256hex = sha256hex[:6]
	}
	return dir + strings.TrimSuffix(name, ext) + " (" + strings.ToLower(sha256hex) + ")" + ext
}

// Name makes a source's file name safe as one path element: no folders
// (a name is never a path), no control characters, at most 255 bytes,
// never empty or a dot name.
func Name(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == utf8.RuneError {
			return -1
		}
		return r
	}, strings.TrimSpace(name))
	for len(name) > 255 {
		ext := path.Ext(name)
		stem := strings.TrimSuffix(name, ext)
		_, size := utf8.DecodeLastRuneInString(stem)
		if size == 0 || len(ext) > 32 {
			name = name[:255]
			for !utf8.ValidString(name) {
				name = name[:len(name)-1]
			}
			break
		}
		name = stem[:len(stem)-size] + ext
	}
	if name == "" || name == "." || name == ".." {
		return "photo"
	}
	return name
}
