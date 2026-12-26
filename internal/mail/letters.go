package mail

// The words of Hearth's account and notice mails, each one Letter: the
// codes, the links that set a password or make an account, and the
// short notices. Kept together so they read as one voice and are tested
// as one set (letters_test.go); the callers fill in the values.
//
// Subjects that carry a code put it last ("Your Hearth code: 086268"):
// a phone's notification shows it, and iOS and Android offer a code
// that follows the word "code" for the field asking for it.

import (
	"strconv"
	"time"
)

// Lifetime is a link's or code's life in words: "10 minutes", "1 hour",
// "24 hours", "7 days".
func Lifetime(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return plural(int(d/(24*time.Hour)), "day")
	case d >= time.Hour:
		return plural(int(d/time.Hour), "hour")
	}
	return plural(int(d/time.Minute), "minute")
}

// plural is n with its noun: "1 day", "3 days".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// codeSubject is the subject of a mail whose point is a code.
func codeSubject(code string) string { return "Your Hearth Suite code: " + code }

// SignInCode is a code to sign in with by mail (guests, and anyone who
// asked for one), with the link that does the same where the sign-in
// began.
func SignInCode(to, code, link string, life time.Duration, site string) Message {
	return Letter{Subject: codeSubject(code), Preheader: "Your sign-in code is " + code,
		Heading: "Your sign-in code", Lead: "Enter it where you asked for it. It works once, for " + Lifetime(life) + ".",
		Code: code, Links: []Link{{Text: "Or sign in with this link", URL: link}},
		Why: "Someone asked to sign in to Hearth Suite with this address. If it was not you, ignore this mail.", Site: site}.MustMessage(to)
}

// SecondStepCode is the mailed second step after a password.
func SecondStepCode(to, code string, life time.Duration, site string) Message {
	return Letter{Subject: codeSubject(code), Preheader: "Your sign-in code is " + code,
		Heading: "Your sign-in code", Lead: "Enter it to finish signing in. It works once, for " + Lifetime(life) + ".",
		Code: code, Why: "Your password was just used to sign in. If it was not you, change your password.", Site: site}.MustMessage(to)
}

// AddressCode confirms a new address for an account.
func AddressCode(to, code, username string, life time.Duration, site string) Message {
	return Letter{Subject: codeSubject(code), Preheader: "Your code is " + code,
		Heading: "Confirm your address", Lead: "Enter this code to use this address for " + username + ". It works once, for " + Lifetime(life) + ".",
		Code: code, Why: "If you did not ask for it, ignore this mail: the address is not used without the code.", Site: site}.MustMessage(to)
}

// SigningCode is the code a signer types before a document opens.
// document is the request's name as the signer knows it.
func SigningCode(to, code, document string, life time.Duration, site string) Message {
	return Letter{Subject: "Code to sign " + document, Preheader: "Your code is " + code,
		Heading: "Code to sign " + document, Lead: "Enter it to open the document. It works for " + Lifetime(life) + ".",
		Code: code, Why: "You opened a link to sign this document. If it was not you, ignore this mail.", Site: site}.MustMessage(to)
}

// PasswordMail is a link that sets a password: a reset, a first
// password asked for, or the first one of an account an admin added
// (By names them).
type PasswordMail struct {
	Username string
	Link     string
	Life     time.Duration
	// First: the account has no password yet.
	First bool
	// By is the admin who made the account ("" none).
	By string
}

// Password writes a PasswordMail.
func Password(to string, p PasswordMail, site string) Message {
	works := "The link works once, for " + Lifetime(p.Life) + "."
	switch {
	case p.By != "":
		return Letter{Subject: p.By + " added you to Hearth Suite", Heading: "Welcome to Hearth Suite",
			Lead:   p.By + " made you an account: " + p.Username + ". Set your password to start.",
			Button: "Set your password", URL: p.Link, Note: works + " After that, choose Forgot password when you sign in.",
			Why: "You got this because " + p.By + " added you to Hearth Suite.", Site: site}.MustMessage(to)
	case p.First:
		return Letter{Subject: "Set your Hearth Suite password", Heading: "Set your password",
			Lead: "For the account " + p.Username + ". " + works, Button: "Set your password", URL: p.Link,
			Why: "Someone asked to set this account's password. If it was not you, ignore this mail.", Site: site}.MustMessage(to)
	}
	return Letter{Subject: "Reset your Hearth Suite password", Heading: "Reset your password",
		Lead: "For the account " + p.Username + ". " + works, Button: "Choose a new password", URL: p.Link,
		Why: "Someone asked to reset this account's password. If it was not you, ignore this mail: your password stays as it is.", Site: site}.MustMessage(to)
}

