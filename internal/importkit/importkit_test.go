package importkit

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// readingMethods is a policy as Nextcloud's importer has it, for the
// tests of the client itself.
func readingMethods(method, _ string) bool {
	switch method {
	case "GET", "HEAD", "OPTIONS", "PROPFIND", "REPORT", "SEARCH":
		return true
	}
	return false
}

// Every rule of decide, one case each.
func TestDecide(t *testing.T) {
	done := &Record{SourceTag: "s1", Target: "x", TargetTag: "h1"}
	pending := &Record{SourceTag: "s1", Target: "x"}
	for _, c := range []struct {
		name string
		src  string
		rec  *Record
		dest Dest
		want Decision
	}{
		{"new", "s1", nil, Dest{}, Decision{Action: Create}},
		{"something of the account's is there", "s1", nil, Dest{Exists: true, Tag: "h9"}, Decision{Action: Skip, Reason: ReasonExists}},
		{"interrupted, nothing written", "s1", pending, Dest{}, Decision{Action: Create}},
		{"interrupted, half written", "s1", pending, Dest{Exists: true, Tag: "h9"}, Decision{Action: Create, Overwrite: true}},
		{"removed in Hearth", "s2", done, Dest{}, Decision{Action: Skip, Reason: ReasonRemovedHere}},
		{"changed in Hearth only", "s1", done, Dest{Exists: true, Tag: "h2"}, Decision{Action: Skip, Reason: ReasonChangedHere}},
		{"changed in both", "s2", done, Dest{Exists: true, Tag: "h2"}, Decision{Action: Skip, Reason: ReasonChangedHere}},
		{"unchanged", "s1", done, Dest{Exists: true, Tag: "h1"}, Decision{Action: Unchanged}},
		{"changed in Nextcloud", "s2", done, Dest{Exists: true, Tag: "h1"}, Decision{Action: Update}},
	} {
		if got := Decide(c.src, c.rec, c.dest); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// The client cannot send anything that writes, whatever asks it to: the
// refusal happens in its transport, before the network, and is not retried.
func TestClientIsReadOnly(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusMultiStatus)
	}))
	defer srv.Close()
	c, err := NewClient(srv.URL, ClientOptions{Allow: readingMethods, Parallel: 2})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"PUT", "DELETE", "POST", "PATCH", "MKCOL", "MOVE", "COPY", "PROPPATCH", "LOCK", "UNLOCK", "MKCALENDAR", "ACL"} {
		_, err := c.Do(context.Background(), Request{Method: m, Path: "/remote.php/dav/files/nora/x"}, 200, 201, 204, 207)
		if !errors.Is(err, ErrWriteMethod) {
			t.Errorf("%s: %v", m, err)
		}
	}
	// Not through the plain http.Client either.
	r, _ := http.NewRequest("DELETE", srv.URL+"/x", nil)
	if _, err := c.HTTP().Do(r); !errors.Is(err, ErrWriteMethod) {
		t.Errorf("DELETE through the http.Client: %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("%d writing requests reached the server", hits.Load())
	}
	for _, m := range []string{"GET", "HEAD", "PROPFIND", "REPORT", "SEARCH", "OPTIONS"} {
		res, err := c.Do(context.Background(), Request{Method: m, Path: "/x"}, http.StatusMultiStatus)
		if err != nil {
			t.Errorf("%s: %v", m, err)
			continue
		}
		res.Body.Close()
	}
}

// 429 and 503 are waited out (Retry-After honoured, the pause growing);
// other errors are not retried; a request holds one of the few slots for
// as long as its body is open.
func TestClientBacksOff(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/busy" && n.Add(1) <= 2:
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusTooManyRequests)
		case r.URL.Path == "/gone":
			w.WriteHeader(http.StatusNotFound)
		default:
			io.WriteString(w, "ok")
		}
	}))
	defer srv.Close()
	var waits []time.Duration
	c, _ := NewClient(srv.URL, ClientOptions{Allow: readingMethods, Parallel: 1,
		Sleep: func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }})
	res, err := c.Do(context.Background(), Request{Method: "GET", Path: "/busy"}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(waits) != 2 || waits[0] != 3*time.Second || waits[1] != 3*time.Second {
		t.Errorf("waits %v", waits)
	}
	// The one slot is held while the body is open: a second request waits.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	if _, err := c.Do(ctx, Request{Method: "GET", Path: "/x"}, 200); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a second request ran beside the first: %v", err)
	}
	cancel()
	res.Body.Close()
	waits = nil
	if _, err := c.Do(context.Background(), Request{Method: "GET", Path: "/gone"}, 200); !IsStatus(err, 404) || len(waits) != 0 {
		t.Errorf("404: %v, waits %v", err, waits)
	}
}

// A large file is read in pieces, each for the listed version only; a
// file that changes meanwhile is refused, not stitched together.
func TestRangedReader(t *testing.T) {
	body := strings.Repeat("abcdefghij", 10)
	var ranges []string
	etag := `"v1"`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ranges = append(ranges, r.Header.Get("Range"))
		if r.Header.Get("If-Match") != etag {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		w.Header().Set("ETag", etag)
		http.ServeContent(w, r, "f", time.Time{}, strings.NewReader(body))
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, ClientOptions{Allow: readingMethods, Parallel: 1, Chunk: 30})
	got, err := io.ReadAll(c.Ranged(context.Background(), "/f", "v1", int64(len(body))))
	if err != nil || string(got) != body {
		t.Fatalf("%q %v", got, err)
	}
	if strings.Join(ranges, ",") != "bytes=0-29,bytes=30-59,bytes=60-89,bytes=90-99" {
		t.Errorf("pieces %v", ranges)
	}
	etag = `"v2"`
	if _, err := io.ReadAll(c.Ranged(context.Background(), "/f", "v1", int64(len(body)))); !errors.Is(err, ErrChangedMeanwhile) {
		t.Errorf("changed file: %v", err)
	}
	etag = `"v1"`
	if _, err := io.ReadAll(c.Ranged(context.Background(), "/f", "v1", int64(len(body)+5))); !errors.Is(err, ErrChangedMeanwhile) {
		t.Errorf("shorter than listed: %v", err)
	}
}

// --max-bytes: files reserve their bytes before starting; the first that
// does not fit stops every later one, and what is left is counted.
func TestBudget(t *testing.T) {
	b := NewBudget(100)
	if !b.Take(60) || !b.Take(40) {
		t.Fatal("within the limit refused")
	}
	if b.Take(1) {
		t.Error("past the limit taken")
	}
	b.Leave(0, 1)
	if b.Take(0) {
		t.Error("taken after the stop")
	}
	// A file let through earlier may still add its versions within the
	// limit; one whose versions do not fit gives its own bytes back.
	b.used = 50
	if !b.More(10) {
		t.Error("versions within the limit refused after the stop")
	}
	if b.More(41) {
		t.Error("versions past the limit taken")
	}
	b.Leave(40, 70)
	if stopped, n, bytes := b.Result(); !stopped || n != 2 || bytes != 71 || b.used != 20 {
		t.Errorf("%v %d %d %d", stopped, n, bytes, b.used)
	}
	free := NewBudget(0)
	if !free.Take(1 << 40) {
		t.Error("no limit refused")
	}
}
