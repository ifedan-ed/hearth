package mailadmin

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/mailprov"
	"hearth/internal/testenv"
)

// A domain the mail server keeps (an alias still names it) keeps its
// signing keys: Hearth Mail removes them itself with the domain. A server
// that does not has them removed first.
func TestDomainKeptKeepsItsKeys(t *testing.T) {
	pool := testenv.Postgres(t)
	for name, hearthMail := range map[string]bool{"Hearth Mail": true, "another server": false} {
		t.Run(name, func(t *testing.T) {
			domain := map[string]any{"id": "d1", "name": "old.test", "dnsZoneFile": "", "dnsManagement": map[string]any{"@type": "Manual"}}
			if hearthMail {
				domain["publishedRecords"] = map[string]any{}
			}
			answers := map[string]any{
				"x:Domain/get":          map[string]any{"list": []any{domain}},
				"x:Account/get":         map[string]any{"list": []any{map[string]any{"domainId": "d2"}}},
				"x:Account/query":       map[string]any{"ids": []string{}},
				"x:MailingList/get":     map[string]any{"list": []any{}},
				"x:DkimSignature/query": map[string]any{"ids": []string{"k1"}},
				"x:DkimSignature/set":   map[string]any{"destroyed": []string{"k1"}},
				"x:Domain/set":          map[string]any{"notDestroyed": map[string]any{"d1": map[string]any{"type": "objectIsLinked"}}},
			}
			var called []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/jmap/session" {
					_ = json.NewEncoder(w).Encode(map[string]any{"primaryAccounts": map[string]string{"urn:hearth-mail:jmap": "admin"}, "capabilities": map[string]any{
						"urn:ietf:params:jmap:core": map[string]any{"maxObjectsInGet": 500, "maxObjectsInSet": 500}, "urn:hearth-mail:jmap": map[string]any{}}})
					return
				}
				var req struct{ MethodCalls [][]any }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
				}
				out := []any{}
				for _, c := range req.MethodCalls {
					method, _ := c[0].(string)
					called = append(called, method)
					out = append(out, []any{method, answers[method], c[2]})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"methodResponses": out})
			}))
			defer srv.Close()
			s := New(Deps{Pool: pool, Log: slog.Default(), Client: mailprov.NewClient(srv.URL, "key", srv.Client())})
			ctx := context.Background()
			recs, err := s.DomainRecords(ctx, "d1")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.RemoveDomain(ctx, audit.Actor{}, "d1", recs.Confirm); !errors.Is(err, errInUse) {
				t.Fatalf("removal: %v", err)
			}
			if got := slices.Contains(called, "x:DkimSignature/set"); got == hearthMail {
				t.Errorf("keys removed by Hearth: %v", got)
			}
		})
	}
}
