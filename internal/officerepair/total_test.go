package officerepair

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"runtime"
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

// A size the file states and does not have takes no memory.
func TestStatedSizeTakesNoMemory(t *testing.T) {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for i := range 20 {
		f, err := w.CreateRaw(&zip.FileHeader{Name: fmt.Sprintf("x%d.xml", i), Method: zip.Store, CompressedSize64: 4, UncompressedSize64: uint64(DefaultLimits.MaxPart)})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write([]byte("<a/>"))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := salvage(bytes.NewReader(b.Bytes()), int64(b.Len()), DefaultLimits)
	runtime.ReadMemStats(&after)
	if used := (after.TotalAlloc - before.TotalAlloc) >> 20; used > 64 {
		t.Errorf("%d MB for a file of %d bytes (%v)", used, b.Len(), err)
	}
}
