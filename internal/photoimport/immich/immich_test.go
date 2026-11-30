package immich

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/importkit"
)

// Every operation in Immich 3.4.2's API document is sent through the
// client: none that writes reaches the server, refused before the network
// whatever its method; the reads the importer uses pass; and no other
// address is reached at all, read or not (a GET can start work in Immich:
// a video stream makes a transcoding session).
func TestPolicyRefusesEveryWrite(t *testing.T) {
	var hits atomic.Int32
	var reached []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		reached = append(reached, r.Method+" "+r.URL.Path)
		w.Write([]byte("{}"))
	}))
	defer srv.Close()
	c, err := NewClient(srv.URL, "key", nil)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open("testdata/operations.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	param := regexp.MustCompile(`\{[^}]+\}`)
	allowed := map[string]bool{}
	ops := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		ops++
		method, tmpl, _ := strings.Cut(line, " ")
		p := param.ReplaceAllString(tmpl, "3fa85f64-5717-4562-b3fc-2c963f66afa6")
		before := hits.Load()
		res, err := c.kit.Do(context.Background(), importkit.Request{Method: method, Path: p, Body: bodyFor(method)}, 200)
		if err == nil {
			res.Body.Close()
			allowed[line] = true
		} else if !errors.Is(err, importkit.ErrWriteMethod) {
			t.Errorf("%s: %v", line, err)
		}
		if err != nil && hits.Load() != before {
			t.Errorf("%s reached the server", line)
		}
	}
	if ops < 280 {
		t.Fatalf("only %d operations read", ops)
	}
	want := []string{"GET /api/server/version", "GET /api/api-keys/me", "GET /api/users/me", "GET /api/partners",
		"GET /api/assets/statistics", "GET /api/assets/{id}", "GET /api/assets/{id}/original", "GET /api/albums",
		"GET /api/albums/{id}", "GET /api/stacks", "GET /api/faces", "POST /api/search/metadata"}
	for _, w := range want {
		if !allowed[w] {
			t.Errorf("%s refused", w)
		}
		delete(allowed, w)
	}
	for op := range allowed {
		t.Errorf("%s let through", op)
	}
	if int(hits.Load()) != len(want) {
		t.Errorf("%d requests reached the server: %v", hits.Load(), reached)
	}
	// Nor through the plain client underneath, nor with a body on a GET.
	for _, m := range []string{"PUT", "DELETE", "PATCH", "POST"} {
		r, _ := http.NewRequest(m, srv.URL+"/api/assets", strings.NewReader("{}"))
		if _, err := c.kit.HTTP().Do(r); !errors.Is(err, importkit.ErrWriteMethod) {
			t.Errorf("%s through the http.Client: %v", m, err)
		}
	}
	r, _ := http.NewRequest("GET", srv.URL+"/api/albums", strings.NewReader("x"))
	if _, err := c.kit.HTTP().Do(r); !errors.Is(err, importkit.ErrWriteMethod) {
		t.Errorf("a GET with a body: %v", err)
	}
}

func bodyFor(method string) string {
	if method == "GET" || method == "HEAD" {
		return ""
	}
	return "{}"
}

// The key: only read permissions, and every one the run needs; "all" and
// any write are refused, naming the list to tick.
func TestCheckPermissions(t *testing.T) {
	need := Required(Needs{Albums: true, People: true})
	if err := checkPermissions(need, need); err != nil {
		t.Errorf("exactly the list: %v", err)
	}
	if err := checkPermissions(append(append([]string{}, need...), "tag.read", "timeline.read"), need); err != nil {
		t.Errorf("more reads: %v", err)
	}
	for _, bad := range [][]string{{"all"}, append(append([]string{}, need...), "asset.update"),
		append(append([]string{}, need...), "album.create"), append(append([]string{}, need...), "asset.delete")} {
		err := checkPermissions(bad, need)
		if !errors.Is(err, ErrKey) || !strings.Contains(err.Error(), "may change Immich") || !strings.Contains(err.Error(), "face.read") {
			t.Errorf("%v: %v", bad, err)
		}
	}
	if err := checkPermissions([]string{"asset.read"}, need); !errors.Is(err, ErrKey) || !strings.Contains(err.Error(), "lacks asset.download") {
		t.Errorf("too few: %v", err)
	}
	// No write permission is in the read list.
	for _, p := range readPermissions {
		for _, w := range []string{"create", "update", "delete", "upload", "share", "copy", "derive", "merge", "reassign", "rotate", "edit", "all"} {
			if strings.Contains(p, w) {
				t.Errorf("%s in the read list", p)
			}
		}
	}
}

