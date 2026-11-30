package httpapi_test

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"

	"hearth/internal/config"
)

// Signatures and the composer's font (internal/mailapp signatures.go):
// one per sending address of the person's own mailboxes, nobody else's;
// a server's own signature copied in once, never over one saved; raster
// pictures only, each person's own, let go once no signature uses them;
// the font and size only from the lists, and all of it in the boot.
// Against the throwaway JMAP server's test mailboxes, as TestMailAPI.
func TestMailSignatures(t *testing.T) {
	base, users := mailTestEnv(t)
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}}
	})
	e.user("sia", false, "user")
	e.user("tom", false, "user")
	c, other := e.client(), e.client()
	must(t, c.signin("sia", pw), 200)
	must(t, other.signin("tom", pw), 200)
	acct := int64(must(t, c.do("POST", "/api/v1/mail/accounts", map[string]string{"address": base, "username": users[0].login, "secret": users[0].password, "auth": "password"}), 201).body["account"].(map[string]any)["id"].(float64))
	list := func(cl *client) []any { return must(t, cl.do("GET", "/api/v1/mail/signatures", nil), 200).body["signatures"].([]any) }
	if n := len(list(c)); n != 0 {
		t.Fatalf("a new person has %d signatures", n)
	}

	// A picture: stored, served to its owner only, raster only.
	var buf bytes.Buffer
	_ = png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 2)))
	res, body := c.raw("POST", "/api/v1/mail/signature-pictures", bytes.NewReader(buf.Bytes()), map[string]string{"Content-Type": "image/png"})
	if res.StatusCode != 201 {
		t.Fatalf("picture: %d %s", res.StatusCode, body)
	}
	url := string(body[strings.Index(string(body), "/api/v1/mail/signature-pictures/"):])
	url = url[:strings.Index(url, `"`)]
	got, data := c.raw("GET", url, nil, nil)
	if got.StatusCode != 200 || got.Header.Get("Content-Type") != "image/png" || !bytes.Equal(data, buf.Bytes()) {
		t.Fatalf("picture back: %d %s", got.StatusCode, got.Header.Get("Content-Type"))
	}
	if r, _ := other.raw("GET", url, nil, nil); r.StatusCode != 404 {
		t.Fatalf("someone else's picture: %d", r.StatusCode)
	}
	if r, _ := c.raw("POST", "/api/v1/mail/signature-pictures", strings.NewReader("<svg onload=alert(1)>"), map[string]string{"Content-Type": "image/png"}); r.StatusCode != 415 {
		t.Fatalf("an SVG as a picture: %d", r.StatusCode)
	}

	// Saving: the address in lower case, the choices kept.
	html := fmt.Sprintf(`<p><b>Sia</b></p><p><img src="%s" width="4" height="2"></p>`, url)
	sig := must(t, c.do("PUT", "/api/v1/mail/signatures", map[string]any{"account": acct, "email": "Sia@Example.org", "html": html, "onNew": true, "onReply": false, "position": "below"}), 200).body["signature"].(map[string]any)
	if sig["email"] != "sia@example.org" || sig["html"] != html || sig["onReply"] != false || sig["position"] != "below" {
		t.Fatalf("saved: %v", sig)
	}
	// Someone else's mailbox, a bad place, an address that is none: refused.
	must(t, other.do("PUT", "/api/v1/mail/signatures", map[string]any{"account": acct, "email": "x@y.org", "html": "<p>x</p>", "onNew": true, "onReply": true, "position": "above"}), 404)
	must(t, c.do("PUT", "/api/v1/mail/signatures", map[string]any{"account": acct, "email": "x@y.org", "html": "", "onNew": true, "onReply": true, "position": "middle"}), 422)
	must(t, c.do("PUT", "/api/v1/mail/signatures", map[string]any{"account": acct, "email": "nobody", "html": "", "onNew": true, "onReply": true, "position": "above"}), 400)

	// A server's own signature: copied once, never over a saved one.
	adopt := func(email string) bool {
		return must(t, c.do("POST", "/api/v1/mail/signatures/adopt", map[string]any{"account": acct, "email": email, "html": "<p>From the server</p>"}), 200).body["adopted"].(bool)
	}
	if adopt("sia@example.org") || !adopt("alias@example.org") || adopt("alias@example.org") {
		t.Fatal("adopting: over a saved one, or twice")
	}
	if n := len(list(c)); n != 2 || len(list(other)) != 0 {
		t.Fatalf("lists: %d, and someone else's %d", n, len(list(other)))
	}

	// Pictures no signature uses go at the next save, once an hour old.
	if _, err := e.app.Pool.Exec(context.Background(), `UPDATE mail_signature_pictures SET created_at = now() - interval '2 hours'`); err != nil {
		t.Fatal(err)
	}
	must(t, c.do("PUT", "/api/v1/mail/signatures", map[string]any{"account": acct, "email": "alias@example.org", "html": "<p>A</p>", "onNew": true, "onReply": true, "position": "above"}), 200)
	if r, _ := c.raw("GET", url, nil, nil); r.StatusCode != 200 {
		t.Fatalf("a picture still used went: %d", r.StatusCode)
	}
	must(t, c.do("PUT", "/api/v1/mail/signatures", map[string]any{"account": acct, "email": "sia@example.org", "html": "", "onNew": true, "onReply": true, "position": "above"}), 200)
	if r, _ := c.raw("GET", url, nil, nil); r.StatusCode != 404 {
		t.Fatalf("an unused picture stayed: %d", r.StatusCode)
	}

	// The composer's font: from the lists only; in the boot with the signatures.
	must(t, c.do("PUT", "/api/v1/mail/compose-font", map[string]any{"font": "georgia", "size": 12}), 204)
	must(t, c.do("PUT", "/api/v1/mail/compose-font", map[string]any{"font": "papyrus", "size": 12}), 400)
	must(t, c.do("PUT", "/api/v1/mail/compose-font", map[string]any{"font": "sans", "size": 13}), 400)
	boot := must(t, c.do("GET", "/api/v1/mail/boot", nil), 200).body
	if boot["composeFont"] != "georgia" || boot["composeSize"] != float64(12) || len(boot["signatures"].([]any)) != 2 {
		t.Fatalf("boot: %v %v %v", boot["composeFont"], boot["composeSize"], boot["signatures"])
	}
	fresh := must(t, other.do("GET", "/api/v1/mail/boot", nil), 200).body
	if fresh["composeFont"] != "sans" || fresh["composeSize"] != float64(11) {
		t.Fatalf("defaults: %v %v", fresh["composeFont"], fresh["composeSize"])
	}
}
