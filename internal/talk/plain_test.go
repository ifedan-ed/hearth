package talk

import (
	"bytes"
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
