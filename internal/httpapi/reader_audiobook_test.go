package httpapi_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/color"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"hearth/internal/audiometa/audiogen"
	"hearth/internal/config"
)

// Audiobooks in the Library (internal/reader audiobook.go), with files
// made in the test (audiogen: silence with tones, no one's book).

var audioCover = audiogen.PNG(16, 16, color.RGBA{R: 30, G: 90, B: 160, A: 255})

// putAudio uploads bytes and returns the file's id.
func putAudio(t *testing.T, c *client, p string, data []byte) int64 {
	t.Helper()
	if r := c.putBytes(p, data); r.status != 200 && r.status != 201 {
		t.Fatalf("upload %s: %d %s", p, r.status, r.raw)
	}
	return fileID(t, c, p)
}

// audioOf is the "audio" part of an opened audiobook.
func audioOf(t *testing.T, r resp) map[string]any {
	t.Helper()
	a, ok := r.body["audio"].(map[string]any)
	if !ok || r.body["kind"] != "audiobook" {
		t.Fatalf("not an audiobook: %s", r.raw)
	}
	return a
}

func objects(v any) []map[string]any {
	raw, _ := v.([]any)
	out := make([]map[string]any, len(raw))
	for i, x := range raw {
		out[i], _ = x.(map[string]any)
	}
	return out
}

func about(v any, want float64) bool {
	f, _ := v.(float64)
	return math.Abs(f-want) < 0.05
}

