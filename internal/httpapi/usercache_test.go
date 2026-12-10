package httpapi_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"hearth/internal/app"
)

// otherInstance is a second Hearth on the same database and Valkey (as
// two web containers behind one proxy), served on its own port of
// localhost, so the clients' cookies go to it too. Its accounts' cache is
// on and listening when it returns.
func otherInstance(t *testing.T, e *env) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	other, err := app.Open(ctx, e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	h, err := other.Handler(page)
	if err != nil {
		t.Fatal(err)
	}
	go other.Hub.Run(ctx)
	go other.Users.RunCache(ctx)
	srv := httptest.NewServer(h)
	t.Cleanup(func() {
		srv.Close()
		cancel()
		other.Close()
	})
	for !other.Users.Listening() {
		time.Sleep(10 * time.Millisecond)
	}
	u, _ := url.Parse(srv.URL)
	return "http://localhost:" + u.Port()
}

// getAt sends a GET as c to another instance and gives the status.
func (c *client) getAt(base, path string) int {
	c.e.t.Helper()
	req, _ := http.NewRequest("GET", base+path, nil)
	res, err := c.hc.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	res.Body.Close()
	return res.StatusCode
}

// An account changed through one instance is refused or narrowed on the
// very next request to another, whose answer for that account came from
// memory (internal/users, cache.go): disabled, deleted, signed out,
// signed out everywhere by a new password (these end sessions, which
// every instance reads from Valkey), admin rights given and taken away,
// also by a change made outside Hearth's code (an admin's own SQL; an
// admin's operation reads the account fresh). Nothing is waited for
// between the change and the request.
func TestAccountChangesReachEveryInstanceAtOnce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	b := otherInstance(t, e)
	e.user("root", true, "user")
	admin := e.client()
	must(t, admin.signin("root", pw), 200)
	signedIn := func(name string) (*client, int64) {
		t.Helper()
		u := e.user(name, false, "user")
		c := e.client()
		must(t, c.signin(name, pw), 200)
		// Kept in the other instance's memory: asked there twice.
		for range 2 {
			if st := c.getAt(b, "/api/v1/auth/me"); st != 200 {
				t.Fatalf("%s on the other instance: %d", name, st)
			}
		}
		return c, u.ID
	}
	patch := func(id int64, body map[string]any) {
		t.Helper()
		must(t, admin.do("PATCH", "/api/v1/admin/users/"+itoa(id), body), 200)
	}

	// Admin rights given, then taken away: the other instance follows
	// at once both ways, with no stale rights.
	ada, adaID := signedIn("ada")
	if st := ada.getAt(b, "/api/v1/admin/users"); st != 403 {
		t.Fatalf("not an admin yet: %d", st)
	}
	patch(adaID, map[string]any{"isAdmin": true})
	if st := ada.getAt(b, "/api/v1/admin/users"); st != 200 {
		t.Fatalf("made an admin, the other instance said %d", st)
	}
	patch(adaID, map[string]any{"isAdmin": false})
	if st := ada.getAt(b, "/api/v1/admin/users"); st != 403 {
		t.Fatalf("admin rights taken away, the other instance still let her in: %d", st)
	}

	// The same through SQL, which no code of Hearth's wrote: the trigger
	// tells every instance.
	if _, err := e.app.Pool.Exec(ctx, `UPDATE users SET is_admin = true WHERE id = $1`, adaID); err != nil {
		t.Fatal(err)
	}
	if st := ada.getAt(b, "/api/v1/admin/users"); st != 200 {
		t.Fatalf("made an admin in SQL, the other instance said %d", st)
	}
	if _, err := e.app.Pool.Exec(ctx, `UPDATE users SET is_admin = false WHERE id = $1`, adaID); err != nil {
		t.Fatal(err)
	}
	if st := ada.getAt(b, "/api/v1/admin/users"); st != 403 {
		t.Fatalf("admin rights taken away in SQL, the other instance still let her in: %d", st)
	}

	// Disabled.
	bob, bobID := signedIn("bob")
	patch(bobID, map[string]any{"disabled": true})
	if st := bob.getAt(b, "/api/v1/auth/me"); st != 401 {
		t.Fatalf("disabled, the other instance answered %d", st)
	}

	// Deleted.
	cat, catID := signedIn("cat")
	must(t, admin.do("DELETE", "/api/v1/admin/users/"+itoa(catID), nil), 204)
	if st := cat.getAt(b, "/api/v1/auth/me"); st != 401 {
		t.Fatalf("deleted, the other instance answered %d", st)
	}

	// Signed out on the first instance.
	dan, _ := signedIn("dan")
	must(t, dan.do("POST", "/api/v1/auth/signout", nil), 204)
	if st := dan.getAt(b, "/api/v1/auth/me"); st != 401 {
		t.Fatalf("signed out, the other instance answered %d", st)
	}

	// Signed out everywhere by a new password set by an admin.
	eve, eveID := signedIn("eve")
	r := admin.do("POST", "/api/v1/admin/users/"+itoa(eveID)+"/password", map[string]string{"password": "a whole new password 42"})
	if r.status/100 != 2 {
		t.Fatalf("new password: %d %s", r.status, r.raw)
	}
	if st := eve.getAt(b, "/api/v1/auth/me"); st != 401 {
		t.Fatalf("signed out everywhere, the other instance answered %d", st)
	}

	// A name changed is shown there too, as soon as the change is heard
	// (milliseconds; nothing about rights rests on it).
	fay, _ := signedIn("fay")
	e.setProfile("fay", "Fay Renamed", "")
	eventually(t, "the new name on the other instance", 2*time.Second, func() bool {
		req, _ := http.NewRequest("GET", b+"/api/v1/auth/me", nil)
		res, err := fay.hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return strings.Contains(string(raw), "Fay Renamed")
	})
}
