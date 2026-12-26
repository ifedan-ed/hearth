package mail_test

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/mail"
	"hearth/internal/mail/mailtest"
)

const site = "https://cloud.example.org"

// samples is every mail this package writes, with the values the tests
// and the design's screenshots show.
func samples(t *testing.T) map[string]mail.Message {
	life := 10 * time.Minute
	must := func(m mail.Message, err error) mail.Message {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	until := time.Date(2026, 12, 17, 9, 30, 0, 0, time.UTC)
	event := mail.Event{From: "Ada Obi", FromEmail: "ada@example.org", Title: "Budget review", When: "Tuesday 15 December 2026, 10:00 to 11:00 (Europe/Berlin)",
		Location: "Room 4", Description: "We go through the 2027 numbers.", Site: site}
	invite := event
	invite.Kind, invite.Accept, invite.Tentative, invite.Decline = "request", site+"/p/answer/x?answer=accept", site+"/p/answer/x?answer=tentative", site+"/p/answer/x?answer=decline"
	update := event
	update.Kind, update.Link = "update", site+"/calendar/e/1"
	cancel := event
	cancel.Kind = "cancel"
	reply := event
	reply.Kind, reply.Answer, reply.Description, reply.Location = "reply", "accepted", "", ""
	reminder := event
	reminder.Kind, reminder.From, reminder.Link = "reminder", "", site+"/calendar/e/1"
	return map[string]mail.Message{
		"signin-code":      mail.SignInCode("sam@example.org", "086268", site+"/signin/link#a=sam%40example.org&c=086268&s=x", life, site),
		"second-step-code": mail.SecondStepCode("sam@example.org", "086268", life, site),
		"address-code":     mail.AddressCode("sam@example.org", "086268", "sam", life, site),
		"signing-code":     mail.SigningCode("sam@example.org", "086268", "Service agreement", life, site),
		"password-reset":   mail.Password("sam@example.org", mail.PasswordMail{Username: "sam", Link: site + "/reset#t", Life: time.Hour}, site),
		"password-first":   mail.Password("sam@example.org", mail.PasswordMail{Username: "sam", Link: site + "/reset#t", Life: time.Hour, First: true}, site),
		"account-added":    mail.Password("sam@example.org", mail.PasswordMail{Username: "sam", Link: site + "/reset#t", Life: 7 * 24 * time.Hour, First: true, By: "Ada Obi"}, site),
		"invite":           mail.Invite("sam@example.org", "Ada Obi", site+"/invite#t", until, site),
		"signup-confirm":   mail.SignupConfirm("sam@example.org", "sam", site+"/signup#t", 24*time.Hour, site),
		"signup-exists":    mail.SignupExists("sam@example.org", false, site),
		"signup-approved":  mail.SignupApproved("sam@example.org", "sam", site),
		"address-changed":  mail.AddressChanged("sam@example.org", "sam", "s•••@firm.org", site),
		"notice-mention":   mail.Notice("sam@example.org", "Ada Obi mentioned you in Budget 2027", site+"/files/f/12", "You can stop these mails in Settings, Profile.", site),
		"notice-form":      mail.Notice("sam@example.org", "New answer to “Team lunch”", site+"/forms/3/answers", "You can stop these mails in the form's settings.", site),
		"backup-failed":    mail.BackupFailed("admin@example.org", "The backup failed: restic: repository is locked", site),
		"mail-alarm":       mail.MailAlarm("admin@example.org", "Hearth Mail does not answer: no mail comes in or goes out", site, false),
		"mail-alarm-over":  mail.MailAlarm("admin@example.org", "Hearth Mail answers again", site, true),
		"test-mail":        mail.TestMail("admin@example.org", "Hearth Suite", "smtp.example.org", 465, "noreply@example.org"),
		"share": must(mail.ShareMessage("sam@example.org", mail.Share{Sharer: "Ada Obi", SharerEmail: "ada@example.org", Item: "Budget 2027.xlsx",
			Link: site + "/s/abc", Expires: &until, Password: true, Note: "Here are the numbers.\nPage 2 has the totals.", Site: site})),
		"share-guest": must(mail.ShareMessage("sam@example.org", mail.Share{Sharer: "Ada Obi", Item: "Photos", Folder: true,
			Link: site + "/files/shared?guest=sam%40example.org", Guest: true, Site: site})),
		"event-invite":   must(mail.EventMessage("sam@example.org", invite)),
		"event-update":   must(mail.EventMessage("sam@example.org", update)),
		"event-cancel":   must(mail.EventMessage("sam@example.org", cancel)),
		"event-reply":    must(mail.EventMessage("ada@example.org", reply)),
		"event-reminder": must(mail.EventMessage("sam@example.org", reminder)),
	}
}

// TestLetters: every mail of this package matches its golden text and
// HTML and keeps the design's rules (mailtest.Check).
func TestLetters(t *testing.T) {
	for name, m := range samples(t) {
		mailtest.Golden(t, name, m)
	}
}

// TestCodes: a code mail names the code in its subject (shown in a
// phone's notification, and offered for the field asking for it) and
// keeps it one run of digits in both parts, so a copy takes the code
// alone; the signing code names the document.
func TestCodes(t *testing.T) {
	all := samples(t)
	for _, name := range []string{"signin-code", "second-step-code", "address-code"} {
		m := all[name]
		if m.Subject != "Your Hearth Suite code: 086268" {
			t.Errorf("%s: subject %q", name, m.Subject)
		}
		if !strings.Contains(m.Text, "\n086268\n") || !strings.Contains(m.HTML, ">086268</div>") {
			t.Errorf("%s: the code is not one run of digits", name)
		}
	}
	if s := all["signing-code"].Subject; s != "Code to sign Service agreement" {
		t.Errorf("signing code subject %q", s)
	}
}

// TestValuesEscaped: names and notes are text in the HTML, never markup.
func TestValuesEscaped(t *testing.T) {
	m := mail.Notice("a@example.org", `<img src=x onerror=alert(1)> mentioned you`, site+"/x", "stop", site)
	if strings.Contains(m.HTML, "<img src=x") || !strings.Contains(m.HTML, "&lt;img src=x") {
		t.Fatal("a value reached the HTML as markup")
	}
	mailtest.Check(t, "escaped", m)
}

// TestLifetime: lifetimes in words.
func TestLifetime(t *testing.T) {
	for d, want := range map[time.Duration]string{10 * time.Minute: "10 minutes", time.Minute: "1 minute", time.Hour: "1 hour",
		24 * time.Hour: "24 hours", 48 * time.Hour: "2 days", 7 * 24 * time.Hour: "7 days"} {
		if got := mail.Lifetime(d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}
