// Package media recognises pictures, videos and sound by their content, for
// the virus scan's skip list: a file this package accepts is not sent to
// clamd (docs/decisions.md, "Media the virus scan skips").
//
// It is a strict allow-list read from the bytes, never from the name: a
// file is accepted only when it starts with one of the formats below AND
// its whole structure, walked as the bytes stream past, accounts for every
// byte to the end. That is what makes a disguise fail: EICAR or a script
// named photo.jpg is not a JPEG; a JPEG with a zip or a program appended
// (a polyglot) has bytes after its end marker; a box, chunk or page whose
// length runs past the end, or stops short of it, is refused. Anything
// refused is simply scanned, so a false "no" costs one scan and a false
// "yes" is what the walk is there to prevent.
//
// The formats: JPEG, PNG, GIF, WebP, the ISO media family by brand (MP4,
// MOV with a file-type box, M4A, 3GP, HEIC, HEIF, AVIF, Canon CR3), RIFF
// WAVE and AVI, and Ogg with Opus, Vorbis, Theora or FLAC inside. Not
// skipped, on purpose: SVG and HTML (text that can carry script), PDF and
// Office files (documents), Matroska and WebM (they carry attachments of
// any kind), MP3, AAC and bare FLAC (their frames cannot be walked to the
// end cheaply, so an appended payload could not be ruled out), TIFF and
// the RAW formats built on it (their pieces sit at offsets anywhere in
// the file), BMP, ICO and everything unrecognised.
//
// The Sniffer is an io.Writer fed the same bytes as the store and the
// hash, so recognising costs no second read; it keeps a few kilobytes at
// most, whatever the file's size.
package media

import "bytes"

// Sniffer recognises one file. Write it every byte, in order, then ask
// Result. The zero value is ready.
type Sniffer struct {
	n    int64
	head []byte
	w    walker
	// kind is the format picked from the first bytes ("" until then).
	kind string
	bad  bool
	trip tripwire
}

// headLen is how many bytes pick the format.
const headLen = 32

// walker follows one format's structure. write is given the bytes in
// order (the first ones included) and says false once the file cannot be
// that format; end says whether the file ended exactly where the format
// does.
type walker interface {
	write(p []byte) bool
	end() bool
}

// Write never fails: a file that is not an accepted format just stops
// being looked at.
func (s *Sniffer) Write(p []byte) (int, error) {
	s.n += int64(len(p))
	if s.bad {
		return len(p), nil
	}
	s.trip.Write(p)
	if s.w == nil {
		need := headLen - len(s.head)
		if len(p) < need {
			s.head = append(s.head, p...)
			return len(p), nil
		}
		s.head = append(s.head, p[:need]...)
		s.pick()
		if s.bad {
			return len(p), nil
		}
		if !s.w.write(s.head) || !s.w.write(p[need:]) {
			s.bad = true
		}
		return len(p), nil
	}
	if !s.w.write(p) {
		s.bad = true
	}
	return len(p), nil
}

// Result is the format's media type ("image/jpeg") and whether the file
// is that format from its first byte to its last: true means it may skip
// the virus scan.
func (s *Sniffer) Result() (string, bool) {
	if s.w == nil && !s.bad && len(s.head) > 0 {
		// Shorter than headLen: pick on what there is (a tiny GIF).
		s.pick()
		if !s.bad && !s.w.write(s.head) {
			s.bad = true
		}
	}
	if s.bad || s.w == nil {
		return s.kind, false
	}
	return s.kind, s.w.end() && s.trip.clear()
}

// pick chooses the walker from the first bytes.
func (s *Sniffer) pick() {
	h := s.head
	switch {
	case len(h) >= 3 && h[0] == 0xFF && h[1] == 0xD8 && h[2] == 0xFF:
		s.kind, s.w = "image/jpeg", &jpegWalker{}
	case bytes.HasPrefix(h, pngMagic):
		s.kind, s.w = "image/png", newPNG()
	case bytes.HasPrefix(h, []byte("GIF87a")) || bytes.HasPrefix(h, []byte("GIF89a")):
		s.kind, s.w = "image/gif", newGIF()
	case len(h) >= 12 && string(h[:4]) == "RIFF":
		switch string(h[8:12]) {
		case "WEBP":
			s.kind, s.w = "image/webp", newRIFF()
		case "WAVE":
			s.kind, s.w = "audio/wav", newRIFF()
		case "AVI ":
			s.kind, s.w = "video/x-msvideo", newRIFF()
		}
	case len(h) >= 12 && string(h[4:8]) == "ftyp":
		if k, ok := isoBrands[string(h[8:12])]; ok {
			s.kind, s.w = k, newISO()
		}
	case bytes.HasPrefix(h, []byte("OggS")):
		s.kind, s.w = "audio/ogg", newOgg()
	}
	if s.w == nil {
		s.bad = true
	}
}

// stepper drives the formats made of length-prefixed pieces: it gathers
// `need` bytes and hands them to step, which says how many bytes to skip
// (a piece's body) and how many to gather next. done marks a clean end
// point: the file may end only while it is set and nothing is gathered.
type stepper struct {
	buf  []byte
	need int
	skip int64
	step func(b []byte) (need int, skip int64, ok bool)
	done bool
}

func (st *stepper) write(p []byte) bool {
	for len(p) > 0 {
		if st.skip > 0 {
			k := int64(len(p))
			if k > st.skip {
				k = st.skip
			}
			st.skip -= k
			p = p[k:]
			continue
		}
		if st.need == 0 {
			// The structure ended: nothing may follow.
			return false
		}
		k := min(st.need-len(st.buf), len(p))
		st.buf = append(st.buf, p[:k]...)
		p = p[k:]
		if len(st.buf) < st.need {
			continue
		}
		need, skip, ok := st.step(st.buf)
		if !ok {
			return false
		}
		st.buf, st.need, st.skip = st.buf[:0], need, skip
	}
	return true
}

func (st *stepper) end() bool { return st.done && st.skip == 0 && len(st.buf) == 0 }
