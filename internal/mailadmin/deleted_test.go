package mailadmin

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/mailprov"
	"hearth/internal/testenv"
)

// All of a mailbox's deleted mail is asked back, more than the server names
// in one answer, whether what was asked for stays on its list meanwhile or
// leaves it at once.
func TestPutBackWholeMailbox(t *testing.T) {
	pool := testenv.Postgres(t)
	const inAll, named = 1234, 500
	for name, leaves := range map[string]bool{"stays listed": false, "leaves at once": true} {
		t.Run(name, func(t *testing.T) {
			var list []string
			for i := range inAll {
				list = append(list, "m"+strconv.Itoa(i))
			}
			asked := map[string]int{}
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
					method, args := c[0].(string), c[1].(map[string]any)
					var answer any = map[string]any{}
					switch method {
					case "x:Account/get":
						answer = map[string]any{"list": []any{map[string]any{"id": "a1", "@type": "User", "emailAddress": "ann@old.test"}}}
					case "x:ArchivedItem/query":
						at, _ := args["position"].(float64)
						from := min(int(at), len(list))
						answer = map[string]any{"ids": list[from:min(from+named, len(list))]}
					case "x:ArchivedItem/set":
						for m := range args["update"].(map[string]any) {
							asked[m]++
						}
						if leaves {
							list = slices.DeleteFunc(list, func(m string) bool { return asked[m] > 0 })
						}
					}
					out = append(out, []any{method, answer, c[2]})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"methodResponses": out})
			}))
			defer srv.Close()
			s := New(Deps{Pool: pool, Log: slog.Default(), Client: mailprov.NewClient(srv.URL, "key", srv.Client())})
			n, err := s.PutBack(context.Background(), audit.Actor{}, "a1", nil)
			if err != nil || n != inAll || len(asked) != inAll {
				t.Fatalf("asked for %d, %d of them different, of %d: %v", n, len(asked), inAll, err)
			}
		})
	}
}
