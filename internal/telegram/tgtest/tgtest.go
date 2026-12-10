// Package tgtest is a stand-in for Telegram's Bot API, for tests: the
// Go tests start it in-process (httptest), the browser tests as a
// program (scripts/standin-telegram). It answers the three addresses
// internal/telegram uses (getStickerSet, getFile, the file download)
// from sets made up here: drawn shapes (testdata/make.sh) and a small
// Lottie animation written below, never anyone's pack. Nothing in a test
// ever calls Telegram itself.
package tgtest

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"hearth/internal/telegram"
)

// The drawn sticker files (testdata/make.sh).
var (
	//go:embed testdata/still.webp
	still []byte
	//go:embed testdata/video.webm
	video []byte
	//go:embed testdata/long.webm
	longVideo []byte
)

// Still is a 512x512 WebP sticker.
func Still() []byte { return bytes.Clone(still) }

// Video is a one-second 512x512 VP9 video sticker with transparency.
func Video() []byte { return bytes.Clone(video) }

// LongVideo is the same for eight seconds: longer than an import takes.
func LongVideo() []byte { return bytes.Clone(longVideo) }

// Lottie is a Lottie animation's JSON: a rounded square crossing a
// 512x512 canvas in `frames` frames at 30 a second.
func Lottie(frames int) []byte {
	return fmt.Appendf(nil, `{"v":"5.5.2","fr":30,"ip":0,"op":%[1]d,"w":512,"h":512,"nm":"sample","ddd":0,"assets":[],"layers":[{"ddd":0,"ind":1,"ty":4,"nm":"square","sr":1,`+
		`"ks":{"o":{"a":0,"k":100},"r":{"a":0,"k":0},"p":{"a":1,"k":[{"t":0,"s":[100,256,0],"i":{"x":[0.5],"y":[1]},"o":{"x":[0.5],"y":[0]}},{"t":%[1]d,"s":[400,256,0]}]},"a":{"a":0,"k":[0,0,0]},"s":{"a":0,"k":[100,100,100]}},`+
		`"ao":0,"shapes":[{"ty":"gr","it":[{"ty":"rc","d":1,"s":{"a":0,"k":[120,120]},"p":{"a":0,"k":[0,0]},"r":{"a":0,"k":12}},{"ty":"fl","c":{"a":0,"k":[0.1,0.5,0.9,1]},"o":{"a":0,"k":100},"r":1},`+
		`{"ty":"tr","p":{"a":0,"k":[0,0]},"a":{"a":0,"k":[0,0]},"s":{"a":0,"k":[100,100]},"r":{"a":0,"k":0},"o":{"a":0,"k":100}}]}],"ip":0,"op":%[1]d,"st":0,"bm":0}]}`, frames)
}

// Gzip packs bytes as a .tgs is packed.
func Gzip(b []byte) []byte {
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	_, _ = w.Write(b)
	_ = w.Close()
	return out.Bytes()
}

// TGS is an animated sticker file: Lottie(frames), gzipped.
func TGS(frames int) []byte { return Gzip(Lottie(frames)) }

// File is one sticker of a stand-in set: its bytes and what Telegram
// would say of it.
type File struct {
	Emoji string
	// Kind is telegram.Still, Animated or Video.
	Kind string
	Data []byte
}

// Server is the stand-in. The zero value is not usable: New.
type Server struct {
	token string
	mu    sync.Mutex
	sets  map[string]telegram.Set
	files map[string][]byte
	// calls counts requests by method ("getStickerSet", "getFile",
	// "file"), so a test can tell a set was fetched once.
	calls map[string]int
	// busy makes the next getStickerSet calls answer 429.
	busy int
}

// New makes a stand-in that accepts only this bot token.
func New(token string) *Server {
	return &Server{token: token, sets: map[string]telegram.Set{}, files: map[string][]byte{}, calls: map[string]int{}}
}

// Add makes a set. kind is Telegram's sticker_type ("regular"; "" means
// that).
func (s *Server) Add(name, title, kind string, files ...File) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if kind == "" {
		kind = "regular"
	}
	set := telegram.Set{Name: name, Title: title, Type: kind}
	for i, f := range files {
		id := fmt.Sprintf("%s-%d", name, i)
		s.files[id] = f.Data
		set.Stickers = append(set.Stickers, telegram.Sticker{FileID: id, Emoji: f.Emoji, Width: 512, Height: 512,
			Animated: f.Kind == telegram.Animated, Video: f.Kind == telegram.Video, Size: int64(len(f.Data))})
	}
	s.sets[strings.ToLower(name)] = set
}

