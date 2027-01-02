package imapjmap

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/emersion/go-smtp"

	"hearth/internal/jmap"
)

// A mailbox is signed out only by a refusal of its sign-in: a server that
// is busy, restarting or gone just then is asked again later.
func TestPassingRefusal(t *testing.T) {
	for reply, out := range map[string]bool{
		"NO [AUTHENTICATIONFAILED] Invalid credentials": true,
		"NO Login failed": true,
		"NO [UNAVAILABLE] Temporary authentication failure":       false,
		"NO [LIMIT] Too many connections":                         false,
		"NO [ALERT] Too many simultaneous connections. (Failure)": false,
		"": false, // the connection just ends
	} {
		c := openTest(t, scripted(t, nil, func(tag, cmd string) string {
			switch {
			case !strings.HasPrefix(cmd, "LOGIN"):
				return ""
			case reply == "":
				return "* BYE restarting\r\n!\r\n"
			}
			return tag + " " + reply + "\r\n"
		}), "", "", "ann@example.org", "pass")
		_, err := c.dialIMAP(t.Context(), nil)
		if err == nil || errors.Is(err, jmap.ErrUnauthorized) != out {
			t.Errorf("%q: %v", reply, err)
		}
	}
}

func TestPassingRefusalSMTP(t *testing.T) {
	var se *smtp.SMTPError
	if err := smtpSignInError(&smtp.SMTPError{Code: 535, Message: "no"}); !errors.Is(err, jmap.ErrUnauthorized) {
		t.Errorf("535: %v", err)
	}
	for _, e := range []error{&smtp.SMTPError{Code: 454, Message: "later"}, io.EOF} {
		// An SMTPError would be told as a refusal of the message.
		if err := smtpSignInError(e); err == nil || errors.Is(err, jmap.ErrUnauthorized) || errors.As(err, &se) {
			t.Errorf("%v: %v", e, err)
		}
	}
}
