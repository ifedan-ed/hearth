package signing

import (
	"strings"
	"testing"

	"hearth/internal/mail/mailtest"
)

// sample is a request's facts as the tests mail them.
var sample = about{Document: "Lease <b>2027</b>", Sender: "Ada Obi", SenderEmail: "ada@example.org", Message: "Hello,\nplease sign by Friday.",
	Due: "12 December 2026", DaysLeft: 3, RemindDays: 2, Verify: VerifyEmailCode, Signer: "Sam Okafor", Reason: "Wrong dates",
	Result: "/Signing/Lease (signed).pdf", Certificate: "/Signing/Lease (signing certificate).pdf"}

func look() mailView {
	return mailView{Instance: "Hearth Suite", Site: "https://hearth.example.org"}
}

// TestMailsRender: every signing mail matches its golden parts and keeps
// the mail design's rules (mailtest), keeps the facts escaped, and its
// admin preview is the same page with links that lead nowhere.
func TestMailsRender(t *testing.T) {
	for _, d := range mailDefaults {
		v := look().compose(d.kind, nil, sample, "https://hearth.example.org/sign/abc")
		if d.kind == MailCompleted || d.kind == MailOwnerCompleted {
			v.Note = attachedNote(true)
		}
		msg, err := v.render("sam@example.org")
		if err != nil {
			t.Fatalf("%s: %v", d.kind, err)
		}
		mailtest.Golden(t, "signing-"+string(d.kind), msg)
		if strings.Contains(msg.HTML, "<b>2027</b>") || !strings.Contains(msg.HTML, "Lease &lt;b&gt;2027&lt;/b&gt;") {
			t.Errorf("%s: the document's name is not escaped", d.kind)
		}
		if !strings.Contains(msg.Text, "Lease <b>2027</b>") || !strings.Contains(msg.Text, "-- \n") {
			t.Errorf("%s: text part:\n%s", d.kind, msg.Text)
		}
		page, err := v.letter().Page(true)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(page, "href=") || !strings.Contains(page, "data:image/png;base64,") {
			t.Errorf("%s: the preview's page has links, or no mark", d.kind)
		}
		if (v.URL != "") != strings.Contains(msg.HTML, `href="https://hearth.example.org/sign/abc"`) {
			t.Errorf("%s: the button for %q", d.kind, v.URL)
		}
	}
}

// TestMailInvite: the request mail says who asks, the message, the due
// date, the reminders and the identity check, in both parts, with the
// safety note; the reminder counts the days left.
func TestMailInvite(t *testing.T) {
	msg, _ := look().compose(MailInvite, nil, sample, "https://hearth.example.org/sign/abc").render("sam@example.org")
	for _, want := range []string{"Ada Obi sent you Lease <b>2027</b> to sign"} {
		if msg.Subject != want {
			t.Errorf("subject %q, want %q", msg.Subject, want)
		}
	}
	for _, want := range []string{"Ada Obi (ada@example.org)", "please sign by Friday.", "Sign by: 12 December 2026", "Every 2 days until signed",
		"A code is sent to this address", "Review and sign:\nhttps://hearth.example.org/sign/abc", "do not forward"} {
		if !strings.Contains(msg.Text, want) {
			t.Errorf("text lacks %q:\n%s", want, msg.Text)
		}
	}
	if !strings.Contains(msg.HTML, "prefers-color-scheme: dark") || !strings.Contains(msg.HTML, `bgcolor="#0070ad"`) || !strings.Contains(msg.Text, "Ada Obi wrote:\nHello,") {
		t.Error("no dark palette, or no button cell Outlook draws")
	}
	rem, _ := look().compose(MailReminder, nil, sample, "x").render("s")
	if !strings.Contains(rem.Text, "12 December 2026 (3 days left)") || strings.Contains(rem.Text, "Every 2 days") {
		t.Errorf("reminder:\n%s", rem.Text)
	}
}

// TestMailWording: the admins' wording replaces Hearth's own, its
// placeholders filled with escaped values; an unknown placeholder, a
// subject over two lines, or an unknown mail is refused.
func TestMailWording(t *testing.T) {
	admin := map[MailKind]Wording{MailInvite: {Subject: "Signature needed: {document} ({due})", Heading: "{sender} at {instance} needs you, {signer}"}}
	if err := checkWording(admin); err != nil {
		t.Fatal(err)
	}
	msg, _ := look().compose(MailInvite, admin, sample, "x").render("s")
	if msg.Subject != "Signature needed: Lease <b>2027</b> (12 December 2026)" {
		t.Errorf("subject %q", msg.Subject)
	}
	if !strings.Contains(msg.HTML, "Ada Obi at Hearth Suite needs you, Sam Okafor") {
		t.Error("heading not used")
	}
	// Markup in the wording is text too.
	admin[MailInvite] = Wording{Heading: `<a href="https://evil.example">{document}</a>`}
	msg, _ = look().compose(MailInvite, admin, sample, "x").render("s")
	if strings.Contains(msg.HTML, `<a href="https://evil.example">`) {
		t.Error("the wording's markup reached the HTML")
	}
	for _, bad := range []map[MailKind]Wording{
		{MailInvite: {Subject: "{password}"}},
		{MailInvite: {Subject: "one\ntwo"}},
		{"newsletter": {Subject: "hi"}},
	} {
		if err := checkWording(bad); err == nil {
			t.Errorf("%v was not refused", bad)
		}
	}
	if raw, err := cleanWording(map[MailKind]Wording{MailPaper: {Subject: "  ", Heading: " "}, MailInvite: {Subject: " a  b "}}); err != nil || string(raw) != `{"invite":{"subject":"a b","heading":""}}` {
		t.Errorf("clean: %s %v", raw, err)
	}
}
