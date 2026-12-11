package audiometa_test

import (
	"bytes"
	"testing"

	"hearth/internal/audiometa"
	"hearth/internal/audiometa/audiogen"
)

// FuzzRead: whatever bytes an uploaded audiobook holds, Read neither
// panics nor places a cover or a chapter list outside what it may give
// (the reader streams the cover's bytes by the place Read names). Its
// seeds are the generator's well-formed files; `go test -fuzz FuzzRead`
// mutates them.
func FuzzRead(f *testing.F) {
	for _, seed := range [][]byte{
		audiogen.M4B{Tags: bookTags, Seconds: 30, Chapters: bookChapters}.Bytes(),
		audiogen.M4B{Tags: bookTags, Seconds: 30, Chapters: bookChapters, Nero: true, MoovLast: true}.Bytes(),
		audiogen.MP3{Tags: bookTags, Seconds: 10, Info: true}.Bytes(),
		audiogen.MP3{Tags: bookTags, Seconds: 10, V24: true}.Bytes(),
		audiogen.FLAC(bookTags, 5),
		audiogen.OggOpus(bookTags, 3),
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		info, err := audiometa.Read(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return
		}
		if len(info.Chapters) > audiometa.MaxChapters {
			t.Errorf("%d chapters", len(info.Chapters))
		}
		if p := info.Cover; p != nil && (p.Offset < 0 || p.Length <= 0 || p.Offset+p.Length > int64(len(data))) {
			t.Errorf("cover outside the file: %+v", p)
		}
		if info.Duration < 0 {
			t.Errorf("duration %v", info.Duration)
		}
	})
}
