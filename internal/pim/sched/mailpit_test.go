package sched_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/mail"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/emersion/go-ical"

	hmail "hearth/internal/mail"
	"hearth/internal/pim"
)

// mailpitInbox reads what reached the mail catcher the test script
// started (scripts/test-scheduling.sh).
type mailpitInbox struct{ api string }

func mailpitSetup(t *testing.T) (*hmail.Mailer, mailpitInbox) {
	smtpAddr, api := os.Getenv("TEST_MAILPIT_SMTP"), os.Getenv("TEST_MAILPIT_API")
	if smtpAddr == "" || api == "" {
		t.Skip("TEST_MAILPIT_SMTP/API not set: run scripts/test-scheduling.sh (needs a real mailpit)")
	}
	h, p, _ := net.SplitHostPort(smtpAddr)
	port, _ := strconv.Atoi(p)
	req, _ := http.NewRequest(http.MethodDelete, api+"/api/v1/messages", nil)
	if res, err := http.DefaultClient.Do(req); err == nil {
		res.Body.Close()
	}
	return hmail.New(hmail.Config{Host: h, Port: port, TLS: hmail.TLSNone, From: "noreply@hearth.example.org", FromName: "Hearth"}), mailpitInbox{api}
}

// calendars returns, for each message to `to`, its subject and the
// text/calendar part parsed (with the method the part's type gives).
func (m mailpitInbox) calendars(t *testing.T, to string) []struct {
	subject, method string
	cal             *ical.Calendar
	attachment      bool
} {
	var list struct {
		Messages []struct {
			ID string
			To []struct{ Address string }
		}
	}
	res, err := http.Get(m.api + "/api/v1/messages?limit=50")
	if err != nil {
		t.Fatal(err)
	}
	json.NewDecoder(res.Body).Decode(&list)
	res.Body.Close()
	var out []struct {
		subject, method string
		cal             *ical.Calendar
		attachment      bool
	}
	for i := len(list.Messages) - 1; i >= 0; i-- {
		msgInfo := list.Messages[i]
		if len(msgInfo.To) == 0 || msgInfo.To[0].Address != to {
			continue
		}
		res, err := http.Get(m.api + "/api/v1/message/" + msgInfo.ID + "/raw")
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		msg, err := mail.ReadMessage(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		dec := new(mime.WordDecoder)
		subject, _ := dec.DecodeHeader(msg.Header.Get("Subject"))
		entry := struct {
			subject, method string
			cal             *ical.Calendar
			attachment      bool
		}{subject: subject}
		walk(t, msg.Header.Get("Content-Type"), msg.Body, func(ct string, params map[string]string, disp string, body []byte) {
			if ct == "text/calendar" {
				cal, err := pim.ParseICS(body)
				if err != nil {
					t.Fatalf("the text/calendar part does not parse: %v\n%s", err, body)
				}
				entry.method, entry.cal = params["method"], cal
			}
			if strings.HasPrefix(disp, "attachment") && ct == "application/ics" {
				entry.attachment = true
			}
		})
		out = append(out, entry)
	}
	return out
}

// walk visits every leaf part of a MIME body, decoded.
func walk(t *testing.T, ctype string, body io.Reader, visit func(ct string, params map[string]string, disp string, body []byte)) {
	ct, params, _ := mime.ParseMediaType(ctype)
	if strings.HasPrefix(ct, "multipart/") {
		r := multipart.NewReader(body, params["boundary"])
		for {
			p, err := r.NextRawPart()
			if err != nil {
				return
			}
			var b io.Reader = p
			if strings.EqualFold(p.Header.Get("Content-Transfer-Encoding"), "base64") {
				b = base64.NewDecoder(base64.StdEncoding, p)
			}
			if strings.HasPrefix(p.Header.Get("Content-Type"), "multipart/") {
				walk(t, p.Header.Get("Content-Type"), b, visit)
				continue
			}
			data, _ := io.ReadAll(b)
			pct, pparams, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
			visit(pct, pparams, p.Header.Get("Content-Disposition"), data)
		}
	}
}

// Invitations, an answer, a cancellation and a reminder through a real
// SMTP server, each read back and parsed as a mail client would.
func TestMailpitRound(t *testing.T) {
	mailer, inbox := mailpitSetup(t)
	e := newEnvWith(t, mailer)
	ada := e.user("ada")
	cal := e.personal(ada)
	inv := event("20261201T090000Z", "Planning", "carol@example.net")
	if err := e.put(ada, cal, "m.ics", inv); err != nil {
		t.Fatal(err)
	}
	if err := e.put(ada, cal, "m.ics", strings.Replace(inv, "DTSTART:20261201T090000Z", "DTSTART:20261201T100000Z", 1)); err != nil {
		t.Fatal(err)
	}
	if err := e.p.DeleteObject(e.ctx, ada, cal, "m.ics", pim.Put{Origin: "dav"}); err != nil {
		t.Fatal(err)
	}
	// An invitation from elsewhere, answered here: a REPLY by mail.
	theirs := strings.ReplaceAll(event("20261203T090000Z", "Their meeting", "ada@example.org"), "mailto:ada@example.org\nATTENDEE", "mailto:zoe@elsewhere.net\nATTENDEE")
	theirs = strings.Replace(theirs, "UID:meet-1", "UID:theirs-1", 1)
	if err := e.put(ada, cal, "t.ics", theirs); err != nil {
		t.Fatal(err)
	}
	if err := e.put(ada, cal, "t.ics", strings.Replace(theirs, "PARTSTAT=NEEDS-ACTION", "PARTSTAT=ACCEPTED", 1)); err != nil {
		t.Fatal(err)
	}
	if n := e.jobs.run(t, "pim.imip"); n != 4 {
		t.Fatalf("%d mails queued", n)
	}
	got := inbox.calendars(t, "carol@example.net")
	if len(got) != 3 {
		t.Fatalf("carol got %d mails", len(got))
	}
	for i, want := range []struct{ subject, method string }{{"Invitation: Planning", "REQUEST"}, {"Changed: Planning", "REQUEST"}, {"Cancelled: Planning", "CANCEL"}} {
		g := got[i]
		if g.subject != want.subject || g.method != want.method || g.cal == nil || g.cal.Props.Get("METHOD").Value != want.method || !g.attachment {
			t.Fatalf("mail %d: %+v", i, g)
		}
	}
	if seq := got[1].cal.Children[0].Props.Get("SEQUENCE"); seq == nil || seq.Value != "1" {
		t.Fatalf("update sequence %v", seq)
	}
	r := inbox.calendars(t, "zoe@elsewhere.net")
	if len(r) != 1 || r[0].method != "REPLY" {
		t.Fatalf("zoe got %+v", r)
	}
	a := r[0].cal.Children[0].Props.Get("ATTENDEE")
	if a == nil || a.Params.Get("PARTSTAT") != "ACCEPTED" || !strings.Contains(r[0].subject, "accepted") {
		t.Fatalf("reply %+v", r[0])
	}
}
