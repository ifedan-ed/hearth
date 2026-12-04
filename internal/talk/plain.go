package talk

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// Standard rooms' messages (docs/talk-format.md, "Standard rooms"). A
// Standard room is one the server can read: its messages are not sealed
// but written in the clear, with the same 54-byte header as a sealed
// message (magic HRTC, generation 0, sender's pgen 0) followed by the
// payload's JSON as it is, with no padding and no signature. Keeping the
// header lets every route, the outbox, the event stream and the devices
// handle both kinds of message the same way; only opening differs.
//
// The sender in the header is a member's id, 0 for what the server
// writes itself (a bot, the Copilot, a reminder; the payload names it)
// or a guest's id negated (talk_guests).

const plainMagic = "HRTC"

// Payload fields only the server may write in a Standard room: they name
// who a message is from when that is not a member (a bot, the Copilot,
// a guest, a person in an imported chat with no account here). A
// member's message carrying one is refused, so nobody can pose as one.
var serverOnly = []string{"bot", "botName", "from", "guest"}

// Plain is a Standard room's message as the server reads it.
type Plain struct {
	Head    Head
	Payload []byte
}

// ParsePlain checks a Standard room's message: the header's layout (room
// set, generation and pgen 0, a known kind, a reference not below 0) and
// a payload that is one JSON object of version 1 within the payload
// limit.
func ParsePlain(m []byte) (Plain, bool) {
	if len(m) <= headLen || len(m) > headLen+maxPayload || string(m[:4]) != plainMagic || m[4] != 1 ||
		m[5] < KindMessage || m[5] > KindNotice {
		return Plain{}, false
	}
	h := Head{Kind: int16(m[5]), Room: int64(binary.BigEndian.Uint64(m[6:14])), Generation: int32(binary.BigEndian.Uint32(m[14:18])),
		Sender: int64(binary.BigEndian.Uint64(m[18:26])), SenderPgen: int32(binary.BigEndian.Uint32(m[26:30])),
		Ref: int64(binary.BigEndian.Uint64(m[30:38])), Client: m[38:54]}
	if h.Room <= 0 || h.Generation != 0 || h.SenderPgen != 0 || h.Ref < 0 {
		return Plain{}, false
	}
	p := m[headLen:]
	var v struct {
		V int `json:"v"`
	}
	if t := bytes.TrimSpace(p); !utf8.Valid(p) || len(t) == 0 || t[0] != '{' || json.Unmarshal(p, &v) != nil || v.V != 1 {
		return Plain{}, false
	}
	return Plain{Head: h, Payload: p}, true
}

// IsPlain says whether stored bytes are a Standard room's message.
func IsPlain(m []byte) bool { return len(m) >= 4 && string(m[:4]) == plainMagic }

// PlainMessage writes a Standard room's message: the header of h (its
// generation and pgen are always 0) and the payload as it is.
func PlainMessage(h Head, payload []byte) []byte {
	m := make([]byte, headLen, headLen+len(payload))
	copy(m, plainMagic)
	m[4] = 1
	m[5] = byte(h.Kind)
	binary.BigEndian.PutUint64(m[6:], uint64(h.Room))
	binary.BigEndian.PutUint64(m[18:], uint64(h.Sender))
	binary.BigEndian.PutUint64(m[30:], uint64(h.Ref))
	copy(m[38:54], h.Client)
	return append(m, payload...)
}

// fromMember says whether a payload is one a member may send: it carries
// none of the fields only the server writes.
func fromMember(payload []byte) bool {
	var top map[string]json.RawMessage
	if json.Unmarshal(payload, &top) != nil {
		return false
	}
	for _, k := range serverOnly {
		if _, ok := top[k]; ok {
			return false
		}
	}
	return true
}

// Body is the part of a payload the server reads for search and the
// Copilot: the words, and what stands for words in a message that has
// none (a file's or picture's name, a card's or poll's title).
type Body struct {
	Text  string `json:"text"`
	Title string `json:"title"`
	Bot   string `json:"bot"`
	// BotName and From name the writer of a message no member sent.
	BotName string `json:"botName"`
	From    string `json:"from"`
	File    *struct {
		Name string `json:"name"`
	} `json:"file"`
	Pic *struct {
		Name string `json:"name"`
	} `json:"pic"`
	Card *struct {
		Title string `json:"title"`
	} `json:"card"`
	Poll *struct {
		Question string `json:"question"`
	} `json:"poll"`
	Emoji string `json:"emoji"`
	On    bool   `json:"on"`
}

// ReadBody reads a payload's words (zero when it is not JSON).
func ReadBody(payload []byte) Body {
	var b Body
	_ = json.Unmarshal(payload, &b)
	return b
}

// maxWords bounds what one message gives the search index.
const maxWords = 16 << 10

// Words is what a Standard room's message gives the search index: nil
// for what is not written (a reaction, a notice) or has nothing to find.
func Words(kind int16, payload []byte) *string {
	if kind != KindMessage && kind != KindEdit {
		return nil
	}
	b := ReadBody(payload)
	parts := []string{b.Title, b.Text}
	if b.File != nil {
		parts = append(parts, b.File.Name)
	}
	if b.Pic != nil {
		parts = append(parts, b.Pic.Name)
	}
	if b.Card != nil {
		parts = append(parts, b.Card.Title)
	}
	if b.Poll != nil {
		parts = append(parts, b.Poll.Question)
	}
	w := strings.TrimSpace(strings.Join(strings.Fields(strings.Join(parts, " ")), " "))
	if w == "" {
		return nil
	}
	if len(w) > maxWords {
		w = strings.ToValidUTF8(w[:maxWords], "")
	}
	return &w
}
