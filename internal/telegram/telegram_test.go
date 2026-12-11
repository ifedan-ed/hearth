package telegram_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hearth/internal/telegram"
	"hearth/internal/telegram/tgtest"
)

const token = "123456:test-token-ABCDEF"

// standIn starts the stand-in Bot API and a client for it.
func standIn(t *testing.T) (*tgtest.Server, *telegram.Client) {
	t.Helper()
	s := tgtest.New(token)
	s.Sample()
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return s, telegram.New(srv.URL, token)
}

// TestSetName: a pack is named by its link in any of Telegram's forms or
// by its bare name; anything else names nothing, so nothing a person
// pastes ever reaches the Bot API but a name of Telegram's own shape.
func TestSetName(t *testing.T) {
	for in, want := range map[string]string{
		"HearthShapes":                               "hearthshapes",
		"  hearth_shapes_2  ":                        "hearth_shapes_2",
		"https://t.me/addstickers/HearthShapes":      "hearthshapes",
		"http://t.me/addstickers/HearthShapes/":      "hearthshapes",
		"t.me/addstickers/HearthShapes":              "hearthshapes",
		"https://telegram.me/addstickers/Hearth":     "hearth",
		"https://www.t.me/addstickers/Hearth?x=1":    "hearth",
		"tg://addstickers?set=HearthShapes":          "hearthshapes",
		"":                                           "",
		"https://t.me/HearthShapes":                  "",
		"https://t.me/addemoji/HearthShapes":         "",
		"https://example.org/addstickers/Hearth":     "",
		"https://t.me/addstickers/../getMe":          "",
		"https://t.me/addstickers/a/b":               "",
		"name with spaces":                           "",
		"name?x=1":                                   "",
		strings.Repeat("a", 65):                      "",
		"https://t.me/addstickers/Hearth%2F..%2Fx":   "",
		"https://evil.example/t.me/addstickers/Pack": "",
	} {
		if got := telegram.SetName(in); got != want {
			t.Errorf("SetName(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestSetAndFiles: a set is read with its stickers' kinds and emoji, a
// file comes whole within the limit and is refused over it, and what
// Telegram answers for an unknown set, a refused token and "wait" each
// come back as their own error.
func TestSetAndFiles(t *testing.T) {
	s, c := standIn(t)
	set, err := c.StickerSet(t.Context(), "hearthshapes")
	if err != nil {
		t.Fatal(err)
	}
	if set.Title != "Hearth shapes" || set.Type != "regular" || len(set.Stickers) != 3 {
		t.Fatalf("set: %+v", set)
	}
	kinds := []string{set.Stickers[0].Kind(), set.Stickers[1].Kind(), set.Stickers[2].Kind()}
	if strings.Join(kinds, ",") != "still,animated,video" || set.Stickers[0].Emoji != "🟢" {
		t.Fatalf("stickers: %v %+v", kinds, set.Stickers[0])
	}
	data, err := c.File(t.Context(), set.Stickers[0].FileID, 1<<20)
	if err != nil || string(data) != string(tgtest.Still()) {
		t.Fatalf("file: %d bytes, %v", len(data), err)
	}
	if _, err := c.File(t.Context(), set.Stickers[0].FileID, 100); !errors.Is(err, telegram.ErrTooLarge) {
		t.Fatalf("a file over the limit: %v", err)
	}
	if _, err := c.StickerSet(t.Context(), "nosuchset"); !errors.Is(err, telegram.ErrNoSet) {
		t.Fatalf("an unknown set: %v", err)
	}
	if _, err := c.StickerSet(t.Context(), "not a name"); !errors.Is(err, telegram.ErrNoSet) || s.Calls("getStickerSet") != 2 {
		t.Fatalf("a name of the wrong shape must not be asked: %v, %d calls", err, s.Calls("getStickerSet"))
	}
	s.Busy(1)
	var busy *telegram.Busy
	if _, err := c.StickerSet(t.Context(), "hearthshapes"); !errors.As(err, &busy) || busy.After <= 0 {
		t.Fatalf("asked to wait: %v", err)
	}
	if telegram.New("https://api.telegram.org", "") != nil {
		t.Fatal("no token must be no client")
	}
}

// TestNoTokenInErrors: the bot token is in every address of the Bot
// API, and no error may carry it: not a refused token, a server that is
// gone, an answer that is not JSON, nor a redirect (never followed).
func TestNoTokenInErrors(t *testing.T) {
	check := func(what string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: no error", what)
		}
		if strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "/bot") {
			t.Fatalf("%s: the error names the token's address: %v", what, err)
		}
	}
	s := tgtest.New("another-token")
	srv := httptest.NewServer(s)
	wrong := telegram.New(srv.URL, token)
	_, err := wrong.StickerSet(t.Context(), "hearthshapes")
	if !errors.Is(err, telegram.ErrToken) {
		t.Fatalf("a refused token: %v", err)
	}
	check("refused", err)
	srv.Close()
	_, err = wrong.StickerSet(t.Context(), "hearthshapes")
	check("server gone", err)

	var elsewhere int
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhere++ }))
	defer other.Close()
	odd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "getFile") {
			http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("<html>not the Bot API</html>"))
	}))
	defer odd.Close()
	c := telegram.New(odd.URL, token)
	_, err = c.StickerSet(t.Context(), "hearthshapes")
	check("not JSON", err)
	_, err = c.File(t.Context(), "x", 100)
	check("redirect", err)
	if elsewhere != 0 {
		t.Fatal("a redirect was followed, taking the token's address elsewhere")
	}
}