// Sample fills the stand-in with the sets the tests use:
//
//   - HearthShapes: a still, an animated and a video sticker;
//   - HearthTiny: two stills;
//   - HearthMany: 120 stickers (ten of them animated), the size of
//     Telegram's largest sets;
//   - HearthHostile: files that are not what they say, among good ones.
func (s *Server) Sample() {
	s.Add("HearthShapes", "Hearth shapes", "",
		File{"🟢", telegram.Still, Still()}, File{"🟦", telegram.Animated, TGS(30)}, File{"🟧", telegram.Video, Video()})
	s.Add("HearthTiny", "Hearth tiny", "", File{"⭐", telegram.Still, Still()}, File{"🌙", telegram.Still, Still()})
	emoji := []string{"😀", "😂", "🥰", "😎", "🤔", "😴", "🥳", "😭", "👍", "🙏", "🔥", "🎉"}
	var many []File
	for i := range 120 {
		f := File{emoji[i%len(emoji)], telegram.Still, Still()}
		if i%12 == 5 {
			f = File{emoji[i%len(emoji)], telegram.Animated, TGS(12)}
		}
		many = append(many, f)
	}
	s.Add("HearthMany", "Hearth many", "", many...)
	s.Add("HearthHostile", "Hearth hostile", "",
		File{"🟢", telegram.Still, Still()},
		File{"💣", telegram.Animated, Gzip(bytes.Repeat([]byte(" "), 64<<20))},
		File{"🕳", telegram.Animated, Gzip([]byte(strings.Repeat("[", 200000)))},
		File{"⏳", telegram.Animated, TGS(30 * 120)},
		File{"🎭", telegram.Still, []byte("<html><script>alert(1)</script></html>")},
		File{"🎞", telegram.Video, LongVideo()},
		File{"🧨", telegram.Video, append([]byte{0x1a, 0x45, 0xdf, 0xa3}, bytes.Repeat([]byte{0xff}, 4096)...)},
		File{"🟦", telegram.Animated, TGS(30)})
}

// Busy makes the next n getStickerSet calls answer "Too Many Requests".
func (s *Server) Busy(n int) {
	s.mu.Lock()
	s.busy = n
	s.mu.Unlock()
}

// Calls is how many requests of a kind came ("getStickerSet", "getFile",
// "file").
func (s *Server) Calls(kind string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[kind]
}

func fail(w http.ResponseWriter, code int, description string, extra map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	out := map[string]any{"ok": false, "error_code": code, "description": description}
	if extra != nil {
		out["parameters"] = extra
	}
	_ = json.NewEncoder(w).Encode(out)
}

func result(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": v})
}

// ServeHTTP answers as the Bot API does, for the bot's own token only.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if path, ok := strings.CutPrefix(r.URL.Path, "/file/bot"+s.token+"/"); ok {
		s.calls["file"]++
		id := strings.TrimSuffix(strings.TrimPrefix(path, "stickers/"), ".bin")
		data, ok := s.files[id]
		if !ok {
			fail(w, http.StatusNotFound, "Not Found", nil)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(data)
		return
	}
	method, ok := strings.CutPrefix(r.URL.Path, "/bot"+s.token+"/")
	if !ok {
		fail(w, http.StatusUnauthorized, "Unauthorized", nil)
		return
	}
	s.calls[method]++
	switch method {
	case "getStickerSet":
		if s.busy > 0 {
			s.busy--
			fail(w, http.StatusTooManyRequests, "Too Many Requests: retry after 1", map[string]any{"retry_after": 1})
			return
		}
		asked := r.URL.Query().Get("name")
		set, ok := s.sets[strings.ToLower(asked)]
		if base, _, cut := strings.Cut(strings.ToLower(asked), "_x"); !ok && cut {
			// "<set>_x<anything>" is the set under a name of the test's
			// own, so tests running side by side each bring in a pack
			// nobody else has.
			if set, ok = s.sets[base]; ok {
				set.Name = asked
			}
		}
		if !ok {
			fail(w, http.StatusBadRequest, "Bad Request: STICKERSET_INVALID", nil)
			return
		}
		result(w, set)
	case "getFile":
		id := r.URL.Query().Get("file_id")
		data, ok := s.files[id]
		if !ok {
			fail(w, http.StatusBadRequest, "Bad Request: invalid file_id", nil)
			return
		}
		result(w, map[string]any{"file_id": id, "file_size": len(data), "file_path": "stickers/" + id + ".bin"})
	default:
		fail(w, http.StatusNotFound, "Not Found", nil)
	}
}
