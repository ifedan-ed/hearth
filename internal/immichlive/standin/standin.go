// Package standin is a stand-in Immich 3 or 4 server for tests: the part of
// Immich's API that internal/immichlive uses, over a made-up library
// (generated pictures of skies, hills and suns; made-up albums; a few
// real city names). It answers the Go tests (httptest) and the
// browser tests (scripts/standin-immich), never anyone's real Immich.
//
// Beside the library it holds two pictures in Immich's locked folder
// (visibility "locked", Locked), one of them in an album and both found
// by search. A read that names a visibility gets only that one; a read
// that names none gets the locked pictures too (an Immich whose defaults
// differ), so a picker read that forgets to ask is caught.
//
// A large library with everything a real one has is Options.Large
// (large.go); Hub serves several libraries at one address, one for each
// key.
//
// It keeps what Send to Immich uploads in memory, so a test can see
// exactly what reached "Immich", and it records every request (Requests)
// for the policy's tests.
package standin

import (
	"bytes"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Key is the normal test key, with the permissions selected by Options.
const Key = "standin-immich-key"

// ReadOnlyKey can use the pickers but cannot change the stand-in library.
const ReadOnlyKey = "standin-immich-read-only"

// Owner is the key's account.
const Owner = "11111111-1111-4111-8111-111111111111"

// Asset is one made-up photo.
type Asset struct {
	ID       string
	Name     string
	W, H     int
	Taken    time.Time // local wall clock, as UTC
	Fav      bool
	Video    bool
	Seed     uint64
	Tags     []string
	City     string
	Country  string
	Lat, Lon float64
	Albums   []int
	Owner    string
	// Visibility is Immich's: "timeline" (the zero value means it) or
	// "locked" (the locked folder).
	Visibility string
	// Live: a live photo (its video is its own asset in Immich, never read
	// here). Stack: how many pictures are stacked under this one.
	Live  bool
	Stack int
	// Description is the caption, Text what Immich read in the picture,
	// People who is in it.
	Description, Text string
	People            []int
	// AlbumOnly: reached through an album someone shares, not a timeline.
	AlbumOnly bool
	// Trashed: moved to the trash (Delete); left out of every read.
	Trashed bool
	// Data is an uploaded asset's bytes (an edit); nil: generated.
	Data []byte
	Mime string
}

// Server is the stand-in.
type Server struct {
	mu       sync.Mutex
	major    int
	assets   []*Asset
	byID     map[string]*Asset
	albums   []string
	perms    []string
	uploads  []string
	sums     map[string]string // checksum -> asset id
	requests []string
	pics     map[string][]byte
	next     int
	key      string
	readOnly string
	noSmart  bool
	revoked  bool
	// shared names the owner of each album that is not the key's own.
	shared map[int]string
	people []person
	// order is every asset, newest first, until one is added (nil).
	order []*Asset
}

// Options shape the library.
type Options struct {
	// Major selects the Immich API version (default 3).
	Major int
	// Count of photos (default 480).
	Count int
	// Permissions of the key (default every one Hearth uses).
	Permissions []string
	// Large builds the large library (large.go) of Count photos (default
	// LargeCount).
	Large bool
	// NoSmart: smart search is off on this server.
	NoSmart bool
	// Key and ReadOnly are the keys taken (default Key and ReadOnlyKey).
	Key, ReadOnly string
}

var cities = []struct {
	name, country string
	lat, lon      float64
}{
	{"Lagos", "Nigeria", 6.52, 3.38}, {"Berlin", "Germany", 52.52, 13.40}, {"Lisbon", "Portugal", 38.72, -9.14},
	{"Accra", "Ghana", 5.60, -0.19}, {"Cape Town", "South Africa", -33.92, 18.42}, {"Edinburgh", "United Kingdom", 55.95, -3.19},
}

var tags = []string{"beach", "mountain", "sunset", "forest", "city", "lake", "snow", "garden"}

// New makes a stand-in with a library built from a fixed seed (the same
// library every run).
func New(o Options) *Server {
	if o.Major == 0 {
		o.Major = 3
	}
	if o.Count == 0 && o.Large {
		o.Count = LargeCount
	} else if o.Count == 0 {
		o.Count = 480
	}
	if o.Key == "" {
		o.Key = Key
	}
	if o.ReadOnly == "" {
		o.ReadOnly = ReadOnlyKey
	}
	if o.Permissions == nil {
		o.Permissions = []string{"user.read", "asset.read", "asset.view", "asset.download", "album.read", "person.read", "map.read",
			"asset.upload", "asset.delete", "asset.copy", "stack.read", "stack.create", "stack.delete", "asset.update"}
	}
	s := &Server{major: o.Major, byID: map[string]*Asset{}, perms: o.Permissions, pics: map[string][]byte{}, sums: map[string]string{},
		albums: []string{"Summer by the sea", "Hiking", "Garden year", "Family"}, key: o.Key, readOnly: o.ReadOnly, noSmart: o.NoSmart}
	if o.Large {
		s.fillLarge(o.Count)
		return s
	}
	r := rand.New(rand.NewPCG(7, 11))
	day := time.Date(2026, 11, 28, 17, 30, 0, 0, time.UTC)
	shapes := [][2]int{{4032, 3024}, {3024, 4032}, {4000, 4000}, {4032, 2268}, {3000, 4000}}
	for i := 0; i < o.Count; i++ {
		if i%9 == 0 {
			day = day.Add(-time.Duration(1+r.IntN(9)) * 24 * time.Hour)
		}
		sh := shapes[r.IntN(len(shapes))]
		c := cities[r.IntN(len(cities))]
		a := &Asset{ID: s.id(), Name: fmt.Sprintf("IMG_%04d.jpg", 1000+i), W: sh[0], H: sh[1],
			Taken: day.Add(-time.Duration(r.IntN(36000)) * time.Second), Fav: r.IntN(9) == 0, Seed: r.Uint64(),
			Tags: []string{tags[r.IntN(len(tags))]}, City: c.name, Country: c.country,
			Lat: c.lat + r.Float64()*0.2 - 0.1, Lon: c.lon + r.Float64()*0.2 - 0.1, Owner: Owner, Mime: "image/jpeg"}
		_ = r.IntN(3)
		if r.IntN(5) == 0 {
			a.Albums = append(a.Albums, r.IntN(len(s.albums)))
		}
		s.add(a)
	}
	// The locked folder: one in the first album, both found by "beach".
	locked := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	for i, al := range [][]int{{0}, nil} {
		s.add(&Asset{ID: s.id(), Name: fmt.Sprintf("LOCKED_%d.jpg", i), W: 4000, H: 3000, Taken: locked.Add(time.Duration(i) * time.Minute),
			Seed: uint64(i + 1), Tags: []string{"beach"}, City: "Lagos", Country: "Nigeria", Lat: 6.52, Lon: 3.38, Albums: al,
			Owner: Owner, Mime: "image/jpeg", Visibility: "locked"})
	}
	return s
}

// visibility is an asset's visibility as Immich names it.
func (a *Asset) visibility() string {
	if a.Visibility == "" {
		return "timeline"
	}
	return a.Visibility
}

// seen reports whether a read asking for visibility v ("" for none)
// gets a.
func (a *Asset) seen(v string) bool { return v == "" || a.visibility() == v }

// Locked are the ids of the pictures in the locked folder.
func (s *Server) Locked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, a := range s.assets {
		if a.visibility() == "locked" {
			out = append(out, a.ID)
		}
	}
	return out
}

