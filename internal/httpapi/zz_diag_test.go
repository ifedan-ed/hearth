package httpapi_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/mailprov"
	"hearth/internal/testenv"
)

// DIAGNOSTIC (branch main-green-diag only): why a domain that published
// through a provider is sometimes still on the mail server after the
// wipe. The DNS flow of TestMailAdminDNS with a wait of varying length
// before going back to manual, each removal's refusal printed.
func TestDiagMailAdminDNSWipe(t *testing.T) {
	mailEnv := testenv.Mail(t, "MAIL_TEST_JMAP_URL", "MAIL_TEST_ADMIN_TOKEN")
	url, tok := mailEnv[0], mailEnv[1]
	e := newEnv(t, func(c *config.Config) {
		c.Mailboxes = config.Mailboxes{AllowPrivate: true, LinkThreshold: 10 << 20, OAuthClients: map[string]string{}, ProvisionURL: url, ProvisionToken: tok}
	})
	ctx := context.Background()
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	remote := mailprov.NewClient(url, tok, nil)
	dump := func(what string, method string, args map[string]any) {
		var raw json.RawMessage
		err := remote.Call(ctx, method, args, &raw)
		s := string(raw)
		if len(s) > 1500 {
			s = s[:1500]
		}
		t.Logf("    %s: %v %s", what, err, s)
	}
	for i, wait := range []time.Duration{0, 0, 50 * time.Millisecond, 200 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second, 0, 100 * time.Millisecond} {
		random := make([]byte, 20)
		_, _ = rand.Read(random)
		dom, token := "diag-"+hex.EncodeToString(random[:4])+".test", "tok-"+hex.EncodeToString(random[4:])
		made := must(t, admin.do("POST", "/api/v1/admin/mail/dns-providers", map[string]string{"kind": "Cloudflare", "name": "Diag " + hex.EncodeToString(random[:4]), "token": token}), 201)
		provID := made.body["id"].(string)
		d := must(t, admin.do("POST", "/api/v1/admin/mail/domains", map[string]string{"name": dom}), 201)
		domID := d.body["id"].(string)
		must(t, admin.do("PUT", "/api/v1/admin/mail/domains/"+domID+"/dns", map[string]string{"provider": provID}), 204)
		time.Sleep(wait)
		got := findBy(must(t, admin.do("GET", "/api/v1/admin/mail/domains", nil), 200).body["domains"], "id", domID)
		must(t, admin.do("PUT", "/api/v1/admin/mail/domains/"+domID+"/dns", map[string]string{"provider": ""}), 204)
		provGone := admin.do("DELETE", "/api/v1/admin/mail/dns-providers/"+provID, nil)
		// The wipe, step by step.
		var keys struct{ IDs []string }
		kerr := remote.Call(ctx, "x:DkimSignature/query", map[string]any{"filter": map[string]any{"domainId": domID}}, &keys)
		var kdel error
		if len(keys.IDs) > 0 {
			kdel = remote.Call(ctx, "x:DkimSignature/set", map[string]any{"destroy": keys.IDs}, nil)
		}
		ddel := remote.Call(ctx, "x:Domain/set", map[string]any{"destroy": []string{domID}}, nil)
		var left struct{ List []any }
		_ = remote.Call(ctx, "x:Domain/get", map[string]any{"ids": []string{domID}, "properties": []string{"name"}}, &left)
		t.Logf("%d wait %v: domain %s publish=%v; provider delete %d; keys %d (%v, destroy %v); domain destroy: %v; left %d",
			i, wait, domID, got["publish"], provGone.status, len(keys.IDs), kerr, kdel, ddel, len(left.List))
		if len(left.List) > 0 {
			dump("domain", "x:Domain/get", map[string]any{"ids": []string{domID}})
			dump("keys now", "x:DkimSignature/query", map[string]any{"filter": map[string]any{"domainId": domID}})
			dump("tasks", "x:Task/get", map[string]any{"ids": nil})
			// Again after a while: does it go by itself?
			for _, after := range []time.Duration{time.Second, 3 * time.Second, 8 * time.Second} {
				time.Sleep(after)
				var k2 struct{ IDs []string }
				_ = remote.Call(ctx, "x:DkimSignature/query", map[string]any{"filter": map[string]any{"domainId": domID}}, &k2)
				var kd error
				if len(k2.IDs) > 0 {
					kd = remote.Call(ctx, "x:DkimSignature/set", map[string]any{"destroy": k2.IDs}, nil)
				}
				err := remote.Call(ctx, "x:Domain/set", map[string]any{"destroy": []string{domID}}, nil)
				t.Logf("    after %v more: keys %d (destroy %v), domain destroy: %v", after, len(k2.IDs), kd, err)
				if err == nil {
					break
				}
			}
		}
	}
	t.Error(fmt.Sprint("diagnostic: the lines above are its result"))
}
