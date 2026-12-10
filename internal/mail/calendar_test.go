package mail

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
)

const inviteICS = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nMETHOD:REQUEST\r\nBEGIN:VEVENT\r\nUID:u1\r\nDTSTAMP:20261201T000000Z\r\n" +
	"DTSTART:20261201T090000Z\r\nDTEND:20261201T100000Z\r\nSUMMARY:Planning\r\nORGANIZER:mailto:ada@example.org\r\n" +
	"ATTENDEE;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:carol@example.net\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

func inviteMsg(t *testing.T) Message {
	m, err := EventMessage("carol@example.net", Event{Kind: "request", From: "Ada", FromEmail: "ada@example.org", Title: "Planning",
		When: "Tuesday 1 December 2026, 09:00 to 10:00 (UTC)", Location: "Room 4", Accept: "https://h.example/p/answer/x?answer=accept",
		Tentative: "https://h.example/p/answer/x?answer=tentative", Decline: "https://h.example/p/answer/x?answer=decline",
		Calendar: []byte(inviteICS), Method: "REQUEST"})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// An iMIP mail as Gmail, Outlook and Apple Mail read it: multipart/mixed
// holding a multipart/alternative (text, the HTML with its mark in a
// multipart/related, text/calendar with its method) and the invite.ics
// attachment, both the same calendar.
func TestInvitationLayout(t *testing.T) {
	m := New(Config{Host: "x", Port: 25, TLS: TLSNone, From: "noreply@example.org", FromName: "Hearth"})
	to, _ := mail.ParseAddress("carol@example.net")
	raw, err := m.build(inviteMsg(t), to)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Header.Get("Reply-To") != "<ada@example.org>" {
		t.Errorf("reply-to %q", msg.Header.Get("Reply-To"))
	}
	mt, params, _ := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if mt != "multipart/mixed" {
		t.Fatalf("top %s", mt)
	}
	mr := multipart.NewReader(msg.Body, params["boundary"])
	alt, err := mr.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	at, ap, _ := mime.ParseMediaType(alt.Header.Get("Content-Type"))
	if at != "multipart/alternative" {
		t.Fatalf("first part %s", at)
	}
	var kinds []string
	ar := multipart.NewReader(alt, ap["boundary"])
	for {
		p, err := ar.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		ct, cp, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
		kinds = append(kinds, ct)
		if ct == "multipart/related" {
			// The HTML with the mark it shows by cid:, inline.
			rr := multipart.NewReader(p, cp["boundary"])
			h, err := rr.NextPart()
			if err != nil || !strings.HasPrefix(h.Header.Get("Content-Type"), "text/html") {
				t.Fatalf("related: first part %v", err)
			}
			img, err := rr.NextPart()
			if err != nil || img.Header.Get("Content-ID") != "<"+LogoCID+">" || !strings.HasPrefix(img.Header.Get("Content-Disposition"), "inline") {
				t.Fatalf("related: the mark %v %v", err, img.Header)
			}
			if b, _ := io.ReadAll(base64.NewDecoder(base64.StdEncoding, img)); !bytes.Equal(b, logoPNG) {
				t.Fatal("related: the mark's bytes differ")
			}
			if _, err := rr.NextPart(); err != io.EOF {
				t.Fatal("related: more parts than expected")
			}
		}
		if ct == "text/calendar" {
			if cp["method"] != "REQUEST" {
				t.Errorf("method %q", cp["method"])
			}
			b, _ := io.ReadAll(base64.NewDecoder(base64.StdEncoding, p))
			if string(b) != inviteICS {
				t.Errorf("calendar part differs:\n%s", b)
			}
		}
	}
	if strings.Join(kinds, ",") != "text/plain,multipart/related,text/calendar" {
		t.Fatalf("alternatives %v", kinds)
	}
	att, err := mr.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	if att.FileName() != "invite.ics" || !strings.HasPrefix(att.Header.Get("Content-Type"), "application/ics") {
		t.Fatalf("attachment %v", att.Header)
	}
	if _, err := mr.NextPart(); err != io.EOF {
		t.Fatal("more parts than expected")
	}
}

// The same invitation through a real mail catcher.
func TestInvitationToMailpit(t *testing.T) {
	mp := mailpitEnv(t)
	m := New(Config{Host: mp.host, Port: mp.port, TLS: TLSNone, From: "noreply@hearth.example.org", FromName: "Hearth"})
	if err := m.Send(context.Background(), inviteMsg(t)); err != nil {
		t.Fatal(err)
	}
	got := mp.latest(t)
	if got["Subject"] != "Invitation: Planning" {
		t.Fatalf("subject %v", got["Subject"])
	}
	text, _ := got["Text"].(string)
	for _, want := range []string{"Ada invites you", "Room 4", "answer=accept"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q", want)
		}
	}
	atts, _ := got["Attachments"].([]any)
	if len(atts) != 1 || !strings.Contains(strings.ToLower(atts[0].(map[string]any)["FileName"].(string)), "invite.ics") {
		t.Errorf("attachments %v", got["Attachments"])
	}
}

// Files attached to a plain message: multipart/mixed with the text first,
// then each file under its own name, a non-ASCII name in RFC 2231 form.
func TestAttachments(t *testing.T) {
	to, _ := mail.ParseAddress("carol@example.net")
	pdf := []byte("%PDF-1.7 test")
	raw, err := Compose(mail.Address{Address: "noreply@example.org"}, to, Message{Subject: "Signed", Text: "Here.",
		Attachments: []Attachment{{Name: "Lease (signed).pdf", Type: "application/pdf", Data: pdf}, {Name: "Mietvertrag ä.pdf", Type: "application/pdf", Data: pdf}}})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	mt, params, _ := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if mt != "multipart/mixed" {
		t.Fatalf("top %s", mt)
	}
	mr := multipart.NewReader(msg.Body, params["boundary"])
	if p, err := mr.NextPart(); err != nil || !strings.HasPrefix(p.Header.Get("Content-Type"), "multipart/alternative") {
		t.Fatalf("first part: %v %v", err, p.Header)
	}
	for _, want := range []string{"Lease (signed).pdf", "Mietvertrag ä.pdf"} {
		p, err := mr.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		if p.FileName() != want {
			t.Errorf("file name %q, want %q", p.FileName(), want)
		}
		b, _ := io.ReadAll(base64.NewDecoder(base64.StdEncoding, p))
		if !bytes.Equal(b, pdf) {
			t.Errorf("%s: content differs", want)
		}
	}
	if _, err := mr.NextPart(); err != io.EOF {
		t.Fatal("more parts than expected")
	}
	// A file without a type is refused rather than sent unreadable.
	if _, err := Compose(mail.Address{Address: "noreply@example.org"}, to, Message{Subject: "x", Attachments: []Attachment{{Name: "a"}}}); err == nil {
		t.Error("an attachment without a type was accepted")
	}
}