// Check refuses a major version it was not tested with, before reading
// the key.
func TestCheckVersion(t *testing.T) {
	var keyRead atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/server/version":
			w.Write([]byte(`{"major":4,"minor":0,"patch":0}`))
		default:
			keyRead.Store(true)
			w.Write([]byte(`{"permissions":["all"]}`))
		}
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "key", nil)
	if _, err := c.Check(context.Background(), Needs{}); err == nil || !strings.Contains(err.Error(), "tested with Immich 3.x") || keyRead.Load() {
		t.Errorf("Immich 4: %v (key read %v)", err, keyRead.Load())
	}
}

// Immich's asset becomes photoimport's: the taken instant with its zone
// worked out from Immich's local time, the place, details, Live Photo
// and stack; and what is never copied says why.
func TestConvert(t *testing.T) {
	s := &Source{owner: "me"}
	dto := time.Date(2020, 12, 2, 0, 26, 28, 0, time.UTC)
	tz, desc, rating, size, lat := "UTC+1", "Sea", 4, int64(2143), 40.5
	vid := "v1"
	a := Asset{ID: "a1", OwnerID: "me", Type: "IMAGE", OriginalFileName: "IMG_0001.JPG", Checksum: "Xp531UC5cy1uL8pjdZRoFPJEOeo=",
		LocalDateTime: time.Date(2020, 12, 2, 1, 26, 28, 0, time.UTC), FileCreatedAt: dto, Visibility: "archive", IsFavorite: true,
		LivePhotoVideoID: &vid, Exif: &Exif{DateTimeOriginal: &dto, TimeZone: &tz, Description: &desc, Rating: &rating,
			FileSizeInByte: &size, Latitude: &lat}, People: []Person{{ID: "p2"}, {ID: "p1"}}}
	pa, why := s.convert(a, map[string]stack{"a1": {id: "s1", primary: true}})
	if why != "" || !pa.HasDate || !pa.Taken.Equal(dto) || pa.Offset == nil || *pa.Offset != 60 || pa.Local.Hour() != 1 ||
		!pa.Archived || !pa.Favourite || pa.Description != "Sea" || pa.Rating != 4 || pa.LiveVideo != "v1" || pa.Stack != "s1" ||
		!pa.StackPrimary || len(pa.SHA1) != 20 || pa.Size != 2143 || *pa.Lat != 40.5 || strings.Join(pa.People, ",") != "p1,p2" {
		t.Errorf("%+v %q", pa, why)
	}
	// No zone known: no offset; no date: placed and timed by the file.
	a.Exif.TimeZone = nil
	if pa, _ := s.convert(a, nil); pa.Offset != nil {
		t.Errorf("offset without a zone: %d", *pa.Offset)
	}
	a.Exif.DateTimeOriginal = nil
	if pa, _ := s.convert(a, nil); pa.HasDate || !pa.FileTime.Equal(dto) || pa.Placed.Hour() != 1 {
		t.Errorf("no date: %+v", pa)
	}
	lib := "lib"
	for _, c := range []struct {
		edit func(*Asset)
		why  string
	}{
		{func(a *Asset) { a.OwnerID = "partner" }, whyOthers},
		{func(a *Asset) { a.IsTrashed = true }, whyTrash},
		{func(a *Asset) { a.Type = "AUDIO" }, whyKind},
		{func(a *Asset) { a.LibraryID = &lib }, whyExternal},
		{func(a *Asset) { a.IsOffline = true }, whyOffline},
		{func(a *Asset) { a.Exif = nil }, whyUnread},
	} {
		b := a
		c.edit(&b)
		if _, why := s.convert(b, nil); why != c.why {
			t.Errorf("%q, want %q", why, c.why)
		}
	}
}
