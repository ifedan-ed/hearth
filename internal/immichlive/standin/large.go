package standin

// The large library (Options.Large): a hundred thousand made-up pictures
// over twelve years, for Photos' Immich side and its measurements, with
// what a real library has and the small one lacks: videos, live photos,
// stacks, a partner's pictures, an album someone else shares, people
// (one unnamed, one hidden), descriptions, text in pictures, and pictures
// that are archived, hidden or locked and must never show.
//
// It draws only a few dozen different scenes, so its pictures cost little
// however many are asked for.

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"fmt"
	"image"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Keys of the large library (Hub).
const (
	LargeKey         = "standin-immich-large"
	LargeReadOnlyKey = "standin-immich-large-read-only"
	// NoSmartKey opens a small library whose smart search is off.
	NoSmartKey = "standin-immich-no-smart"
)

// Partner is the account whose pictures and album the large library's
// owner sees too.
const Partner = "22222222-2222-4222-8222-222222222222"

// LargeCount is how many pictures the large library's timeline holds.
const LargeCount = 100_000

// scenes is how many different pictures the large library draws.
const scenes = 48

// video is every video's bytes: 24 seconds, VP9, a key frame every two.
//
//go:embed video.webm
var video []byte

// person is someone in the pictures.
type person struct {
	name   string
	hidden bool
}

func largePeople() []person {
	return []person{{name: "Amara"}, {name: "Bola"}, {name: "Chidi"}, {}, {name: "Behind the curtain", hidden: true}}
}

// fillLarge builds the library, newest first, the same every time.
func (s *Server) fillLarge(count int) {
	s.albums = []string{"Summer by the sea", "Hiking", "Garden year", "Family", "Weekend with Ola"}
	s.shared = map[int]string{4: Partner}
	s.people = largePeople()
	r := rand.New(rand.NewPCG(5, 23))
	shapes := [][2]int{{4032, 3024}, {4032, 3024}, {3024, 4032}, {4000, 4000}, {4032, 2268}}
	newest := time.Date(2026, 11, 28, 18, 0, 0, 0, time.UTC)
	step := 12 * 365 * 24 * time.Hour / time.Duration(count)
	for i := range count {
		sh, c := shapes[r.IntN(len(shapes))], cities[r.IntN(len(cities))]
		a := &Asset{ID: s.id(), Name: fmt.Sprintf("IMG_%06d.jpg", count-i), W: sh[0], H: sh[1], Taken: newest.Add(-time.Duration(i) * step),
			Fav: i%40 == 3, Seed: uint64(r.IntN(scenes)), Tags: []string{tags[r.IntN(len(tags))]}, City: c.name, Country: c.country,
			Lat: c.lat, Lon: c.lon, Owner: Owner, Mime: "image/jpeg"}
		switch {
		case i%23 == 5:
			a.Video, a.Name, a.Mime, a.W, a.H = true, fmt.Sprintf("VID_%06d.webm", count-i), "video/webm", 480, 270
		case i%37 == 9:
			a.Live = true
		case i%61 == 11:
			a.Stack = 4
		case i%97 == 13:
			a.Owner, a.Fav = Partner, false
		}
		if i%50 == 7 {
			a.Description = "Grandma's birthday"
		}
		if i%70 == 8 {
			a.Text = "Platform 9"
		}
		if i%30 < 4 && a.Owner == Owner {
			a.People = []int{i % 30}
		}
		if a.Owner == Owner && r.IntN(12) == 0 {
			a.Albums = []int{r.IntN(4)}
		}
		s.add(a)
	}
	other := func(n int, visibility string, change func(*Asset)) {
		for i := range n {
			a := &Asset{ID: s.id(), Name: fmt.Sprintf("%s_%d.jpg", strings.ToUpper(visibility), i), W: 4000, H: 3000, Seed: uint64(i),
				Taken: newest.Add(-time.Duration(i+1) * time.Hour), Tags: []string{"beach"}, City: "Lagos", Country: "Nigeria", Owner: Owner,
				Mime: "image/jpeg", Visibility: visibility, Fav: true, Description: "Grandma's birthday", Text: "Platform 9", People: []int{0}, Albums: []int{0}}
			change(a)
			s.add(a)
		}
	}
	for _, v := range []string{"locked", "archive", "hidden"} {
		other(2, v, func(*Asset) {})
	}
	// Ola's album: seen there, and nowhere in the owner's own library.
	other(60, "", func(a *Asset) {
		a.Name, a.Owner, a.Albums, a.People, a.Fav = "OLA_"+a.ID[4:8]+".jpg", Partner, []int{4}, nil, false
		a.Description, a.Text, a.Tags, a.AlbumOnly = "", "", nil, true
	})
}

// Hub is one address with a library for each key, as the browser tests'
// server runs it: the small library's keys, the large one's (LargeKey,
// LargeReadOnlyKey) and one without smart search (NoSmartKey).
func Hub() http.Handler {
	small, off := New(Options{}), New(Options{Count: 60, NoSmart: true, Key: NoSmartKey})
	large := New(Options{Large: true, Key: LargeKey, ReadOnly: LargeReadOnlyKey})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("x-api-key") {
		case LargeKey, LargeReadOnlyKey:
			large.ServeHTTP(w, r)
		case NoSmartKey:
			off.ServeHTTP(w, r)
		default:
			small.ServeHTTP(w, r)
		}
	})
}

// personID is a person's id; personIndex the way back (-1: no one).
func (s *Server) personID(i int) string { return fmt.Sprintf("b0000000-0000-4000-8000-%012d", i) }
func (s *Server) personIndex(id string) int {
	for i := range s.people {
		if s.personID(i) == id {
			return i
		}
	}
	return -1
}

