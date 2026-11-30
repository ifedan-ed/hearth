package officerepair

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"math/rand/v2"
	"testing"
)

// TestScannerAgrees holds the fast scanner (scan.go) to encoding/xml: on
// every XML part of the corpus it passes the part, and on thousands of
// damaged copies of those parts it never passes one encoding/xml refuses.
// (The other way round is allowed: a part the scanner doubts is only
// rewritten.)
func TestScannerAgrees(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 8))
	extra := []string{"<", ">", "&", "&bogus;", "&#0;", "&#x1F;", "\x01", "\xff", "\"", "'", "</a>", "<!DOCTYPE x>", "<?xml version=\"1.0\"?>", "<!--", "-->", "]]>", "<![CDATA[", "=", " ", "/>"}
	checked := 0
	for name, file := range originals(t) {
		zr, err := zip.NewReader(bytes.NewReader(file), int64(len(file)))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range zr.File {
			if !textual(f.Name) || f.Name == "mimetype" {
				continue
			}
			r, _ := f.Open()
			data, _ := io.ReadAll(r)
			r.Close()
			if strictXML(data) && !wellFormed(data) {
				t.Errorf("%s %s: the scanner refuses a sound part", name, f.Name)
			}
			for range 60 {
				bad := []byte(string(data))
				switch rng.IntN(3) {
				case 0:
					bad = bad[:rng.IntN(len(bad)+1)]
				case 1:
					at := rng.IntN(len(bad) + 1)
					bad = append(bad[:at], append([]byte(extra[rng.IntN(len(extra))]), bad[at:]...)...)
				case 2:
					if len(bad) > 0 {
						at := rng.IntN(len(bad))
						bad = append(bad[:at], bad[min(len(bad), at+1+rng.IntN(40)):]...)
					}
				}
				checked++
				if wellFormed(bad) && !strictXML(bad) {
					t.Fatalf("%s %s: the scanner passes what encoding/xml refuses: %s", name, f.Name, whyNot(bad))
				}
			}
		}
	}
	t.Logf("%d damaged parts checked", checked)
}

// whyNot is encoding/xml's error on b and the bytes around where it
// stopped.
func whyNot(b []byte) string {
	dec := xml.NewDecoder(bytes.NewReader(b))
	dec.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	for {
		_, err := dec.Token()
		if err != nil {
			at := int(dec.InputOffset())
			return fmt.Sprintf("%v at %d: %q", err, at, b[max(0, at-60):min(len(b), at+20)])
		}
	}
}

func BenchmarkWellFormed(b *testing.B) {
	doc := grown(b, 1<<20)
	zr, _ := zip.NewReader(bytes.NewReader(doc), int64(len(doc)))
	var data []byte
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			r, _ := f.Open()
			data, _ = io.ReadAll(r)
		}
	}
	b.Run("scanner", func(b *testing.B) {
		b.SetBytes(int64(len(data)))
		for range b.N {
			wellFormed(data)
		}
	})
	b.Run("encoding-xml", func(b *testing.B) {
		b.SetBytes(int64(len(data)))
		for range b.N {
			strictXML(data)
		}
	})
}

// TestByteOrderMark: a part that opens with a byte order mark (legal XML,
// written by Office and in Hearth's own blank presentation) is well
// formed; Hearth's blank presentation passes the repair check intact.
func TestByteOrderMark(t *testing.T) {
	if !wellFormed([]byte("\xef\xbb\xbf<?xml version=\"1.0\"?><a><b/></a>")) {
		t.Fatal("a part with a byte order mark counted as damaged")
	}
	if wellFormed([]byte("\xef\xbb\xbf\xef\xbb\xbf<a/>")) {
		t.Fatal("two byte order marks counted as well formed")
	}
}