// Invite is an invitation to make an account.
func Invite(to, inviter, link string, until time.Time, site string) Message {
	return Letter{Subject: inviter + " invited you to Hearth Suite", Heading: inviter + " invited you to Hearth Suite",
		Lead:   "Create your account to join. The link works once, until " + until.UTC().Format("2 January 2006, 15:04") + " UTC.",
		Button: "Create your account", URL: link,
		Why: "You got this because " + inviter + " invited this address. If you did not expect it, ignore this mail.", Site: site}.MustMessage(to)
}

// SignupConfirm confirms the address of an account asked for on the
// sign-in page.
func SignupConfirm(to, username, link string, life time.Duration, site string) Message {
	return Letter{Subject: "Confirm your Hearth Suite account", Heading: "Confirm your address",
		Lead:   "To create the account " + username + ". The link works once, for " + Lifetime(life) + ".",
		Button: "Confirm and create", URL: link,
		Why: "Someone asked for a Hearth Suite account with this address. If it was not you, ignore this mail: no account is made.", Site: site}.MustMessage(to)
}

// SignupExists answers a sign-up for an address that has an account.
// guest: the account signs in with mailed codes.
func SignupExists(to string, guest bool, site string) Message {
	lead := "Sign in with it. If you forgot your password, choose Forgot password."
	if guest {
		lead = "Sign in with it: type this address and choose Email me a code."
	}
	return Letter{Subject: "You already have a Hearth Suite account", Heading: "You already have an account",
		Lead: lead, Button: "Sign in", URL: site,
		Why: "Someone asked to create an account with this address. If it was not you, ignore this mail.", Site: site}.MustMessage(to)
}

// SignupApproved tells a person an admin approved their account.
func SignupApproved(to, username, site string) Message {
	return Letter{Subject: "Your Hearth Suite account is ready", Heading: "Your account is ready",
		Lead: "An admin approved " + username + ". Sign in with the password you chose.", Button: "Sign in", URL: site,
		Why: "You asked for a Hearth Suite account with this address.", Site: site}.MustMessage(to)
}

// AddressChanged tells the old address that the account moved away
// from it. masked is the new address as the screens show it.
func AddressChanged(to, username, masked, site string) Message {
	return Letter{Subject: "Your Hearth Suite address was changed", Heading: "Your address was changed",
		Lead:   "The account " + username + " now uses " + masked + ". Mail from Hearth Suite no longer comes here.",
		Button: "Check your security", URL: site + "/settings/security",
		Why: "If you did not change it, sign in, change your password and set your address again, or ask your admin.", Site: site}.MustMessage(to)
}

// Notice mails one notification (a mention, a form's answer): its words
// as the heading, one button to open it, and where to stop such mails.
func Notice(to, subject, link, stop, site string) Message {
	return Letter{Subject: subject, Heading: subject, Button: "Open", URL: link, Why: stop, Site: site}.MustMessage(to)
}

// BackupFailed tells an admin a backup failed: what failed, and the
// backups page.
func BackupFailed(to, text, site string) Message {
	return Letter{Subject: "Hearth Suite backup failed", Heading: "A backup failed", Lead: text,
		Button: "Open Backups", URL: site + "/admin/backups", Why: "You got this as an admin of Hearth Suite.", Site: site}.MustMessage(to)
}

// MailAlarm tells an admin that the mail server is in trouble, or that
// the trouble is over: what, and where to look.
func MailAlarm(to, text, site string, over bool) Message {
	l := Letter{Subject: "Hearth Mail needs attention", Heading: "Mail needs attention", Lead: text,
		Button: "Open Mail flow", URL: site + "/admin/mailboxes?tab=flow", Why: "You got this as an admin of Hearth Suite.", Site: site}
	if over {
		l.Subject, l.Heading = "Hearth Mail works again", "Mail works again"
	}
	return l.MustMessage(to)
}

// TestMail is Administration, Mail server's test: through which server,
// as whom.
func TestMail(to, instance, host string, port int, from string) Message {
	return Letter{Subject: "Test mail from " + instance, Heading: "Mail works",
		Lead: "This test went through " + host + ", port " + strconv.Itoa(port) + ", as " + from + ".",
		Why:  "Sent from Administration, Mail server on " + instance + "."}.MustMessage(to)
}
