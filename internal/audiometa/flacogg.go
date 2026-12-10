package audiometa

import "bytes"

// FLAC: the metadata blocks in front of the audio. STREAMINFO gives the
// sample rate and the number of samples, VORBIS_COMMENT the tags, and
// PICTURE the cover.

// maxBlocks bounds the metadata blocks looked at.
const maxBlocks = 256

// readFLAC reads a FLAC file whose "fLaC" mark is at off.
func readFLAC(s *src, off int64) (Info, error) {
	info := Info{Format: FormatFLAC, Codec: "flac"}
	off += 4
	seen := false
	for i := 0; i < maxBlocks; i++ {
		h, err := s.read(off, 4)
		if err != nil {
			return Info{}, err
		}
		if len(h) < 4 {
			break
		}
		kind, size := h[0]&0x7F, int64(h[1])<<16|int64(h[2])<<8|int64(h[3])
		body := off + 4
		off = body + size
		if off > s.size {
			break
		}
		switch kind {
		case 0:
			b, err := s.read(body, 18)
			if err != nil {
				return Info{}, err
			}
			if len(b) == 18 {
				rate := be32(b[10:]) >> 12
				samples := uint64(b[13]&0x0F)<<32 | uint64(be32(b[14:]))
				info.Duration = seconds(samples, rate)
				seen = true
			}
		case 4:
			b, err := s.read(body, int(min(size, 256<<10)))
			if err != nil {
				return Info{}, err
			}
			info.vorbisComments(b)
		case 6:
			if info.Cover == nil {
				info.Cover = flacPicture(s, body, size)
			}
		}
		if h[0]&0x80 != 0 {
			break
		}
	}
	if !seen {
		return Info{}, ErrNotAudio
	}
	return info, nil
}

// flacPicture locates the picture inside a PICTURE block: a kind, the
// type's name, a description, four numbers, then the picture.
func flacPicture(s *src, body, size int64) *Picture {
	h, err := s.read(body, int(min(size, 2048)))
	if err != nil || len(h) < 32 {
		return nil
	}
	at := int64(4)
	for range 2 { // the type's name, then the description
		if at+4 > int64(len(h)) {
			return nil
		}
		at += 4 + int64(be32(h[at:]))
	}
	at += 16
	if at+4 > int64(len(h)) {
		return nil
	}
	n := int64(be32(h[at:]))
	at += 4
	if at+n > size {
		return nil
	}
	return s.picture(body+at, n)
}

// Ogg (Opus, Vorbis): the first packet names the codec and its
// sample rate, the second holds the tags, and the last page's position
// is the number of samples in the file. A cover in an Ogg's tags is
// base64 text, not bytes that can be handed out from the file, so none
// is located.

// oggPage is one page's header.
type oggPage struct {
	granule  uint64
	serial   uint32
	segments []byte
	// body is where the page's data starts in the file and size its
	// length.
	body int64
	size int64
}

// oggPageAt reads the page header at off.
func oggPageAt(s *src, off int64) (oggPage, bool) {
	h, err := s.read(off, 27+255)
	if err != nil || len(h) < 27 || string(h[:4]) != "OggS" {
		return oggPage{}, false
	}
	n := int(h[26])
	if len(h) < 27+n {
		return oggPage{}, false
	}
	p := oggPage{granule: uint64(le32(h[6:])) | uint64(le32(h[10:]))<<32, serial: le32(h[14:]), segments: h[27 : 27+n], body: off + 27 + int64(n)}
	for _, l := range p.segments {
		p.size += int64(l)
	}
	return p, true
}

func readOgg(s *src) (Info, error) {
	info := Info{Format: FormatOgg}
	// The first two packets, put together from the pages' segments: a
	// segment shorter than 255 bytes ends a packet.
	var packets [][]byte
	var cur []byte
	off := int64(0)
	var serial uint32
	const maxPacket = 512 << 10
	for pages := 0; pages < 64 && len(packets) < 2; pages++ {
		p, ok := oggPageAt(s, off)
		if !ok {
			break
		}
		if pages == 0 {
			serial = p.serial
		}
		at := p.body
		off = p.body + p.size
		if p.serial != serial {
			continue
		}
		for _, l := range p.segments {
			if len(packets) >= 2 {
				break
			}
			if room := maxPacket - len(cur); room > 0 && l > 0 {
				b, err := s.read(at, min(int(l), room))
				if err != nil {
					return Info{}, err
				}
				cur = append(cur, b...)
			}
			at += int64(l)
			if l < 255 {
				packets = append(packets, cur)
				cur = nil
			}
		}
	}
	if len(packets) < 2 && cur != nil {
		// A tags packet longer than is read here (a cover inside it):
		// what came is read for its tags.
		packets = append(packets, cur)
	}
	if len(packets) == 0 {
		return Info{}, ErrNotAudio
	}
	var rate uint32
	var skip uint64
	id := packets[0]
	switch {
	case len(id) >= 16 && string(id[:7]) == "\x01vorbis":
		info.Codec, rate = "vorbis", le32(id[12:])
	case len(id) >= 12 && string(id[:8]) == "OpusHead":
		info.Codec, rate, skip = "opus", 48000, uint64(id[10])|uint64(id[11])<<8
	default:
		return Info{}, ErrNotAudio
	}
	if len(packets) > 1 {
		tags := packets[1]
		switch {
		case bytes.HasPrefix(tags, []byte("\x03vorbis")):
			info.vorbisComments(tags[7:])
		case bytes.HasPrefix(tags, []byte("OpusTags")):
			info.vorbisComments(tags[8:])
		}
	}
	// The last page of this stream: looked for in the file's last 64 KB,
	// then its last megabyte.
	for _, back := range []int64{64 << 10, 1 << 20} {
		start := max(s.size-back, 0)
		tail, err := s.read(start, int(s.size-start))
		if err != nil {
			return Info{}, err
		}
		found := false
		for i := len(tail) - 27; i >= 0; i-- {
			if tail[i] != 'O' || string(tail[i:i+4]) != "OggS" {
				continue
			}
			p, ok := oggPageAt(s, start+int64(i))
			if !ok || p.serial != serial || p.granule == ^uint64(0) {
				continue
			}
			if p.granule > skip {
				info.Duration = seconds(p.granule-skip, rate)
			}
			found = true
			break
		}
		if found || start == 0 {
			break
		}
	}
	return info, nil
}