// TestAudiobookM4B: an .m4b opens as an audiobook with its tags, cover,
// length and chapters; its audio is streamed with ranges, wherever its
// movie box lies; it is in the Library with its length and narrator.
func TestAudiobookM4B(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	e.user("eve", false, "user")
	d, ev := e.client(), e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, ev.signin("eve", pw), 200)
	book := audiogen.M4B{
		Tags:     audiogen.Tags{Title: "The Lighthouse", Artist: "Ada Example", Composer: "Noor Reader", Cover: audioCover},
		Seconds:  90,
		Chapters: []audiogen.Chapter{{Title: "Opening", Start: 0}, {Title: "The Stairs", Start: 30}, {Title: "", Start: 60}},
		MoovLast: true,
	}.Bytes()
	id := putAudio(t, d, "/Books/lighthouse.m4b", book)
	base := "/api/v1/reader/" + itoa(id)

	o := must(t, d.do("POST", base+"/open", nil), 200)
	a := audioOf(t, o)
	if o.body["title"] != "The Lighthouse" || o.body["author"] != "Ada Example" || a["narrator"] != "Noor Reader" || a["cover"] != true || !about(a["duration"], 90) {
		t.Fatalf("opened: %s", o.raw)
	}
	tracks, chapters := objects(a["tracks"]), objects(a["chapters"])
	if len(tracks) != 1 || tracks[0]["mime"] != "audio/mp4" || pnum(tracks[0]["size"]) != int64(len(book)) || !about(tracks[0]["duration"], 90) {
		t.Errorf("tracks: %v", tracks)
	}
	if len(chapters) != 3 || chapters[0]["title"] != "Opening" || chapters[1]["title"] != "The Stairs" || !about(chapters[1]["start"], 30) ||
		chapters[2]["title"] != "Chapter 3" || !about(chapters[2]["start"], 60) {
		t.Errorf("chapters: %v", chapters)
	}

	// The audio: whole, a range from the middle, the last bytes, and a
	// range past the end.
	res, body := d.raw("GET", base+"/audio/0", nil, nil)
	if res.StatusCode != 200 || !bytes.Equal(body, book) || res.Header.Get("Content-Type") != "audio/mp4" || res.Header.Get("Accept-Ranges") != "bytes" {
		t.Errorf("whole: %d %s %d bytes", res.StatusCode, res.Header.Get("Content-Type"), len(body))
	}
	res, body = d.raw("GET", base+"/audio/0", nil, map[string]string{"Range": "bytes=1000-1999"})
	if res.StatusCode != 206 || !bytes.Equal(body, book[1000:2000]) || res.Header.Get("Content-Range") != fmt.Sprintf("bytes 1000-1999/%d", len(book)) {
		t.Errorf("range: %d %q %d bytes", res.StatusCode, res.Header.Get("Content-Range"), len(body))
	}
	res, body = d.raw("GET", base+"/audio/0", nil, map[string]string{"Range": "bytes=-300"})
	if res.StatusCode != 206 || !bytes.Equal(body, book[len(book)-300:]) {
		t.Errorf("tail: %d %d bytes", res.StatusCode, len(body))
	}
	res, body = d.raw("GET", base+"/audio/0", nil, map[string]string{"Range": "bytes=" + strconv.Itoa(len(book)-10) + "-"})
	if res.StatusCode != 206 || !bytes.Equal(body, book[len(book)-10:]) {
		t.Errorf("open range: %d %d bytes", res.StatusCode, len(body))
	}
	if res, _ := d.raw("GET", base+"/audio/0", nil, map[string]string{"Range": "bytes=" + strconv.Itoa(len(book)) + "-"}); res.StatusCode != 416 {
		t.Errorf("past the end: %d", res.StatusCode)
	}
	if res, _ := d.raw("GET", base+"/audio/1", nil, nil); res.StatusCode != 404 {
		t.Errorf("no such track: %d", res.StatusCode)
	}

	// The cover is the picture in the file, served as a picture only.
	res, body = d.raw("GET", base+"/cover", nil, nil)
	if res.StatusCode != 200 || !bytes.Equal(body, audioCover) || res.Header.Get("Content-Type") != "image/png" || res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("cover: %d %s %d bytes", res.StatusCode, res.Header.Get("Content-Type"), len(body))
	}

	// The Library lists it with its length and narrator.
	lib := objects(must(t, d.do("GET", "/api/v1/reader/library", nil), 200).body["items"])
	if len(lib) != 1 || lib[0]["kind"] != "audiobook" || lib[0]["title"] != "The Lighthouse" || lib[0]["author"] != "Ada Example" {
		t.Fatalf("library: %v", lib)
	}
	if s, _ := lib[0]["audio"].(map[string]any); s == nil || !about(s["duration"], 90) || s["narrator"] != "Noor Reader" || s["cover"] != true || s["version"] != a["version"] {
		t.Errorf("library summary: %v", lib[0]["audio"])
	}

	// A native app's build from before its Library opened audiobooks
	// (nativeapp.AudiobooksFrom) is not given one: Android's opened it on
	// the PDF screen. A later build, and a browser, are.
	libraryAs := func(app string) []map[string]any {
		t.Helper()
		res, body := d.raw("GET", "/api/v1/reader/library", nil, map[string]string{"X-Hearth-App": app})
		if res.StatusCode != 200 {
			t.Fatalf("library as %s: %d %s", app, res.StatusCode, body)
		}
		var out struct{ Items []map[string]any }
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return out.Items
	}
	for app, want := range map[string]int{"android/28": 0, "ios/28": 0, "android/29": 1, "ios/29": 1, "": 1} {
		if got := libraryAs(app); len(got) != want {
			t.Errorf("library as %q: %d items, want %d", app, len(got), want)
		}
	}

	// Nobody else reaches the book, its audio, its cover or its place.
	for _, p := range []string{"/audio/0", "/cover", "/progress"} {
		if r := ev.do("GET", base+p, nil); r.status != 404 {
			t.Errorf("eve %s: %d", p, r.status)
		}
	}
	must(t, ev.do("POST", base+"/open", nil), 404)

	// An audiobook has no highlights and no text to find.
	must(t, d.do("POST", base+"/marks", map[string]any{"anchor": map[string]any{"chapter": 0, "start": 0, "end": 4}, "quote": "x"}), 422)
	must(t, d.do("GET", base+"/find?q=stairs", nil), 422)
}

