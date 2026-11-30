package place

import (
	"strings"
	"testing"
	"time"
)

func TestPath(t *testing.T) {
	local := time.Date(2025, 12, 31, 23, 50, 0, 0, time.UTC)
	if got := Path("/Photos", local, "IMG_0001.JPG"); got != "/Photos/2025/2025-12/IMG_0001.JPG" {
		t.Errorf("path %q", got)
	}
	if got := Clash("/Photos/2025/2025-12/IMG_0001.JPG", "3FA9C1AB00"); got != "/Photos/2025/2025-12/IMG_0001 (3fa9c1).JPG" {
		t.Errorf("clash %q", got)
	}
	if got := Clash("/Photos/2025/2025-12/README", "abcdef12"); got != "/Photos/2025/2025-12/README (abcdef)" {
		t.Errorf("clash without extension %q", got)
	}
	for in, want := range map[string]string{"../../etc/passwd": "passwd", `C:\x\a.jpg`: "a.jpg", "": "photo", "..": "photo",
		"a\x00b\nc.jpg": "abc.jpg", " spaced.jpg ": "spaced.jpg"} {
		if got := Name(in); got != want {
			t.Errorf("Name(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("é", 200) + ".JPG"
	if got := Name(long); len(got) > 255 || !strings.HasSuffix(got, ".JPG") {
		t.Errorf("long name %d bytes %q", len(got), got[len(got)-8:])
	}
}
