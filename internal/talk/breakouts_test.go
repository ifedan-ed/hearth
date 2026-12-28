package talk

import (
	"slices"
	"strconv"
	"testing"

	"github.com/golang-jwt/jwt/v5"
)

// The pure parts of breakout rooms (breakouts.go, livekit.go): the
// LiveKit names of a call's rooms and reading them back, dealing people
// into rooms at random, and the tokens: one room each, and a host's
// relay hidden and data only.

func TestBreakoutRoomNames(t *testing.T) {
	for _, c := range []struct {
		call int64
		n    int
		name string
	}{{7, 0, "hearth-call-7"}, {7, 1, "hearth-call-7-r1"}, {123, 50, "hearth-call-123-r50"}} {
		if got := breakoutRoom(c.call, c.n); got != c.name {
			t.Fatalf("breakoutRoom(%d, %d) = %q", c.call, c.n, got)
		}
		call, n, ok := callOfRoom(c.name)
		if !ok || call != c.call || n != c.n {
			t.Fatalf("callOfRoom(%q) = %d %d %v", c.name, call, n, ok)
		}
	}
	for _, bad := range []string{"other-7", "hearth-call-", "hearth-call-x", "hearth-call-7-r0", "hearth-call-7-r", "hearth-call-7-r01",
		"hearth-call-7-rx", "hearth-call--7", "hearth-call-07", "hearth-call-0", "hearth-call-7-r1-r2"} {
		if _, _, ok := callOfRoom(bad); ok {
			t.Fatalf("callOfRoom(%q) took it", bad)
		}
	}
}

func TestDeal(t *testing.T) {
	// No shuffle: the order kept, rooms dealt in turn.
	keep := func(int, func(i, j int)) {}
	got := deal([]int64{1, 2, 3, 4, 5}, 2, keep)
	want := []BreakoutSeat{{1, 1}, {2, 2}, {3, 1}, {4, 2}, {5, 1}}
	if !slices.Equal(got, want) {
		t.Fatalf("deal: %v", got)
	}
	// More rooms than people: one each, the rest empty.
	if got := deal([]int64{9, 8}, 5, keep); !slices.Equal(got, []BreakoutSeat{{9, 1}, {8, 2}}) {
		t.Fatalf("few: %v", got)
	}
	// Nobody: nothing.
	if got := deal(nil, 3, keep); len(got) != 0 {
		t.Fatalf("none: %v", got)
	}
	// Shuffled: everyone once, the rooms as even as they go.
	reverse := func(n int, swap func(i, j int)) {
		for i := 0; i < n/2; i++ {
			swap(i, n-1-i)
		}
	}
	people := []int64{10, 11, 12, 13, 14, 15, 16}
	got = deal(slices.Clone(people), 3, reverse)
	sizes := map[int]int{}
	seen := map[int64]bool{}
	for _, s := range got {
		sizes[s.Room]++
		seen[s.Who] = true
	}
	if len(seen) != 7 || sizes[1] != 3 || sizes[2] != 2 || sizes[3] != 2 || got[0].Who != 16 {
		t.Fatalf("shuffled: %v", got)
	}
}

func TestBreakoutTokens(t *testing.T) {
	l := &LiveKit{Key: "k", Secret: "a secret long enough for HS256 signing here"}
	read := func(tok string) (jwt.MapClaims, map[string]any) {
		var c jwt.MapClaims
		if _, err := jwt.ParseWithClaims(tok, &c, func(*jwt.Token) (any, error) { return []byte(l.Secret), nil }, jwt.WithIssuer("k")); err != nil {
			t.Fatal(err)
		}
		return c, c["video"].(map[string]any)
	}
	tok, err := l.RoomToken(42, 3, 5, "Ann", allRights)
	if err != nil {
		t.Fatal(err)
	}
	c, v := read(tok)
	if c["sub"] != "5" || c["name"] != "Ann" || v["room"] != "hearth-call-42-r3" || v["canPublish"] != true || v["hidden"] != nil {
		t.Fatalf("room token: %v", c)
	}
	if tok, _ = l.RoomToken(42, 0, 5, "Ann", allRights); func() bool { _, v := read(tok); return v["room"] != "hearth-call-42" }() {
		t.Fatal("JoinToken is not the main room's")
	}
	tok, _ = l.RelayToken(42, 0, 5, "Ann")
	c, v = read(tok)
	if c["sub"] != "relay-5" || v["room"] != "hearth-call-42" || v["hidden"] != true || v["canPublish"] != false || v["canSubscribe"] != false ||
		v["canPublishData"] != true || v["roomAdmin"] != nil {
		t.Fatalf("relay token: %v", c)
	}
	// A relay is never someone in the call.
	if _, ok := userOf(c["sub"].(string)); ok {
		t.Fatal("a relay counted as a person")
	}
	if _, ok := userOf(strconv.Itoa(-3)); !ok {
		t.Fatal("a guest not counted")
	}
}
