package talkbots

import (
	"errors"
	"testing"
	"time"
)

// TestSign: the signature is HMAC-SHA256 over "timestamp.body" in hex,
// as the manual's verification snippet computes it (the vector was made
// with Python's hmac module, independently of this code).
func TestSign(t *testing.T) {
	got := Sign([]byte("test-secret"), "1764842400", []byte(`{"text":"hi"}`))
	want := "sha256=a7c70901d68263317e6f07118f57a147decb5c4660cfea7b77caadc12cc49efe"
	if got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if Sign([]byte("test-secret"), "1764842401", []byte(`{"text":"hi"}`)) == want {
		t.Fatal("the timestamp is not signed")
	}
	if Sign([]byte("other"), "1764842400", []byte(`{"text":"hi"}`)) == want {
		t.Fatal("the secret is not the key")
	}
}

func TestParsePoll(t *testing.T) {
	q, opts, err := ParsePoll(" Lunch where? | Pizza |  | Sushi | Salad ")
	if err != nil || q != "Lunch where?" || len(opts) != 3 || opts[0] != "Pizza" || opts[2] != "Salad" {
		t.Fatalf("%q %q %v", q, opts, err)
	}
	for _, bad := range []string{"", "Only a question", "Q? | one", " | A | B", "Q? | 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9 | 10 | 11"} {
		if _, _, err := ParsePoll(bad); !errors.Is(err, ErrBadPoll) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestParseRemind(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	// Thursday 3 December 2026, 14:30 in Berlin.
	now := time.Date(2026, 12, 3, 14, 30, 0, 0, berlin)
	cases := []struct {
		in   string
		here bool
		at   time.Time
		text string
	}{
		{"me in 10m stretch", false, now.Add(10 * time.Minute), "stretch"},
		{"here in 1h 30 minutes stand-up", true, now.Add(90 * time.Minute), "stand-up"},
		{"here in 2 days ship it", true, now.Add(48 * time.Hour), "ship it"},
		{"me at 15:00 call Ben", false, time.Date(2026, 12, 3, 15, 0, 0, 0, berlin), "call Ben"},
		// Past today: tomorrow.
		{"me at 9 water the plants", false, time.Date(2026, 12, 4, 9, 0, 0, 0, berlin), "water the plants"},
		{"me at 3pm tea", false, time.Date(2026, 12, 3, 15, 0, 0, 0, berlin), "tea"},
		{"here tomorrow review", true, time.Date(2026, 12, 4, 9, 0, 0, 0, berlin), "review"},
		{"here tomorrow at 16:45 demo", true, time.Date(2026, 12, 4, 16, 45, 0, 0, berlin), "demo"},
	}
	for _, c := range cases {
		here, at, text, err := ParseRemind(c.in, now, berlin)
		if err != nil || here != c.here || !at.Equal(c.at) || text != c.text {
			t.Errorf("%q: %v %v %q %v", c.in, here, at, text, err)
		}
	}
	for in, want := range map[string]error{
		"you in 10m x":       ErrBadRemind,
		"me in 10m":          ErrBadRemind,
		"me soon do it":      ErrBadRemind,
		"me at 25:00 x":      ErrBadRemind,
		"me at 13pm x":       ErrBadRemind,
		"me in 0m x":         ErrRemindRange,
		"me in 400 days x":   ErrRemindRange,
		"here at 14:30:00 x": ErrBadRemind,
	} {
		if _, _, _, err := ParseRemind(in, now, berlin); !errors.Is(err, want) {
			t.Errorf("%q: %v, want %v", in, err, want)
		}
	}
}