// Archive archives a picture, as its owner does in Immich.
func (s *Server) Archive(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byID[id].Visibility = "archive"
}

// Kept are the ids of every picture that must never show: locked, archived
// and hidden ones.
func (s *Server) Kept() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, a := range s.assets {
		if a.visibility() != "timeline" {
			out = append(out, a.ID)
		}
	}
	return out
}

func (s *Server) id() string {
	s.next++
	return fmt.Sprintf("%08x-0000-4000-8000-%012x", s.next, s.next)
}

func (s *Server) add(a *Asset) {
	s.order = nil
	s.assets = append(s.assets, a)
	s.byID[a.ID] = a
}

// Uploads are the ids of the assets uploaded (Send to Immich), oldest
// first.
func (s *Server) Uploads() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.uploads)
}

// sumOf is a file's SHA-1, base64, as Immich keeps it.
func sumOf(b []byte) string {
	sum := sha1.Sum(b)
	return base64.StdEncoding.EncodeToString(sum[:])
}

// original is an asset's original file, made once; its checksum is
// known from then on (an original never fetched is never matched: the
// tests send only what they fetched or made).
func (s *Server) original(a *Asset) []byte {
	k := a.ID + "/original"
	b, ok := s.pics[k]
	if !ok {
		b = s.render(a, 2400)
		s.pics[k] = b
		s.sums[sumOf(b)] = a.ID
	}
	return b
}

