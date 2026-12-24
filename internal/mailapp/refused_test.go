package mailapp

import (
	"context"
	"errors"
	"testing"

	"hearth/internal/jmap"
	hmail "hearth/internal/mail"
)

// answering is a mail server that gives one answer to every request.
type answering struct {
	jmap.Conn
	body string
	err  error
}

func (a answering) Do(context.Context, []byte) ([]byte, error) { return []byte(a.body), a.err }

// Hearth Mail takes a submission whose only recipient it refused, and
// says so in the delivery status alone.
func TestRefusedRecipient(t *testing.T) {
	status := func(delivered, reply string) answering {
		return answering{body: `{"methodResponses":[["EmailSubmission/get",{"list":[{"id":"s1","deliveryStatus":{"sam@mail.test":{"delivered":"` +
			delivered + `","smtpReply":"` + reply + `","displayed":"unknown"}}}]},"d"]]}`}
	}
	for _, c := range []struct {
		conn    answering
		refused bool
	}{
		{status("no", "550 5.1.2 Mailbox does not exist."), true},
		{status("no", "451 4.4.3 Try again later."), false},
		{status("unknown", "250 2.1.5 Queued"), false},
		{answering{err: errors.New("away")}, false},
		{answering{body: `{"methodResponses":[["error",{"type":"serverFail"},"d"]]}`}, false},
	} {
		if err := refusedRecipient(context.Background(), c.conn, "a", "s1"); hmail.IsRefused(err) != c.refused || (err != nil) != c.refused {
			t.Errorf("%+v: %v", c.conn, err)
		}
	}
}
