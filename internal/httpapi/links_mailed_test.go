package httpapi_test

import (
	"encoding/base64"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/config"
)

// text is every mail the test server got so far, readable: soft breaks
// undone and base64 parts decoded.
func (s *testMailServer) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := strings.NewReplacer("=\r\n", "", "=3D", "=").Replace(strings.Join(s.msgs, "\n"))
	for _, part := range regexp.MustCompile(`(?s)base64\r\n\r\n(.*?)\r\n(?:--|$)`).FindAllStringSubmatch(all, -1) {
		raw, _ := base64.StdEncoding.DecodeString(strings.ReplaceAll(part[1], "\r\n", ""))
		all += string(raw)
	}
	return all
}

// TestLinkMailed: sending a link by mail mails that link's own address,
// so its password, hidden download, end and limit hold and deleting it
// ends it, and no second link is made. Before the fix the web made a
// share by mail beside it, open to anyone and left behind.
func TestLinkMailed(t *testing.T) {
	var box *testMailServer
	e := newEnv(t, func(c *config.Config) {
		var port int
		box, port = startTestMail(t)
		c.Mail = config.Mail{Host: "127.0.0.1", Port: port, TLS: "none", From: "hearth@hearth.test", FromName: "Hearth"}
	})
	e.user("dan", false, "user")
	eve := e.user("eve", false, "user")
	d, ev := e.client(), e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, ev.signin("eve", pw), 200)
	must(t, d.put("/secret.txt", "the text"), 200)
	l := must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/secret.txt", "type": "link", "password": "keep out",
		"hideDownload": true, "downloadLimit": 1, "expiresAt": time.Now().Add(48 * time.Hour).UTC().Format("2006-01-02")}), 201)
	token, mailIt := l.body["token"].(string), "/api/v1/shares/"+itoa(num(t, l.body, "id"))+"/mail"
	to := map[string]string{"to": "someone@clinic-hearth.org"}

	// Nobody else mails it: not a stranger, not somebody who sees the file.
	must(t, ev.do("POST", mailIt, to), 404)
	must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/secret.txt", "type": "user", "withId": eve.ID, "permissions": 17}), 201)
	must(t, ev.do("POST", mailIt, to), 403)
	must(t, d.do("POST", mailIt, map[string]string{"to": "no address"}), 422)
	if box.text() != "" {
		t.Fatalf("mailed all the same: %s", box.text())
	}

	must(t, d.do("POST", mailIt, to), 204)
	mail := box.text()
	got := regexp.MustCompile(`/s/([A-Za-z0-9]{15})`).FindStringSubmatch(mail)
	if got == nil || got[1] != token {
		t.Fatalf("the mail carries %v, the link is %s: %s", got, token, mail)
	}
	if strings.Contains(mail, "keep out") || !strings.Contains(mail, "It needs a password") {
		t.Fatalf("what the mail says of the password: %s", mail)
	}
	if r := must(t, d.do("GET", "/api/v1/shares?path=/secret.txt", nil), 200); len(list(r, "shares")) != 2 {
		t.Fatalf("a second link was made: %s", r.raw)
	}
	// The owner's link, not that of somebody the file is shared with.
	hers := must(t, ev.do("POST", "/api/v1/shares", map[string]any{"path": "/secret.txt", "type": "link"}), 201)
	must(t, d.do("POST", "/api/v1/shares/"+itoa(num(t, hers.body, "id"))+"/mail", to), 403)

	v := e.client()
	must(t, v.do("GET", "/api/v1/public/"+token, nil), 401)
	must(t, d.do("DELETE", strings.TrimSuffix(mailIt, "/mail"), nil), 204)
	must(t, v.do("GET", "/api/v1/public/"+token, nil), 404)
	must(t, d.do("POST", mailIt, to), 404)

	// A share by mail (the API's, the Copilot's) is as it was, and listed
	// with its address for its maker to end.
	m := must(t, d.do("POST", "/api/v1/shares", map[string]any{"path": "/secret.txt", "type": "email", "with": "someone@clinic-hearth.org", "permissions": 1}), 201)
	must(t, v.do("GET", "/api/v1/public/"+m.body["token"].(string), nil), 200)
	if r := must(t, d.do("GET", "/api/v1/shares?path=/secret.txt", nil), 200); !strings.Contains(string(r.raw), m.body["url"].(string)) {
		t.Fatalf("the share by mail is not listed: %s", r.raw)
	}
	must(t, d.do("DELETE", "/api/v1/shares/"+itoa(num(t, m.body, "id")), nil), 204)
	must(t, v.do("GET", "/api/v1/public/"+m.body["token"].(string), nil), 404)
}

