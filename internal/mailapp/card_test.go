package mailapp

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/emersion/go-ical"

	"hearth/internal/config"
	"hearth/internal/jmap"
	"hearth/internal/pim"
	"hearth/internal/testenv"
)

// Answering a series from its first mail keeps what the calendar learnt
// since: a week cancelled and a week moved by mails of their own, and the
// person's reminder. Only the answer changes.
func TestAnswerKeepsTheCalendarsCopy(t *testing.T) {
	me := map[string]bool{"me@example.net": true}
	in := parse(t, request)
	held := parse(t, strings.NewReplacer("METHOD:REQUEST\r\n", "",
		"SUMMARY:Weekly\r\n", "SUMMARY:Weekly\r\nEXDATE:20270122T090000Z\r\n",
		"END:VEVENT\r\n", "BEGIN:VALARM\r\nACTION:DISPLAY\r\nDESCRIPTION:Mine\r\nTRIGGER:-PT7M\r\nEND:VALARM\r\nEND:VEVENT\r\n"+
			"BEGIN:VEVENT\r\nUID:u1\r\nDTSTAMP:20261121T090000Z\r\nSEQUENCE:2\r\nRECURRENCE-ID:20270129T090000Z\r\n"+
			"DTSTART:20270129T130000Z\r\nDTEND:20270129T140000Z\r\nSUMMARY:Weekly (moved)\r\nORGANIZER:mailto:olga@example.org\r\n"+
			"ATTENDEE;PARTSTAT=NEEDS-ACTION:mailto:me@example.net\r\nEND:VEVENT\r\n").Replace(request))
	written := func(c *ical.Calendar) string {
		t.Helper()
		raw, err := pim.EncodeICS(c)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	out, ok := answerCopy(in, held)
	if !ok {
		t.Fatal("refused as outdated")
	}
	setMyStatus(out, in, me, "ACCEPTED", "me@example.net", "Me")
	text := written(out)
	for _, want := range []string{"EXDATE:20270122T090000Z", "DTSTART:20270129T130000Z", "TRIGGER:-PT7M"} {
		if !strings.Contains(text, want) {
			t.Errorf("the answer lost %s", want)
		}
	}
	if s := summarize(out, me); s.MyStatus != "ACCEPTED" || strings.Contains(text, "METHOD") {
		t.Errorf("the copy says %q", s.MyStatus)
	}

	// A newer invitation is taken, with the person's reminder kept.
	later := parse(t, strings.NewReplacer("SEQUENCE:1", "SEQUENCE:3", "SUMMARY:Weekly", "SUMMARY:Fortnightly").Replace(request))
	out, ok = answerCopy(later, held)
	if text := written(out); !ok || !strings.Contains(text, "Fortnightly") || !strings.Contains(text, "TRIGGER:-PT7M") {
		t.Errorf("a newer invitation: %v\n%s", ok, text)
	}
	// An older one is refused, and a first one goes in as it is.
	if _, ok := answerCopy(in, stored(later)); ok {
		t.Error("an older invitation was taken")
	}
	if out, ok := answerCopy(in, nil); !ok || len(vevents(out)) != 1 {
		t.Error("a first invitation was not taken")
	}
}

// Adding a second mailbox asks each provider for its account form in the
// words it knows; Google gives a lasting sign-in only with consent.
func TestFreshSignIn(t *testing.T) {
	s := New(Deps{KV: testenv.Valkey(t), Config: config.Mailboxes{GoogleClientID: "g", MicrosoftClientID: "m"}})
	s.imap = func(context.Context, MailAccount, IMAPSettings, Secret, XOAuth2) (jmap.Conn, error) { return nil, nil }
	for _, c := range []struct{ address, provider, prompt string }{
		{"ada@gmail.com", "google", "select_account consent"}, {"ada@outlook.com", "microsoft", "login"},
	} {
		to, err := s.StartOAuth(context.Background(), User{ID: 1}, c.address, c.provider, true)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(to)
		if err != nil || u.Query().Get("prompt") != c.prompt {
			t.Errorf("%s: prompt %q, %v", c.provider, u.Query().Get("prompt"), err)
		}
	}
}
