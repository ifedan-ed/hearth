package officerepair

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"testing"
)

// MaxTotal holds for everything inflated: pictures kept as stored, and
// entries read and then left out.
func TestTotalCountsEveryEntry(t *testing.T) {
	lim := DefaultLimits
	lim.MaxTotal = 4 << 20
	make10 := func(name func(int) string) []byte {
		var b bytes.Buffer
		w := zip.NewWriter(&b)
		for i := range 10 {
			f, err := w.Create(name(i))
			if err != nil {
				t.Fatal(err)
			}
			_, _ = f.Write(make([]byte, 1<<20))
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	pictures := make10(func(i int) string { return fmt.Sprintf("word/media/image%d.png", i) })
	if _, err := salvage(bytes.NewReader(pictures), int64(len(pictures)), lim); !errors.Is(err, ErrTooLarge) {
		t.Errorf("pictures: %v", err)
	}
	same := noDirectory(make10(func(int) string { return "word/document.xml" }))
	if _, err := salvage(bytes.NewReader(same), int64(len(same)), lim); !errors.Is(err, ErrTooLarge) {
		t.Errorf("one name ten times: %v", err)
	}
	if _, err := salvage(bytes.NewReader(pictures), int64(len(pictures)), DefaultLimits); err != nil {
		t.Errorf("within the limits: %v", err)
	}
}