// TestLinkLimitWithRanges: a download through a link with a limit is the
// whole file and counts, whatever part is asked for, on the link's page
// and over WebDAV; ten at once are one. HEAD and viewing count nothing.
// Before the fix a request with a Range got its part uncounted, so
// "bytes=0-" gave the whole file any number of times.
func TestLinkLimitWithRanges(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	d := e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, d.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Lim"}), 201)
	must(t, d.put("/Lim/a.txt", "abcdefgh"), 200)
	link := func(limit int) string {
		b := map[string]any{"path": "/Lim", "type": "link", "permissions": 1}
		if limit > 0 {
			b["downloadLimit"] = limit
		}
		return must(t, d.do("POST", "/api/v1/shares", b), 201).body["token"].(string)
	}
	doors := map[string]func(token string) string{
		"page":           func(tk string) string { return "/api/v1/public/" + tk + "/content?path=/a.txt&download=true" },
		"webdav by path": func(tk string) string { return "/public.php/dav/files/" + tk + "/a.txt" },
		"webdav by name": func(string) string { return "/public.php/webdav/a.txt" },
	}
	visitor := func(token string) *client {
		v := e.client()
		v.csrf, v.basic = "", []string{token, ""}
		return v
	}
	for name, at := range doors {
		for _, rng := range []string{"bytes=0-", "bytes=1-", "bytes=-7", "bytes=0-1,3-", "bytes=99-", ""} {
			tk := link(1)
			v := visitor(tk)
			h := map[string]string{"Range": rng}
			if res, _ := v.raw(http.MethodHead, at(tk), nil, h); res.StatusCode != 200 {
				t.Fatalf("%s, HEAD %q: %d", name, rng, res.StatusCode)
			}
			if res, b := v.raw("GET", at(tk), nil, h); res.StatusCode != 200 || string(b) != "abcdefgh" {
				t.Fatalf("%s, the one download, %q: %d %q", name, rng, res.StatusCode, b)
			}
			if res, b := v.raw("GET", at(tk), nil, h); res.StatusCode != 410 {
				t.Fatalf("%s, a second of one allowed, %q: %d %q", name, rng, res.StatusCode, b)
			}
		}
		tk := link(1)
		var wg sync.WaitGroup
		codes := make([]int, 10)
		for i := range codes {
			v := visitor(tk)
			wg.Go(func() {
				res, _ := v.raw("GET", at(tk), nil, map[string]string{"Range": "bytes=1-"})
				codes[i] = res.StatusCode
			})
		}
		wg.Wait()
		given := 0
		for _, c := range codes {
			if c == 200 {
				given++
			} else if c != 410 {
				t.Errorf("%s, ten at once: %v", name, codes)
			}
		}
		if given != 1 {
			t.Fatalf("%s, ten at once: %d given of one allowed (%v)", name, given, codes)
		}
	}

	// A folder's zip counts, its HEAD does not.
	tk := link(1)
	v, zip := visitor(tk), "/api/v1/public/"+tk+"/zip?path=/"
	if res, _ := v.raw(http.MethodHead, zip, nil, nil); res.StatusCode != 200 {
		t.Fatalf("the zip's HEAD: %d", res.StatusCode)
	}
	if res, _ := v.raw("GET", zip, nil, map[string]string{"Range": "bytes=1-"}); res.StatusCode != 200 {
		t.Fatalf("the zip: %d", res.StatusCode)
	}
	if res, _ := v.raw("GET", zip, nil, nil); res.StatusCode != 410 {
		t.Fatalf("a second zip: %d", res.StatusCode)
	}

	// Viewing in parts counts nothing, and a link without a limit gives parts.
	tk = link(1)
	for range 3 {
		if res, b := visitor(tk).raw("GET", "/api/v1/public/"+tk+"/content?path=/a.txt", nil, map[string]string{"Range": "bytes=1-2"}); res.StatusCode != 206 || string(b) != "bc" {
			t.Fatalf("viewing a part: %d %q", res.StatusCode, b)
		}
	}
	tk = link(0)
	for name, at := range doors {
		if res, b := visitor(tk).raw("GET", at(tk), nil, map[string]string{"Range": "bytes=1-2"}); res.StatusCode != 206 || string(b) != "bc" {
			t.Fatalf("%s, a part without a limit: %d %q", name, res.StatusCode, b)
		}
	}
}
