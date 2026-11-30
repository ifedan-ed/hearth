package translate

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"hearth/internal/fault"
	"hearth/internal/translate/translatetest"
)

func TestSentences(t *testing.T) {
	got := sentences("It was late. \"Who's there?\" she asked (quietly).\n\nNo answer… Then e.g. a line\nof a PDF")
	want := []span{
		{"It was late.", " "}, {"\"Who's there?\"", " "}, {"she asked (quietly).", "\n\n"}, {"No answer…", " "}, {"Then e.g.", " "}, {"a line\nof a PDF", ""},
	}
	if len(got) != len(want) {
		t.Fatalf("%q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %q, want %q", i, got[i], want[i])
		}
	}
	// A decimal point or a dotted name is not an end.
	if got := sentences("It costs 3.50 in U.S.A.today"); len(got) != 1 {
		t.Errorf("%q", got)
	}
}

func TestBatch(t *testing.T) {
	var spans []span
	for range 10 {
		spans = append(spans, span{text: strings.Repeat("a", 500)})
	}
	b := batch(spans)
	if len(b) != 5 || len(b[0]) != 2 {
		t.Errorf("%d batches, the first of %d", len(b), len(b[0]))
	}
}

// standIn is the LibreTranslate stand-in on a test server.
func standIn(t *testing.T) (*translatetest.Server, *httptest.Server) {
	lt := &translatetest.Server{}
	srv := httptest.NewServer(lt)
	t.Cleanup(srv.Close)
	return lt, srv
}

// TestStream: the first sentence alone, then the rest in batches, each
// piece with the space after it; the source as given, or auto.
func TestStream(t *testing.T) {
	lt, srv := standIn(t)
	c := New(srv.URL + "/")
	ctx := context.Background()
	text := "One fish. Two fish.\n\n" + strings.Repeat("Red fish blue fish. ", 80)
	st, err := c.Start(ctx, text, "", "es")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.First) != 1 || st.First[0].Text != "[es<auto] One fish. " {
		t.Fatalf("first %q", st.First)
	}
	var rest []string
	if err := st.Rest(ctx, func(p Piece) error { rest = append(rest, p.Text); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(rest) != 81 || rest[0] != "[es<auto] Two fish.\n\n" || rest[80] != "[es<auto] Red fish blue fish." {
		t.Errorf("%d pieces: %q ... %q", len(rest), rest[0], rest[len(rest)-1])
	}
	got := lt.Requests()
	if n := len(got); n < 3 || n > 4 {
		t.Errorf("%d requests for %d characters", n, len(text))
	}
	if got[0]["format"] != "text" {
		t.Errorf("first request %v", got[0])
	}
	st, err = c.Start(ctx, "Hola.", "es", "en")
	if err != nil || st.First[0].Text != "[en<es] Hola." {
		t.Errorf("source given: %v %v", st, err)
	}
	if err := c.Check(ctx); err != nil {
		t.Errorf("check: %v", err)
	}
}

// TestRefusals: not set up, a bad language, nothing or too much, the
// server's own refusal passed on, a server that is down.
func TestRefusals(t *testing.T) {
	ctx := context.Background()
	var off *Client
	if _, err := off.Start(ctx, "Hello.", "", "es"); !errors.Is(err, ErrOff) || New("") != nil {
		t.Errorf("not set up: %v", err)
	}
	lt, srv := standIn(t)
	c := New(srv.URL)
	for _, bad := range []struct{ text, from, to string }{{"Hello.", "", "de"}, {"Hello.", "it", "es"}, {"   ", "", "es"}, {strings.Repeat("a", MaxText+1), "", "es"}} {
		if _, err := c.Start(ctx, bad.text, bad.from, bad.to); err == nil {
			t.Errorf("%q %s to %s taken", bad.text[:min(10, len(bad.text))], bad.from, bad.to)
		}
	}
	if len(lt.Requests()) != 0 {
		t.Errorf("a refused request reached the server")
	}
	lt.Set(func(s *translatetest.Server) { s.Refuse = "es is not available as a target language" })
	_, err := c.Start(ctx, "Hello.", "", "es")
	f, ok := fault.As(err)
	if !ok || f.Code != "translate_refused" || !strings.Contains(f.Message, "not available") {
		t.Errorf("refusal: %v", err)
	}
	lt.Set(func(s *translatetest.Server) { s.Refuse, s.Langs = "", `[{"code":"en","targets":["es"]}]` })
	if err := c.Check(ctx); err == nil {
		t.Error("a server without French passed the check")
	}
	srv.Close()
	if _, err := c.Start(ctx, "Hello.", "", "es"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("down: %v", err)
	}
}
