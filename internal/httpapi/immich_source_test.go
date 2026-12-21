package httpapi

import (
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"hearth/internal/fault"
)

func TestImmichSource(t *testing.T) {
	// No large allocation or read for the limit checks.
	if _, err := immichSource(nil, immichMaxSend); err != nil {
		t.Fatal(err)
	}
	for size, status := range map[int64]int{immichMaxSend + 1: 413, -1: 422} {
		got, err := immichSource(nil, size)
		if f, ok := fault.As(err); got != nil || !ok || f.Status != status {
			t.Fatalf("size %d: want HTTP %d, got %v", size, status, err)
		}
	}
	// A short stream and a growing file must both abort the upload.
	// Readers may return EOF either with the last bytes or afterwards.
	for _, size := range []int64{0, 2, 3, 4} {
		for _, data := range []io.Reader{
			iotest.OneByteReader(strings.NewReader("abc")),
			iotest.DataErrReader(strings.NewReader("abc")),
		} {
			r, err := immichSource(data, size)
			if err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(r)
			if size == 3 {
				if err != nil || string(b) != "abc" {
					t.Fatalf("complete file: %q, %v", b, err)
				}
			} else if f, ok := fault.As(err); !ok || f.Code != "file_changed" || int64(len(b)) > size {
				t.Fatalf("size %d: expected an interrupted upload, got %q, %v", size, b, err)
			}
		}
	}
}
