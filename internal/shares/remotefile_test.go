package shares

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A server may answer a ranged request with the whole file (RFC 9110,
// 14.2): the part asked for is cut from it.
func TestRemoteFileWithoutRanges(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "0123456789") }))
	defer srv.Close()
	f := &remoteFile{url: srv.URL, client: srv.Client()}
	for _, c := range []struct {
		off, n int64
		want   string
	}{{0, -1, "0123456789"}, {4, -1, "456789"}, {4, 3, "456"}, {0, 2, "01"}, {20, -1, ""}} {
		r, err := f.Read(context.Background(), "", c.off, c.n)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil || string(b) != c.want {
			t.Errorf("%d+%d: %q %v, want %q", c.off, c.n, b, err, c.want)
		}
	}
}

// The federation client's time limit is for its small requests: a file
// takes as long as it takes.
func TestRemoteFileSlow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "first ")
		w.(http.Flusher).Flush()
		time.Sleep(600 * time.Millisecond)
		_, _ = io.WriteString(w, "last")
	}))
	defer srv.Close()
	f := &remoteFile{url: srv.URL, client: &http.Client{Timeout: 200 * time.Millisecond}}
	r, err := f.Read(context.Background(), "", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if b, err := io.ReadAll(r); err != nil || string(b) != "first last" {
		t.Fatalf("%q %v", b, err)
	}
}