// TestAudiobookFolder: a folder is added as one book; its files play in
// natural name order, or in the order of their track tags when all have
// one; each file is a chapter; the folder's picture is the cover; a new
// file is taken in the next time the book is opened.
func TestAudiobookFolder(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	d := e.client()
	must(t, d.signin("dan", pw), 200)

	// By name: "Part 2" before "Part 10", whatever order they came in.
	for _, n := range []int{10, 2, 1} {
		putAudio(t, d, fmt.Sprintf("/Tides/Part %d.mp3", n), audiogen.MP3{Tags: audiogen.Tags{Album: "Tides", Artist: "Ada Example", Composer: "Noor Reader"}, Seconds: float64(10 * n), Info: n != 2}.Bytes())
	}
	putAudio(t, d, "/Tides/notes.txt", []byte("not audio"))
	putAudio(t, d, "/Tides/Cover.PNG", audioCover)
	putAudio(t, d, "/Tides/Extras/bonus.mp3", audiogen.MP3{Seconds: 5}.Bytes())
	dir := fileID(t, d, "/Tides")
	base := "/api/v1/reader/" + itoa(dir)

	// Not in the reader until it is added: its parts are not handed out.
	must(t, d.do("GET", base+"/audio/0", nil), 404)
	must(t, d.do("PUT", base+"/progress", map[string]any{"position": map[string]any{"t": 1}, "percent": 1}), 404)

	o := must(t, d.do("POST", base+"/open", nil), 200)
	a := audioOf(t, o)
	if o.body["title"] != "Tides" || o.body["author"] != "Ada Example" || a["narrator"] != "Noor Reader" || !about(a["duration"], 130) || a["cover"] != true {
		t.Fatalf("opened: %s", o.raw)
	}
	tracks, chapters := objects(a["tracks"]), objects(a["chapters"])
	if len(tracks) != 3 || tracks[0]["name"] != "Part 1.mp3" || tracks[1]["name"] != "Part 2.mp3" || tracks[2]["name"] != "Part 10.mp3" ||
		!about(tracks[1]["start"], 10) || !about(tracks[2]["start"], 30) || tracks[0]["mime"] != "audio/mpeg" {
		t.Fatalf("tracks: %v", tracks)
	}
	if len(chapters) != 3 || chapters[1]["title"] != "Part 2" || !about(chapters[2]["start"], 30) || pnum(chapters[2]["track"]) != 2 {
		t.Errorf("chapters: %v", chapters)
	}
	// Each track is its file, with ranges.
	want := audiogen.MP3{Tags: audiogen.Tags{Album: "Tides", Artist: "Ada Example", Composer: "Noor Reader"}, Seconds: 20}.Bytes()
	res, body := d.raw("GET", base+"/audio/1", nil, map[string]string{"Range": "bytes=100-299"})
	if res.StatusCode != 206 || !bytes.Equal(body, want[100:300]) || res.Header.Get("Content-Type") != "audio/mpeg" {
		t.Errorf("track range: %d %d bytes", res.StatusCode, len(body))
	}
	if res, body := d.raw("GET", base+"/cover", nil, nil); res.StatusCode != 200 || !bytes.Equal(body, audioCover) {
		t.Errorf("cover: %d", res.StatusCode)
	}

	old := tracks[2]
	// A file added later joins the book when it is next opened, and the
	// book's version changes.
	putAudio(t, d, "/Tides/Part 3.flac", audiogen.FLAC(audiogen.Tags{Title: "The Third"}, 7))
	o2 := must(t, d.do("POST", base+"/open", nil), 200)
	a2 := audioOf(t, o2)
	tracks = objects(a2["tracks"])
	if len(tracks) != 4 || tracks[2]["name"] != "Part 3.flac" || tracks[2]["mime"] != "audio/flac" || a2["version"] == a["version"] || !about(a2["duration"], 137) {
		t.Errorf("after adding: %s", o2.raw)
	}
	if ch := objects(a2["chapters"]); len(ch) != 4 || ch[2]["title"] != "The Third" {
		t.Errorf("chapters after adding: %v", ch)
	}
	// A player that opened it before still gets the file it means.
	res, body = d.raw("GET", base+"/audio/2?file="+itoa(pnum(old["file"])), nil, nil)
	if res.StatusCode != 200 || int64(len(body)) != pnum(old["size"]) || res.Header.Get("Content-Type") != "audio/mpeg" {
		t.Errorf("the third track of before: %d %s, %d bytes, want %v", res.StatusCode, res.Header.Get("Content-Type"), len(body), old["size"])
	}
	must(t, d.do("GET", base+"/audio/0?file="+itoa(dir), nil), 404)
	// A file taken away is no longer handed out, even before the book
	// is opened again.
	must(t, d.do("DELETE", "/api/v1/files?path="+q("/Tides/Part 3.flac"), nil), 204)
	must(t, d.do("GET", base+"/audio/2", nil), 404)

	// By tags: every file numbered, so the numbers decide, disc first.
	for i, f := range []struct {
		name        string
		disc, track int
	}{{"zebra.mp3", 1, 1}, {"apple.mp3", 2, 1}, {"mango.mp3", 1, 2}} {
		putAudio(t, d, "/Tagged/"+f.name, audiogen.MP3{Tags: audiogen.Tags{Title: "T" + strconv.Itoa(i), Disc: f.disc, Track: f.track}, Seconds: 5, V24: true}.Bytes())
	}
	tagged := fileID(t, d, "/Tagged")
	to := audioOf(t, must(t, d.do("POST", "/api/v1/reader/"+itoa(tagged)+"/open", nil), 200))
	if tr := objects(to["tracks"]); len(tr) != 3 || tr[0]["name"] != "zebra.mp3" || tr[1]["name"] != "mango.mp3" || tr[2]["name"] != "apple.mp3" {
		t.Errorf("tagged order: %v", tr)
	}
	// Two files with the same number: the names decide again.
	putAudio(t, d, "/Tagged/berry.mp3", audiogen.MP3{Tags: audiogen.Tags{Disc: 1, Track: 1}, Seconds: 5}.Bytes())
	to = audioOf(t, must(t, d.do("POST", "/api/v1/reader/"+itoa(tagged)+"/open", nil), 200))
	if tr := objects(to["tracks"]); len(tr) != 4 || tr[0]["name"] != "apple.mp3" || tr[3]["name"] != "zebra.mp3" {
		t.Errorf("clashing tags: %v", tr)
	}

	// Folders that are not books, and files that only look like one.
	putAudio(t, d, "/Papers/a.txt", []byte("words"))
	must(t, d.do("POST", "/api/v1/reader/"+itoa(fileID(t, d, "/Papers"))+"/open", nil), 422)
	fake := putAudio(t, d, "/fake.m4b", bytes.Repeat([]byte("not a book "), 400))
	if r := must(t, d.do("POST", "/api/v1/reader/"+itoa(fake)+"/open", nil), 422); r.body["code"] != "bad_audiobook" {
		t.Errorf("fake: %s", r.raw)
	}
	locked := putAudio(t, d, "/locked.m4b", audiogen.M4B{Seconds: 5, Codec: "drms"}.Bytes())
	if r := must(t, d.do("POST", "/api/v1/reader/"+itoa(locked)+"/open", nil), 422); r.body["code"] != "protected" {
		t.Errorf("protected: %s", r.raw)
	}
	// Neither is in the Library.
	if lib := objects(must(t, d.do("GET", "/api/v1/reader/library", nil), 200).body["items"]); len(lib) != 2 {
		t.Errorf("library: %v", lib)
	}
}

