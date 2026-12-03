package copilot

import (
	"testing"

	"hearth/internal/jmap"
	"hearth/internal/mailapp"
)

// TestDraftsAutomated: no model call on mail no reply reaches (no-reply
// senders, bounces, mailing lists); a person's mail is read.
func TestDraftsAutomated(t *testing.T) {
	from := func(addr string) mailapp.MailText { return mailapp.MailText{From: []jmap.Address{{Email: addr}}} }
	for addr, want := range map[string]bool{
		"ada@example.org": false, "no-reply@shop.example": true, "NoReply@bank.example": true,
		"notifications@forge.example": true, "MAILER-DAEMON@mx.example": true, "bounce+123@list.example": true,
	} {
		if got := automated(from(addr)); got != want {
			t.Errorf("%s: %v", addr, got)
		}
	}
	list := from("ada@example.org")
	list.ListID = "<garden.lists.example>"
	if !automated(list) || !automated(mailapp.MailText{}) {
		t.Error("a list or a sender-less message drafted")
	}
	if replySubject("Meeting") != "Re: Meeting" || replySubject(" RE: Meeting ") != "RE: Meeting" {
		t.Error("reply subject")
	}
}