// Revoke makes Immich refuse every key from now on, as when the person
// deletes theirs.
func (s *Server) Revoke() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revoked = true
}

// Requests are the requests seen, as "METHOD /path".
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// Asset is a copy of one asset as it stands (tests).
func (s *Server) Asset(id string) (Asset, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.byID[id]
	if !ok {
		return Asset{}, false
	}
	return *a, true
}

// IDs are every asset's id, in the library's order (newest first).
func (s *Server) IDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for _, a := range s.visible() {
		if a.seen("timeline") {
			out = append(out, a.ID)
		}
	}
	return out
}

// visible is every asset not in the trash, newest first.
func (s *Server) visible() []*Asset {
	if s.order == nil {
		s.order = slices.Clone(s.assets)
		sort.SliceStable(s.order, func(i, j int) bool { return s.order[i].Taken.After(s.order[j].Taken) })
	}
	var out []*Asset
	for _, a := range s.order {
		if !a.Trashed {
			out = append(out, a)
		}
	}
	return out
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, r.Method+" "+r.URL.Path)
	p := strings.TrimPrefix(r.URL.Path, "/api/")
	if p == "server/version" {
		minor, patch := 0, 0
		if s.major == 3 {
			minor, patch = 4, 2
		}
		writeJSON(w, 200, map[string]any{"major": s.major, "minor": minor, "patch": patch})
		return
	}
	if p == "server/features" {
		writeJSON(w, 200, map[string]any{"smartSearch": !s.noSmart, "ocr": !s.noSmart, "search": true, "facialRecognition": !s.noSmart})
		return
	}
	key := r.Header.Get("x-api-key")
	if s.revoked || (key != s.key && key != s.readOnly) {
		writeJSON(w, 401, map[string]any{"message": "Invalid API key"})
		return
	}
	perms := s.perms
	if key == s.readOnly {
		if r.Method != "GET" && p != "search/smart" && p != "search/metadata" {
			writeJSON(w, 403, map[string]any{"message": "Read only"})
			return
		}
		perms = []string{"user.read", "asset.read", "asset.view", "asset.download", "album.read"}
	}
	parts := strings.Split(p, "/")
	q := r.URL.Query()
	switch {
	case p == "users/me":
		writeJSON(w, 200, map[string]any{"id": Owner, "name": "Sam Example"})
	case p == "api-keys/me":
		writeJSON(w, 200, map[string]any{"permissions": perms})
	case p == "timeline/buckets":
		s.buckets(w, q)
	case p == "timeline/bucket":
		s.bucket(w, q)
	case p == "albums" && r.Method == "GET":
		var out []map[string]any
		for i, n := range s.albums {
			// Immich counts archived pictures too, and may choose one for
			// the cover.
			members := s.filter(func(a *Asset) bool {
				return slices.Contains(a.Albums, i) && (a.seen("timeline") || a.seen("archive"))
			})
			owner, by := Owner, "Sam Example"
			if o := s.shared[i]; o != "" {
				owner, by = o, "Ola Other"
			}
			al := map[string]any{"id": s.albumID(i), "albumName": n, "assetCount": len(members), "shared": i >= 3, "updatedAt": "2026-11-01T00:00:00.000Z",
				"albumUsers": []any{map[string]any{"role": "owner", "user": map[string]any{"id": owner, "name": by}}}}
			if len(members) > 0 {
				al["albumThumbnailAssetId"] = members[0].ID
			}
			out = append(out, al)
		}
		writeJSON(w, 200, out)
	case len(parts) == 2 && parts[0] == "albums":
		if i := s.albumIndex(parts[1]); i >= 0 {
			writeJSON(w, 200, map[string]any{"id": parts[1], "albumName": s.albums[i]})
			return
		}
		writeJSON(w, 404, map[string]any{"message": "Not found"})
	case parts[0] == "people":
		if !slices.Contains(perms, "person.read") {
			writeJSON(w, 403, map[string]any{"message": "Missing required permission: person.read"})
			return
		}
		s.peopleOf(w, r, parts[1:])
	case p == "search/smart" || p == "search/metadata":
		s.search(w, r, p == "search/smart")
	case p == "assets" && r.Method == "POST":
		s.upload(w, r)
	case p == "assets" && r.Method == "DELETE":
		s.trash(w, r)
	case len(parts) == 2 && parts[0] == "assets" && r.Method != "GET":
		if !((s.major == 3 && r.Method == "PUT") || (s.major == 4 && r.Method == "PATCH")) {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		s.update(w, r, parts[1])
	case len(parts) >= 2 && parts[0] == "assets":
		a := s.byID[parts[1]]
		if a == nil {
			writeJSON(w, 400, map[string]any{"message": "Not found or no asset.read access"})
			return
		}
		switch {
		case len(parts) == 2:
			writeJSON(w, 200, s.assetJSON(a))
		case parts[2] == "thumbnail":
			size := q.Get("size")
			w0 := 250
			if size == "preview" {
				w0 = 1440
			}
			s.picture(w, a.pictureKey(size), func() []byte { return s.render(a, w0) })
		case p == "assets/"+a.ID+"/video/playback":
			s.playback(w, r, a)
		case parts[2] == "original" && a.Video:
			w.Header().Set("Content-Disposition", `inline; filename*=UTF-8''`+a.Name)
			s.playback(w, r, a)
		case parts[2] == "original":
			w.Header().Set("Content-Disposition", `attachment; filename="`+a.Name+`"`)
			s.picture(w, a.ID+"/original", func() []byte { return s.original(a) })
		default:
			writeJSON(w, 404, map[string]any{"message": "Not found"})
		}
	default:
		writeJSON(w, 404, map[string]any{"message": "Not found"})
	}
}

