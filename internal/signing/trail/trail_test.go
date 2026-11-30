package trail

import (
	"errors"
	"testing"
	"time"
)

// sample is a three-event trail as Hearth writes one.
func sample() []Event {
	t0 := time.Date(2026, 11, 24, 9, 30, 0, 123456000, time.UTC)
	var out []Event
	var last *Event
	for i, e := range []Event{
		{At: t0, Kind: "created", Actor: "Olga", IP: "203.0.113.5", UserAgent: "Firefox", SHA256Before: "aa", SHA256After: "bb", Detail: "2 signers"},
		{At: t0.Add(time.Minute), Kind: "verified", Actor: "Bob <bob@example.org>", Signer: 7, IP: "2001:db8::1", UserAgent: "Safari", Detail: "Email code to b***@example.org"},
		{At: t0.Add(2 * time.Minute), Kind: "signed", Actor: "Zoë Ünal", Signer: 8, Detail: "Unterschrift: gezeichnet\nzweite Zeile"},
	} {
		n := Next(42, last, e)
		if n.Seq != i+1 {
			panic("numbering")
		}
		out = append(out, n)
		last = &out[len(out)-1]
	}
	return out
}

// The rule's answers for a fixed trail never change: the other checkers
// (sign_event_hash in SQL, scripts/signing-legal/verify_trail.py) are
// held to the same values.
func TestKnownHashes(t *testing.T) {
	ev := sample()
	if ev[0].Hash != "8daee28618737907c50d687eeea9720415a2c7685384db9612b534efc704930b" {
		t.Errorf("first hash %s", ev[0].Hash)
	}
	if ev[2].Hash != "4171e1aa8ff7e0b15869b4340e82ecfb64b7affc046345bfbc8c15d8f6385512" {
		t.Errorf("head %s", ev[2].Hash)
	}
}

func TestVerifyFindsTampering(t *testing.T) {
	good := sample()
	head, err := Verify(42, good)
	if err != nil || head != good[2].Hash {
		t.Fatalf("an untouched trail: head %q, %v", head, err)
	}
	if h, err := Verify(42, nil); err != nil || h != "" {
		t.Fatalf("an empty trail: %q %v", h, err)
	}
	cases := map[string]func([]Event) []Event{
		"a changed detail":     func(e []Event) []Event { e[1].Detail += "!"; return e },
		"a changed address":    func(e []Event) []Event { e[0].IP = "198.51.100.1"; return e },
		"a moved time":         func(e []Event) []Event { e[2].At = e[2].At.Add(time.Microsecond); return e },
		"an event removed":     func(e []Event) []Event { return append(e[:1], e[2:]...) },
		"two events swapped":   func(e []Event) []Event { e[1], e[2] = e[2], e[1]; return e },
		"another request's":    func(e []Event) []Event { return e }, // checked under request 43 below
		"a rehashed change":    func(e []Event) []Event { e[1].Detail = "x"; e[1].Hash = Hash(42, e[1]); return e },
		"the first one gone":   func(e []Event) []Event { return e[1:] },
		"an event added later": func(e []Event) []Event { x := e[2]; x.Seq = 4; return append(e, x) },
	}
	for name, change := range cases {
		events := change(append([]Event(nil), good...))
		req := int64(42)
		if name == "another request's" {
			req = 43
		}
		_, err := Verify(req, events)
		var b *Broken
		if !errors.As(err, &b) {
			t.Errorf("%s: not found (%v)", name, err)
		}
	}
}

func TestStampKeepsMicroseconds(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 6000, time.FixedZone("WAT", 3600))
	if got := Stamp(at); got != "2026-01-02T02:04:05.000006Z" {
		t.Fatalf("stamp %s", got)
	}
}
