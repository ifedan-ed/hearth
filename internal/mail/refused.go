package mail

// A recipient the mail server refuses for good. Every mail Hearth sends
// goes through Mailer.Send or a person's own mailbox (internal/mailapp),
// and both give this error for it, so no kind of mail needs a rule of its
// own: the scheduler ends the job at once (jobs.IsPermanent asks
// Permanent), and who keeps a booking or an event tells its organiser.

import (
	"errors"
	"strconv"
)

// Refused is the mail server's lasting refusal of the recipient's address
// (550 5.1.1, no such user). Trying again gets the same answer.
type Refused struct{ Err error }

func (r Refused) Error() string { return r.Err.Error() }
func (r Refused) Unwrap() error { return r.Err }

// Permanent tells the scheduler not to try again.
func (Refused) Permanent() bool { return true }

// IsRefused says whether err is a recipient refused for good.
func IsRefused(err error) bool { return errors.As(err, new(Refused)) }

// Undelivered is what the organiser is told of a refused address.
func Undelivered(to string) string { return "The email to " + to + " could not be delivered" }

// lasting says whether an answer to a recipient (RCPT TO) is about the
// address and for good: 550 and up. A 4xx may pass later, and 500 to 535
// are about the session (a command, a missing sign-in), which someone can
// put right.
func lasting(code int) bool { return code >= 550 && code <= 599 }

// LastingReply is lasting for a whole reply ("550 5.1.1 No such user"),
// as a JMAP server passes it on.
func LastingReply(reply string) bool {
	if len(reply) < 3 {
		return false
	}
	code, err := strconv.Atoi(reply[:3])
	return err == nil && lasting(code)
}
