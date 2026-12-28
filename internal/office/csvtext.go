package office

import (
	"bytes"
	"io"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

// csvMost is the largest .csv read for its letters: the engine takes no
// larger source (its maxDownloadBytes).
const csvMost = 100 << 20

// csvText is a .csv as UTF-8, the only text the engine reads where it has
// nobody to ask (a mail merge's list, a conversion to PDF). Excel writes
// "CSV" in Windows-1252 and "Unicode text" in UTF-16 with its mark.
func csvText(r io.ReadCloser) (io.ReadCloser, int64, error) {
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, 0, err
	}
	switch {
	case bytes.HasPrefix(b, []byte("\xff\xfe")), bytes.HasPrefix(b, []byte("\xfe\xff")):
		b, err = unicode.UTF16(unicode.LittleEndian, unicode.ExpectBOM).NewDecoder().Bytes(b)
	case !utf8.Valid(b):
		b, err = charmap.Windows1252.NewDecoder().Bytes(b)
	}
	return io.NopCloser(bytes.NewReader(b)), int64(len(b)), err
}