// TestAudiobookPlace: where one is in a book is one's own, saved from
// one device and found by another; bookmarks keep a time with a note.
func TestAudiobookPlace(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	phone, computer := e.client(), e.client()
	must(t, phone.signin("dan", pw), 200)
	must(t, computer.signin("dan", pw), 200)
	id := putAudio(t, phone, "/book.m4b", audiogen.M4B{Tags: audiogen.Tags{Title: "Two Devices"}, Seconds: 600,
		Chapters: []audiogen.Chapter{{Title: "One", Start: 0}, {Title: "Two", Start: 300}}}.Bytes())
	base := "/api/v1/reader/" + itoa(id)

	// Started on the phone.
	o := must(t, phone.do("POST", base+"/open", nil), 200)
	if string(mustJSON(o.body["progress"].(map[string]any)["position"])) != "{}" {
		t.Errorf("fresh place: %s", o.raw)
	}
	saved := must(t, phone.do("PUT", base+"/progress", map[string]any{"position": map[string]any{"t": 312.5, "speed": 1.5}, "percent": 52.1}), 200)
	at1 := saved.body["updatedAt"].(string)

	// The computer opens it there, at that speed.
	co := must(t, computer.do("POST", base+"/open", nil), 200)
	pos := co.body["progress"].(map[string]any)["position"].(map[string]any)
	if pos["t"] != 312.5 || pos["speed"] != 1.5 || co.body["progress"].(map[string]any)["updatedAt"] != at1 {
		t.Fatalf("computer opens at: %s", co.raw)
	}
	// It listens on; the phone, asking before it plays again, finds the
	// newer place.
	time.Sleep(5 * time.Millisecond)
	must(t, computer.do("PUT", base+"/progress", map[string]any{"position": map[string]any{"t": 480, "speed": 1.5}, "percent": 80}), 200)
	back := must(t, phone.do("GET", base+"/progress", nil), 200)
	if p := back.body["position"].(map[string]any); p["t"] != float64(480) || back.body["updatedAt"] == at1 || back.body["percent"] != float64(80) {
		t.Errorf("phone finds: %s", back.raw)
	}
	// The Library shows how far.
	if lib := objects(must(t, phone.do("GET", "/api/v1/reader/library", nil), 200).body["items"]); len(lib) != 1 || lib[0]["percent"] != float64(80) {
		t.Errorf("library: %v", lib)
	}

	// Places that are not an audiobook's are refused.
	for _, bad := range []map[string]any{{"chapter": 1, "at": 0.5}, {"t": -1}, {"t": 10, "speed": 9}, {}} {
		must(t, phone.do("PUT", base+"/progress", map[string]any{"position": bad, "percent": 1}), 422)
	}

	// Bookmarks: a time and a note, one's own on every device.
	b := must(t, phone.do("POST", base+"/bookmarks", map[string]any{"position": map[string]any{"t": 95.25}, "percent": 15.9, "label": "The storm begins"}), 201)
	marks := objects(must(t, computer.do("POST", base+"/open", nil), 200).body["bookmarks"])
	if len(marks) != 1 || marks[0]["label"] != "The storm begins" || marks[0]["position"].(map[string]any)["t"] != 95.25 {
		t.Errorf("bookmarks: %v", marks)
	}
	must(t, computer.do("DELETE", base+"/bookmarks/"+itoa(pnum(b.body["id"])), nil), 204)

	// Someone else has their own place in a book both can read, and
	// never the first person's.
	e.user("eve", false, "user")
	ev := e.client()
	must(t, ev.signin("eve", pw), 200)
	must(t, ev.do("GET", base+"/progress", nil), 404)

	// Taken out of the Library and opened again: the place starts over,
	// as a book's does.
	must(t, phone.do("DELETE", base, nil), 204)
	if lib := objects(must(t, phone.do("GET", "/api/v1/reader/library", nil), 200).body["items"]); len(lib) != 0 {
		t.Errorf("after removing: %v", lib)
	}
}

