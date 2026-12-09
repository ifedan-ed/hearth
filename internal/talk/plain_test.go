package talk

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// TestPlainMessage: a Standard room's message reads back as written, its
// layout is held (generation and pgen 0, one JSON object of version 1,
// the payload's bound), and the words kept for search are what can be
// found in it.
func TestPlainMessage(t *testing.T) {
	client := bytes.Repeat([]byte{7}, 16)
	h := Head{Kind: KindMessage, Room: 12, Sender: -3, Ref: 5, Client: client}
	m := PlainMessage(h, []byte(`{"v":1,"text":"Hello"}`))
	pl, ok := ParsePlain(m)
	if !ok || pl.Head.Room != 12 || pl.Head.Sender != -3 || pl.Head.Ref != 5 || !bytes.Equal(pl.Head.Client, client) || string(pl.Payload) != `{"v":1,"text":"Hello"}` {
		t.Fatalf("read back: %+v %v", pl, ok)
	}
	if HeadOf(m).Room != 12 || !IsPlain(m) {
		t.Fatal("HeadOf or IsPlain")
	}
	bad := map[string][]byte{
		"no payload": PlainMessage(h, nil),
		"version 2":  PlainMessage(h, []byte(`{"v":2}`)),
		"an array":   PlainMessage(h, []byte(`[1]`)),
		"not utf-8":  PlainMessage(h, []byte("{\"v\":1,\"text\":\"\xff\"}")),
		"too long":   PlainMessage(h, []byte(`{"v":1,"text":"`+strings.Repeat("x", maxPayload)+`"}`)),
		"no room":    PlainMessage(Head{Kind: 1, Client: client}, []byte(`{"v":1}`)),
		"kind 9":     PlainMessage(Head{Kind: 9, Room: 1, Client: client}, []byte(`{"v":1}`)),
		"blank":      PlainMessage(h, []byte(`   `)),
	}
	g := PlainMessage(h, []byte(`{"v":1}`))
	g[17] = 1 // a generation
	bad["a generation"] = g
	for name, m := range bad {
		if _, ok := ParsePlain(m); ok {
			t.Errorf("%s: taken", name)
		}
	}
	if !fromMember([]byte(`{"v":1,"text":"hi"}`)) || fromMember([]byte(`{"v":1,"text":"hi","botName":"x"}`)) {
		t.Fatal("fromMember")
	}
	for kind, c := range map[int16]struct{ payload, want string }{
		KindMessage:  {`{"v":1,"title":"Trip","text":"Who  can\ncome?"}`, "Trip Who can come?"},
		KindEdit:     {`{"v":1,"text":"new"}`, "new"},
		KindReaction: {`{"v":1,"emoji":"x","on":true}`, ""},
	} {
		w := Words(kind, []byte(c.payload))
		if (w == nil) != (c.want == "") || (w != nil && *w != c.want) {
			t.Errorf("words of kind %d: %v", kind, w)
		}
	}
	if w := Words(KindMessage, []byte(`{"v":1,"file":{"name":"Plan.pdf"}}`)); w == nil || *w != "Plan.pdf" {
		t.Errorf("a file's words: %v", w)
	}
}

// TestFromMemberAnySpelling: a member's payload carries no field only the
// server writes, in any spelling Go's JSON decoding (ReadBody) would read
// as one: that decoding matches names without regard to case, folding as
// strings.EqualFold does (the long s for "s" too).
func TestFromMemberAnySpelling(t *testing.T) {
	for _, p := range []string{`{"v":1,"From":"Maintainer"}`, `{"v":1,"FROM":"Maintainer"}`, `{"v":1,"BotName":"CI"}`, `{"v":1,"botname":"CI"}`,
		`{"v":1,"Bot":"copilot"}`, `{"v":1,"GUEST":true}`, "{\"v\":1,\"gue\u017ft\":true}", `{"v":1,"from":"a","From":"b"}`} {
		if fromMember([]byte(p)) {
			t.Errorf("%s: taken as a member's", p)
		}
		// Each is refused because a reader would take it: the test's own check.
		if b := ReadBody([]byte(p)); b.From == "" && b.BotName == "" && b.Bot == "" && !strings.Contains(strings.ToLower(p), "gue") {
			t.Errorf("%s: no reader takes it, the case proves nothing", p)
		}
	}
	for _, p := range []string{`{"v":1,"text":"from the bot, a guest"}`, `{"v":1,"fromage":"x","reply":{"seq":1,"from":"Ada","text":"hi"}}`} {
		if !fromMember([]byte(p)) {
			t.Errorf("%s: refused", p)
		}
	}
}

// TestWriter: who wrote a message is the sender the server stored. A
// member's payload names nobody; a guest's and a bot's names are marked.
func TestWriter(t *testing.T) {
	posing := Body{From: "Maintainer", BotName: "Maintainer", Bot: "copilot"}
	for _, c := range []struct {
		sender int64
		b      Body
		member string
		want   string
	}{
		{7, posing, "alice", "alice"},
		{7, posing, "", "Someone"},
		{-3, Body{From: "Maintainer"}, "", "Maintainer (guest)"},
		{-3, Body{From: "Maintainer", BotName: "CI", Bot: "copilot"}, "", "Maintainer (guest)"},
		{-3, Body{}, "", "Guest"},
		{0, Body{Bot: "webhook", BotName: "Maintainer"}, "", "Maintainer (bot)"},
		{0, Body{Bot: "copilot", BotName: "Copilot"}, "", "Copilot"},
		{0, Body{From: "Ben Okafor"}, "", "Ben Okafor"},
		{0, Body{}, "", "Bot"},
	} {
		if got := Writer(c.sender, c.b, c.member); got != c.want {
			t.Errorf("Writer(%d, %+v, %q) = %q, want %q", c.sender, c.b, c.member, got, c.want)
		}
	}
}

// TestPlainText: a message without its Markdown marks, held to the
// cases the web's plainText is held to (testdata/plaintext.json), and
// the search index gets that version.
func TestPlainText(t *testing.T) {
	raw, err := os.ReadFile("testdata/plaintext.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ Text, Plain string }
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		t.Fatalf("cases: %v", err)
	}
	for _, c := range cases {
		if got := PlainText(c.Text); got != c.Plain {
			t.Errorf("PlainText(%q) = %q, want %q", c.Text, got, c.Plain)
		}
	}
	w := Words(KindMessage, []byte("{\"v\":1,\"text\":\"**Budget** for [the trip](https://x.org/a_b)\\n- `x = 1`\"}"))
	if w == nil || *w != "Budget for the trip x = 1" {
		t.Errorf("Words = %v", w)
	}
}
