package mailsrc

import "testing"

func TestStripQuoted(t *testing.T) {
	in := "Thanks, see you Tuesday.\n\nOn Mon, 3 Nov 2026 at 10:00, Ann <ann@example.com> wrote:\n> Shall we meet?\n> Ann"
	got := clean(stripQuoted(in))
	if got != "Thanks, see you Tuesday." {
		t.Fatalf("got %q", got)
	}
	in = "Top\n> quoted\nmiddle\n-----Original Message-----\nold"
	if got := clean(stripQuoted(in)); got != "Top\nmiddle" {
		t.Fatalf("got %q", got)
	}
}

func TestClean(t *testing.T) {
	got := clean("  a   b \r\n\r\n\r\n\n c\t\td  ")
	if got != "a b\n\nc d" {
		t.Fatalf("got %q", got)
	}
}

func TestHTMLToText(t *testing.T) {
	in := `<html><head><style>p{}</style></head><body><p>Hello&nbsp;<b>there</b></p><blockquote>old stuff</blockquote><div>Bye &amp; thanks</div><script>x()</script></body></html>`
	got := clean(htmlToText(in))
	if got != "Hello there\n\nBye & thanks" {
		t.Fatalf("got %q", got)
	}
}

func TestTextCarriesHeader(t *testing.T) {
	got := text(mailText{Subject: "Quarterly\nfigures", From: []textAddress{{Name: "Ann", Email: "ann@example.com"}},
		To: []textAddress{{Email: "ben@example.com"}}, Body: "Here they are.\n> old"})
	want := "Subject: Quarterly figures\nFrom: Ann <ann@example.com>\nTo: ben@example.com\n\nHere they are."
	if got != want {
		t.Fatalf("got %q", got)
	}
}

func TestTextOfEmptyMail(t *testing.T) {
	if got := text(mailText{Body: "> only a quote"}); got != "" {
		t.Fatalf("got %q", got)
	}
	// A subject alone is still something to find the mail by.
	if got := text(mailText{Subject: "Lunch"}); got != "Subject: Lunch" {
		t.Fatalf("got %q", got)
	}
}

func TestTextWithoutNUL(t *testing.T) {
	got := text(mailText{Subject: "Nu\x00ll", Body: "a\x00b"})
	if got != "Subject: Null\n\nab" {
		t.Fatalf("got %q", got)
	}
}