func (s *Server) filter(keep func(*Asset) bool) []*Asset {
	var out []*Asset
	for _, a := range s.visible() {
		if keep(a) {
			out = append(out, a)
		}
	}
	return out
}

func (s *Server) albumID(i int) string { return fmt.Sprintf("a0000000-0000-4000-8000-%012d", i) }
func (s *Server) albumIndex(id string) int {
	for i := range s.albums {
		if s.albumID(i) == id {
			return i
		}
	}
	return -1
}

// timeline is the assets a timeline query names.
func (s *Server) timeline(q map[string][]string) []*Asset {
	get := func(k string) string {
		if v := q[k]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	album, who, v := s.albumIndex(get("albumId")), s.personIndex(get("personId")), get("visibility")
	inAlbum, ofPerson, favs, partners := get("albumId") != "", get("personId") != "", get("isFavorite") == "true", get("withPartners") == "true"
	return s.filter(func(a *Asset) bool {
		if inAlbum {
			return slices.Contains(a.Albums, album) && a.seen(v)
		}
		return a.inTimeline(partners) && (!ofPerson || slices.Contains(a.People, who)) && (!favs || a.Fav) && a.seen(v)
	})
}

func month(t time.Time) string { return t.Format("2006-01") + "-01" }

// refused answers what Immich refuses: favourites asked for together with
// partners' pictures.
func refused(w http.ResponseWriter, q map[string][]string) bool {
	if len(q["withPartners"]) == 0 || len(q["isFavorite"]) == 0 {
		return false
	}
	writeJSON(w, 400, map[string]any{"message": "Only non-archived, non-trashed, non-favorited, non-locked assets can be requested for other users"})
	return true
}

func (s *Server) buckets(w http.ResponseWriter, q map[string][]string) {
	if refused(w, q) {
		return
	}
	var out []map[string]any
	for _, a := range s.timeline(q) {
		m := month(a.Taken) + "T00:00:00.000Z"
		if n := len(out); n > 0 && out[n-1]["timeBucket"] == m {
			out[n-1]["count"] = out[n-1]["count"].(int) + 1
			continue
		}
		out = append(out, map[string]any{"timeBucket": m, "count": 1})
	}
	if out == nil {
		out = []map[string]any{}
	}
	writeJSON(w, 200, out)
}

func (s *Server) bucket(w http.ResponseWriter, q map[string][]string) {
	if refused(w, q) {
		return
	}
	tb := ""
	if v := q["timeBucket"]; len(v) > 0 {
		tb = v[0]
	}
	keys := []string{"id", "ownerId", "ratio", "thumbhash", "fileCreatedAt", "localOffsetHours", "isFavorite", "isImage", "duration", "livePhotoVideoId", "stack",
		"isTrashed", "visibility"}
	b := map[string][]any{}
	for _, k := range keys {
		b[k] = []any{}
	}
	for _, a := range s.timeline(q) {
		if !strings.HasPrefix(tb, month(a.Taken)) {
			continue
		}
		var stack any
		if a.Stack > 0 {
			stack = []string{a.ID, strconv.Itoa(a.Stack)}
		}
		vals := []any{a.ID, a.Owner, float64(a.W) / float64(a.H), s.thumbHash(a), a.Taken.Add(-time.Hour).Format("2006-01-02T15:04:05.999999"), 1.0, a.Fav, !a.Video,
			a.duration(), a.live(), stack, false, a.visibility()}
		for i, k := range keys {
			b[k] = append(b[k], vals[i])
		}
	}
	writeJSON(w, 200, b)
}

// duration is a video's length in milliseconds, live a live photo's video,
// as Immich gives them (null for the others).
func (a *Asset) duration() any {
	if a.Video {
		return 24000
	}
	return nil
}

func (a *Asset) live() any {
	if a.Live {
		return "c" + a.ID[1:]
	}
	return nil
}

func (s *Server) assetJSON(a *Asset) map[string]any {
	kind := "IMAGE"
	if a.Video {
		kind = "VIDEO"
	}
	var stack any
	if a.Stack > 0 {
		stack = map[string]any{"id": a.ID, "primaryAssetId": a.ID, "assetCount": a.Stack}
	}
	out := map[string]any{"id": a.ID, "type": kind, "thumbhash": s.thumbHash(a), "livePhotoVideoId": a.live(), "stack": stack, "isTrashed": a.Trashed, "originalFileName": a.Name, "originalMimeType": a.Mime, "ownerId": a.Owner,
		"fileCreatedAt": a.Taken.Add(-time.Hour), "fileModifiedAt": a.Taken, "localDateTime": a.Taken, "isFavorite": a.Fav,
		"width": a.W, "height": a.H, "duration": a.duration(), "visibility": a.visibility(),
		"exifInfo": map[string]any{"make": "Fujifilm", "model": "X-T5", "lensModel": "XF 23mm F2", "fNumber": 2.8, "iso": 200,
			"exposureTime": "1/250", "focalLength": 23, "city": a.City, "country": a.Country, "state": "", "latitude": a.Lat, "longitude": a.Lon,
			"timeZone": "UTC+1", "description": a.Description, "fileSizeInByte": 4200000}}
	return out
}

func (s *Server) search(w http.ResponseWriter, r *http.Request, smart bool) {
	if smart && s.noSmart {
		writeJSON(w, 400, map[string]any{"message": "Smart search is not enabled"})
		return
	}
	var body struct {
		Query      string `json:"query"`
		Name       string `json:"originalFileName"`
		Caption    string `json:"description"`
		Text       string `json:"ocr"`
		City       string `json:"city"`
		Checksum   string `json:"checksum"`
		Page       int    `json:"page"`
		Size       int    `json:"size"`
		Visibility string `json:"visibility"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	words := strings.Fields(strings.ToLower(body.Query))
	hits := s.filter(func(a *Asset) bool {
		if !a.seen(body.Visibility) || !a.inTimeline(true) {
			return false
		}
		if body.Checksum != "" {
			return s.sums[body.Checksum] == a.ID
		}
		if body.Name+body.Caption+body.Text != "" {
			return hasWords(a.Name, body.Name) && hasWords(a.Description, body.Caption) && hasWords(a.Text, body.Text)
		}
		if !smart {
			return a.City == body.City
		}
		for _, wd := range words {
			if slices.Contains(a.Tags, wd) || strings.Contains(strings.ToLower(a.City), wd) {
				return true
			}
		}
		return false
	})
	page, size := max(body.Page, 1), max(body.Size, 1)
	from := min((page-1)*size, len(hits))
	to := min(from+size, len(hits))
	var items []map[string]any
	for _, a := range hits[from:to] {
		items = append(items, s.assetJSON(a))
	}
	if items == nil {
		items = []map[string]any{}
	}
	var next any
	if to < len(hits) {
		next = strconv.Itoa(page + 1)
	}
	writeJSON(w, 200, map[string]any{"assets": map[string]any{"items": items, "nextPage": next, "count": len(items), "total": len(hits)},
		"albums": map[string]any{"items": []any{}}})
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	if !s.can("asset.upload") {
		writeJSON(w, 403, map[string]any{"message": "Missing required permission: asset.upload"})
		return
	}
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		writeJSON(w, 400, map[string]any{"message": err.Error()})
		return
	}
	f, h, err := r.FormFile("assetData")
	if err != nil {
		writeJSON(w, 400, map[string]any{"message": "assetData"})
		return
	}
	data, _ := io.ReadAll(f)
	created, err := time.Parse(time.RFC3339Nano, r.FormValue("fileCreatedAt"))
	if err != nil {
		writeJSON(w, 400, map[string]any{"message": "fileCreatedAt"})
		return
	}
	a := &Asset{ID: s.id(), Name: r.FormValue("filename"), Taken: created.Add(time.Hour), Fav: r.FormValue("isFavorite") == "true",
		Owner: Owner, Data: data, Mime: h.Header.Get("Content-Type")}
	if img, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		a.W, a.H = img.Width, img.Height
	} else {
		writeJSON(w, 400, map[string]any{"message": "not a picture"})
		return
	}
	// The same bytes again: Immich answers the asset it has.
	if id, ok := s.sums[sumOf(data)]; ok {
		writeJSON(w, 200, map[string]any{"id": id, "status": "duplicate"})
		return
	}
	s.add(a)
	s.sums[sumOf(data)] = a.ID
	s.uploads = append(s.uploads, a.ID)
	writeJSON(w, 201, map[string]any{"id": a.ID, "status": "created"})
}

// picture answers a JPEG, made once.
func (s *Server) picture(w http.ResponseWriter, key string, make func() []byte) {
	b, ok := s.pics[key]
	if !ok {
		b = make()
		s.pics[key] = b
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	_, _ = w.Write(b)
}

// render draws an asset at width w (an upload is answered as it came).
func (s *Server) render(a *Asset, w int) []byte {
	if a.Data != nil {
		return a.Data
	}
	h := max(1, w*a.H/a.W)
	return scene(a.Seed, w, h)
}

// pictureKey names a picture at a size in pics: pictures of the same scene
// and shape are the same bytes.
func (a *Asset) pictureKey(size string) string {
	if a.Data != nil {
		return a.ID + "/" + size
	}
	return fmt.Sprintf("%d-%dx%d/%s", a.Seed, a.W, a.H, size)
}

// scene draws a made-up landscape: a sky in a gradient, a sun, two rows
// of hills; the seed chooses the colours and places.
func scene(seed uint64, w, h int) []byte {
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, sceneImage(seed, w, h), &jpeg.Options{Quality: 80})
	return buf.Bytes()
}

func sceneImage(seed uint64, w, h int) *image.RGBA {
	r := rand.New(rand.NewPCG(seed, seed>>7))
	hue := r.Float64()
	sky1, sky2 := hsv(hue, 0.55, 0.95), hsv(math.Mod(hue+0.12, 1), 0.7, 0.55)
	hill1, hill2 := hsv(math.Mod(hue+0.35, 1), 0.55, 0.55), hsv(math.Mod(hue+0.4, 1), 0.65, 0.32)
	sx, sy, sr := r.Float64()*float64(w), (0.15+r.Float64()*0.3)*float64(h), (0.05+r.Float64()*0.06)*float64(w)
	p1, p2, a1, a2 := r.Float64()*6, r.Float64()*6, 0.04+r.Float64()*0.06, 0.03+r.Float64()*0.05
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		t := float64(y) / float64(h)
		sky := mix(sky1, sky2, t)
		for x := 0; x < w; x++ {
			fx := float64(x) / float64(w)
			c := sky
			if d := math.Hypot(float64(x)-sx, float64(y)-sy); d < sr {
				c = color.RGBA{255, 236, 180, 255}
			}
			if t > 0.6+a1*math.Sin(fx*7+p1) {
				c = hill1
			}
			if t > 0.75+a2*math.Sin(fx*11+p2) {
				c = hill2
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func mix(a, b color.RGBA, t float64) color.RGBA {
	l := func(x, y uint8) uint8 { return uint8(float64(x)*(1-t) + float64(y)*t) }
	return color.RGBA{l(a.R, b.R), l(a.G, b.G), l(a.B, b.B), 255}
}

func hsv(h, s, v float64) color.RGBA {
	i := math.Floor(h * 6)
	f := h*6 - i
	p, q, t := v*(1-s), v*(1-f*s), v*(1-(1-f)*s)
	var r, g, b float64
	switch int(i) % 6 {
	case 0:
		r, g, b = v, t, p
	case 1:
		r, g, b = q, v, p
	case 2:
		r, g, b = p, v, t
	case 3:
		r, g, b = p, q, v
	case 4:
		r, g, b = t, p, v
	default:
		r, g, b = v, p, q
	}
	return color.RGBA{uint8(r * 255), uint8(g * 255), uint8(b * 255), 255}
}

// can reports whether the key holds perm.
func (s *Server) can(perm string) bool {
	return slices.Contains(s.perms, perm) || slices.Contains(s.perms, "all")
}

// update is PUT on Immich 3 and PATCH on Immich 4, for favourites only.
func (s *Server) update(w http.ResponseWriter, r *http.Request, id string) {
	if !s.can("asset.update") {
		writeJSON(w, 403, map[string]any{"message": "Missing required permission: asset.update"})
		return
	}
	var body struct {
		IsFavorite *bool `json:"isFavorite"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	a := s.byID[id]
	if a == nil || a.Trashed || a.Owner != Owner {
		writeJSON(w, 400, map[string]any{"message": "Not found or no asset.update access"})
		return
	}
	if body.IsFavorite != nil {
		a.Fav = *body.IsFavorite
	}
	writeJSON(w, 200, s.assetJSON(a))
}

// trash is DELETE /api/assets: to the trash, or (force) gone for good.
func (s *Server) trash(w http.ResponseWriter, r *http.Request) {
	if !s.can("asset.delete") {
		writeJSON(w, 403, map[string]any{"message": "Missing required permission: asset.delete"})
		return
	}
	var body struct {
		IDs   []string `json:"ids"`
		Force bool     `json:"force"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	for _, id := range body.IDs {
		if a := s.byID[id]; a == nil || a.Owner != Owner {
			writeJSON(w, 400, map[string]any{"message": "Not found or no asset.delete access"})
			return
		}
	}
	for _, id := range body.IDs {
		if a := s.byID[id]; a != nil {
			a.Trashed = true
			if body.Force {
				delete(s.byID, id)
			}
		}
	}
	w.WriteHeader(204)
}