// TestAudiobookStorageFails: a part whose storage does not answer when the
// book is first opened is not left out for good.
func TestAudiobookStorageFails(t *testing.T) {
	var root string
	e := newEnv(t, func(c *config.Config) { root = c.Storage.Dir })
	e.user("dan", false, "user")
	d := e.client()
	must(t, d.signin("dan", pw), 200)
	for i := range 3 {
		putAudio(t, d, fmt.Sprintf("/Tides/Part %d.mp3", i+1), audiogen.MP3{Seconds: 10}.Bytes())
	}
	var part string
	if err := filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		if filepath.Base(p) == "Part 2.mp3" {
			part = p
		}
		return err
	}); err != nil || part == "" {
		t.Fatalf("the part on the disk: %q %v", part, err)
	}
	// There, but not to be read: one gone from the disk leaves the folder.
	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}
	if err := os.Chmod(part, 0); err != nil {
		t.Fatal(err)
	}
	open := "/api/v1/reader/" + itoa(fileID(t, d, "/Tides")) + "/open"
	if r := d.do("POST", open, nil); r.status == 200 {
		t.Errorf("opened without a part: %s", r.raw)
	}
	if err := os.Chmod(part, 0o600); err != nil {
		t.Fatal(err)
	}
	if tr := objects(audioOf(t, must(t, d.do("POST", open, nil), 200))["tracks"]); len(tr) != 3 {
		t.Errorf("tracks: %v", tr)
	}
}