func (s *Server) personJSON(i int) map[string]any {
	return map[string]any{"id": s.personID(i), "name": s.people[i].name, "isHidden": s.people[i].hidden, "updatedAt": "2026-11-01T00:00:00.000Z"}
}

// peopleOf answers /api/people and what is under it (parts after "people").
func (s *Server) peopleOf(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) == 0 {
		page, size := max(1, number(r.URL.Query().Get("page"))), max(1, number(r.URL.Query().Get("size")))
		all, hidden := []map[string]any{}, 0
		for i, p := range s.people {
			if p.hidden {
				hidden++
				if r.URL.Query().Get("withHidden") != "true" {
					continue
				}
			}
			all = append(all, s.personJSON(i))
		}
		from := min((page-1)*size, len(all))
		to := min(from+size, len(all))
		writeJSON(w, 200, map[string]any{"people": all[from:to], "total": len(all), "hidden": hidden, "hasNextPage": to < len(all)})
		return
	}
	i := s.personIndex(parts[0])
	switch {
	case i < 0:
		writeJSON(w, 400, map[string]any{"message": "Not found or no person.read access"})
	case len(parts) == 1:
		writeJSON(w, 200, s.personJSON(i))
	default:
		s.picture(w, fmt.Sprintf("person-%d", i), func() []byte { return scene(uint64(i+3), 250, 250) })
	}
}

func number(v string) int {
	n, _ := strconv.Atoi(v)
	return n
}

// playback sends a video's file, whole or a range, as Immich does.
func (s *Server) playback(w http.ResponseWriter, r *http.Request, a *Asset) {
	if !a.Video {
		writeJSON(w, 404, map[string]any{"message": "Asset not found or asset is not a video"})
		return
	}
	// Immich answers a range past the end so, not with a 416.
	if from, _, ok := strings.Cut(strings.TrimPrefix(r.Header.Get("Range"), "bytes="), "-"); ok && number(from) >= len(video) {
		writeJSON(w, 404, map[string]any{"message": "Not Found"})
		return
	}
	w.Header().Set("Content-Type", "video/webm")
	w.Header().Set("ETag", `"video"`)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(video))
}

// hasWords reports whether q is in text, whatever its case.
func hasWords(text, q string) bool {
	return strings.Contains(strings.ToLower(text), strings.ToLower(q))
}

// inTimeline reports whether a read of the main timeline gets a: the
// owner's own pictures, and with partners theirs.
func (a *Asset) inTimeline(partners bool) bool {
	return !a.AlbumOnly && (a.Owner == Owner || a.Owner == "" || partners)
}

// ThumbHash is the blurred preview Immich keeps for a picture, base64,
// made from its scene (evanw's ThumbHash, for an opaque picture).
func (s *Server) thumbHash(a *Asset) any {
	if a.Data != nil {
		return nil
	}
	w, h := 32, max(1, 32*a.H/a.W)
	if h > 100 {
		h = 100
	}
	key := fmt.Sprintf("hash-%d-%dx%d", a.Seed, w, h)
	if b, ok := s.pics[key]; ok {
		return string(b)
	}
	out := base64.StdEncoding.EncodeToString(encodeThumbHash(sceneImage(a.Seed, w, h)))
	s.pics[key] = []byte(out)
	return out
}

func encodeThumbHash(img *image.RGBA) []byte {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	l, p, q := make([]float64, w*h), make([]float64, w*h), make([]float64, w*h)
	for i := range l {
		r, g, b := float64(img.Pix[i*4])/255, float64(img.Pix[i*4+1])/255, float64(img.Pix[i*4+2])/255
		l[i], p[i], q[i] = (r+g+b)/3, (r+g)/2-b, r-g
	}
	channel := func(c []float64, nx, ny int) (dc float64, ac []float64, scale float64) {
		for cy := range ny {
			for cx := 0; cx*ny < nx*(ny-cy); cx++ {
				f := 0.0
				for y := range h {
					fy := math.Cos(math.Pi / float64(h) * float64(cy) * (float64(y) + 0.5))
					for x := range w {
						f += c[x+y*w] * math.Cos(math.Pi/float64(w)*float64(cx)*(float64(x)+0.5)) * fy
					}
				}
				f /= float64(w * h)
				if cx > 0 || cy > 0 {
					ac = append(ac, f)
					scale = math.Max(scale, math.Abs(f))
				} else {
					dc = f
				}
			}
		}
		if scale > 0 {
			for i := range ac {
				ac[i] = 0.5 + 0.5/scale*ac[i]
			}
		}
		return dc, ac, scale
	}
	side := float64(max(w, h))
	lx, ly := max(1, int(math.Round(7*float64(w)/side))), max(1, int(math.Round(7*float64(h)/side)))
	ldc, lac, ls := channel(l, max(3, lx), max(3, ly))
	pdc, pac, ps := channel(p, 3, 3)
	qdc, qac, qs := channel(q, 3, 3)
	round := func(v float64) int { return int(math.Round(v)) }
	h24 := round(63*ldc) | round(31.5+31.5*pdc)<<6 | round(31.5+31.5*qdc)<<12 | round(31*ls)<<18
	h16 := lx | round(63*ps)<<3 | round(63*qs)<<9
	if w > h {
		h16 = ly | round(63*ps)<<3 | round(63*qs)<<9 | 1<<15
	}
	out := []byte{byte(h24), byte(h24 >> 8), byte(h24 >> 16), byte(h16), byte(h16 >> 8)}
	for i, v := range slices.Concat(lac, pac, qac) {
		if i%2 == 0 {
			out = append(out, byte(round(15*v)))
		} else {
			out[len(out)-1] |= byte(round(15*v)) << 4
		}
	}
	return out
}
