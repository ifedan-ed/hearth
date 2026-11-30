package webdav

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"hearth/internal/storage"
	"hearth/internal/storage/storagetest"
)

// fresh gives each subtest its own folder under base (made with mount),
// and a backend made by sub for that folder; the folder goes afterwards.
func fresh(t *testing.T, base *Backend, sub func(dir string) (*Backend, error)) storage.Backend {
	var buf [6]byte
	rand.Read(buf[:])
	dir := "t-" + hex.EncodeToString(buf[:])
	ctx := context.Background()
	if err := base.MakeDir(ctx, dir); err != nil {
		t.Fatal(err)
	}
	b, err := sub(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := base.Remove(ctx, dir); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	return b
}

// TestContract runs against a real WebDAV server: TEST_WEBDAV_URL (rclone
// serve webdav in scripts/test-external.sh and CI).
func TestContract(t *testing.T) {
	u := os.Getenv("TEST_WEBDAV_URL")
	if u == "" {
		t.Skip("TEST_WEBDAV_URL not set: run scripts/test-external.sh (WebDAV tests need a real server)")
	}
	cfg := Config{URL: u, Username: os.Getenv("TEST_WEBDAV_USER"), Password: os.Getenv("TEST_WEBDAV_PASSWORD")}
	base, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	storagetest.Run(t, func(t *testing.T) storage.Backend {
		return fresh(t, base, func(dir string) (*Backend, error) {
			c := cfg
			c.URL = strings.TrimRight(u, "/") + "/" + dir + "/"
			return New(c)
		})
	})
}

// TestNextcloud runs the contract against a real Nextcloud server's files:
// TEST_NEXTCLOUD_URL (the nextcloud image in scripts/test-external.sh).
func TestNextcloud(t *testing.T) {
	u := os.Getenv("TEST_NEXTCLOUD_URL")
	if u == "" {
		t.Skip("TEST_NEXTCLOUD_URL not set: run scripts/test-external.sh (needs a real Nextcloud)")
	}
	user, pass := os.Getenv("TEST_NEXTCLOUD_USER"), os.Getenv("TEST_NEXTCLOUD_PASSWORD")
	base, err := NewNextcloud(u, user, pass, "", false)
	if err != nil {
		t.Fatal(err)
	}
	storagetest.Run(t, func(t *testing.T) storage.Backend {
		return fresh(t, base, func(dir string) (*Backend, error) { return NewNextcloud(u, user, pass, dir, false) })
	})
}

// TestRangeIgnored: a server that answers a range with the whole file
// still gives the asked-for bytes.
func TestRangeIgnored(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("0123456789"))
	}))
	defer srv.Close()
	b, _ := New(Config{URL: srv.URL})
	rc, err := b.ops.Open(context.Background(), "f", 4)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 20)
	n, _ := rc.Read(buf)
	if got := string(buf[:n]); !strings.HasPrefix("456789", got) || got == "" {
		t.Fatalf("got %q", got)
	}
}

func TestURLEscaping(t *testing.T) {
	b, _ := New(Config{URL: "https://h/dav/my files"})
	if got := b.ops.url("a #?/b%", false); got != "https://h/dav/my%20files/a%20%23%3F/b%25" {
		t.Fatal(got)
	}
	n, _ := NewNextcloud("https://cloud.example.com/", "dan vics", "x", "Photos/2026", false)
	if got := n.ops.base.String(); got != "https://cloud.example.com/remote.php/dav/files/dan%20vics/Photos/2026/" {
		t.Fatal(got)
	}
}
