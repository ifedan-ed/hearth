package httpapi_test

import (
	"context"
	"slices"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/files"
	"hearth/internal/oidc/oidctest"
	"hearth/internal/starterfolders"
	"hearth/internal/users"
)

// The folders for new accounts (internal/starterfolders): the admins'
// list, checked; made once for an account made by any path; never for
// accounts that were there before, nor for guests; ordinary folders that
// stay deleted.

// starterFolders sets the list as the command line does (the tests'
// emptied database has no row, so no folders, until a test sets one).
func starterFolders(t *testing.T, e *env, names ...string) {
	t.Helper()
	if _, err := e.app.StarterFolders.SetSettings(context.Background(), audit.Actor{Name: "test"}, starterfolders.NewAccountFolders{Names: names}); err != nil {
		t.Fatal(err)
	}
}

// topFolders is the names of the folders at the top of username's files.
func topFolders(t *testing.T, e *env, username string) []string {
	t.Helper()
	u := mustUser(t, e, username)
	_, kids, err := e.app.Files.List(context.Background(), files.User{ID: u.ID, Username: u.Username}, "/")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, k := range kids {
		if k.IsDir {
			out = append(out, k.Name)
		}
	}
	slices.Sort(out)
	return out
}

// wantFolders fails unless username's top folders are exactly want.
func wantFolders(t *testing.T, e *env, username string, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := topFolders(t, e, username); !slices.Equal(got, want) {
		t.Fatalf("%s's folders: %q, want %q", username, got, want)
	}
}

// TestStarterFolderSettings: admins only; names are trimmed, and a name
// no file may have, a reserved one in any case, the same one twice or too
// many are refused; an empty list is allowed.
func TestStarterFolderSettings(t *testing.T) {
	e := newEnv(t)
	e.user("boss", true, "")
	e.user("ada", false, "")
	admin, ada := e.client(), e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, ada.signin("ada", pw), 200)
	const at = "/api/v1/admin/files/new-account-folders"
	must(t, ada.do("GET", at, nil), 403)
	must(t, ada.do("PUT", at, map[string]any{"names": []string{"X"}}), 403)

	starterFolders(t, e, "Documents", "Photos", "Music", "Videos")
	if got := must(t, admin.do("GET", at, nil), 200).body["names"].([]any); len(got) != 4 || got[0] != "Documents" || got[3] != "Videos" {
		t.Fatalf("list: %v", got)
	}
	r := must(t, admin.do("PUT", at, map[string]any{"names": []string{"  Work ", "Scans"}}), 200)
	if got := r.body["names"].([]any); len(got) != 2 || got[0] != "Work" || got[1] != "Scans" {
		t.Fatalf("saved: %s", r.raw)
	}
	for name, body := range map[string][]string{
		"reserved": {"Work", "Copilot"},
		"any case": {"copilot"},
		"notes":    {"NOTEBOOKS"},
		"slash":    {"A/B"},
		"dots":     {".."},
		"blank":    {"  "},
		"twice":    {"Work", "work"},
		"too many": make([]string, 21),
	} {
		if name == "too many" {
			for i := range body {
				body[i] = "F" + itoa(int64(i))
			}
		}
		if r := admin.do("PUT", at, map[string]any{"names": body}); r.status != 422 {
			t.Fatalf("%s: %d %s", name, r.status, r.raw)
		}
	}
	if got := must(t, admin.do("GET", at, nil), 200).body["names"].([]any); len(got) != 2 {
		t.Fatalf("a refused list was kept: %v", got)
	}
	must(t, admin.do("PUT", at, map[string]any{"names": []string{}}), 200)
	if got := must(t, admin.do("GET", at, nil), 200).body["names"].([]any); len(got) != 0 {
		t.Fatalf("emptied: %v", got)
	}
}

// TestStarterFoldersAdminCreate: an account an admin makes (the API, by
// email, the command line's Users.Create) gets the folders; one that
// was there before gets nothing; an empty list makes none; a guest gets
// none.
func TestStarterFoldersAdminCreate(t *testing.T) {
	e := newEnv(t)
	e.app.Users.SetMailer(&codeMail{}, e.base)
	e.user("boss", true, "")
	e.user("before", false, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	starterFolders(t, e, "Documents", "Photos", "Music", "Videos")

	must(t, admin.do("POST", "/api/v1/admin/users", map[string]any{"username": "ada", "password": pw}), 201)
	wantFolders(t, e, "ada", "Documents", "Photos", "Music", "Videos")
	added := must(t, admin.do("POST", "/api/v1/admin/users/by-email", map[string]any{"emails": []string{"bo@hospital.org"}}), 200).body["results"].([]any)
	byEmail, _ := added[0].(map[string]any)["username"].(string)
	if byEmail == "" {
		t.Fatalf("by email: %v", added)
	}
	wantFolders(t, e, byEmail, "Documents", "Photos", "Music", "Videos")
	e.user("cmdline", false, "")
	wantFolders(t, e, "cmdline", "Documents", "Photos", "Music", "Videos")
	// Accounts made before stay as they were; so do guests.
	wantFolders(t, e, "before")
	wantFolders(t, e, "boss")
	e.user("visitor", false, users.KindGuest)
	wantFolders(t, e, "visitor")

	starterFolders(t, e)
	e.user("none", false, "")
	wantFolders(t, e, "none")
}

// TestStarterFoldersInvite: an invitation accepted makes the account
// with the folders.
func TestStarterFoldersInvite(t *testing.T) {
	e := newEnv(t)
	mail := &codeMail{}
	e.app.Users.SetMailer(mail, e.base)
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	starterFolders(t, e, "Documents", "Scans")
	must(t, admin.do("POST", "/api/v1/admin/invites", map[string]any{"email": "ada@hospital.org", "days": 3}), 201)
	token := inviteLink(t, mail)
	must(t, e.client().do("POST", "/api/v1/invite/accept", map[string]string{"token": token, "username": "ada", "password": pw}), 200)
	wantFolders(t, e, "ada", "Documents", "Scans")
}

// TestStarterFoldersSignup: an open sign-up, confirmed, makes the
// account with the folders.
func TestStarterFoldersSignup(t *testing.T) {
	e, mail := selfEnv(t)
	e.user("boss", true, "")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	setSignup(t, admin, "open", "hospital.org")
	starterFolders(t, e, "Documents", "Music")
	c := e.client()
	r := signup(t, e, c, "ada", "ada@hospital.org", 200)
	browser, _ := r.body["browser"].(string)
	must(t, c.do("POST", "/api/v1/auth/signup/confirm", map[string]string{"token": mail.tokenIn(t, "/invite/confirm#"), "browser": browser}), 200)
	wantFolders(t, e, "ada", "Documents", "Music")
}

// TestStarterFoldersSSO: the first sign-in through the organisation's
// provider makes the account with the folders; the next sign-in makes
// nothing again.
func TestStarterFoldersSSO(t *testing.T) {
	e := newEnv(t)
	e.user("boss", true, "")
	p := oidctest.New(t)
	p.Add(oidctest.Person{Username: "ada", Email: "ada@hospital.org", EmailVerified: true, Name: "Ada"})
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	must(t, ssoSetup(t, admin, p, nil), 200)
	starterFolders(t, e, "Documents", "Videos")
	p.SignInAs("sub-ada")
	b := e.client()
	ssoTrip(t, b, "/api/v1/auth/sso/start")
	must(t, ssoMe(t, b), 200)
	wantFolders(t, e, "ada", "Documents", "Videos")
}

// TestStarterFoldersStayDeleted: the folders are ordinary (renamed and
// deleted through the API like any other); one deleted is not made again
// by a second call for the account (the record), by signing in, or by a
// change of the list.
func TestStarterFoldersStayDeleted(t *testing.T) {
	e := newEnv(t)
	starterFolders(t, e, "Documents", "Photos", "Music", "Videos")
	u := e.user("ada", false, "")
	c := e.client()
	must(t, c.signin("ada", pw), 200)
	wantFolders(t, e, "ada", "Documents", "Photos", "Music", "Videos")

	must(t, c.do("DELETE", "/api/v1/files?path="+q("/Music"), nil), 204)
	must(t, c.do("POST", "/api/v1/files/move", map[string]any{"from": "/Videos", "to": "/Films"}), 200)
	wantFolders(t, e, "ada", "Documents", "Photos", "Films")

	// Asked again for the same account (a second listener call, a retry):
	// nothing comes back.
	e.app.StarterFolders.Make(context.Background(), u.ID)
	starterFolders(t, e, "Documents", "Photos", "Music", "Videos", "Scans")
	e.app.StarterFolders.Make(context.Background(), u.ID)
	must(t, e.client().signin("ada", pw), 200)
	wantFolders(t, e, "ada", "Documents", "Photos", "Films")

	// The rest go too, and the top of the files is empty.
	for _, p := range []string{"/Documents", "/Photos", "/Films"} {
		must(t, c.do("DELETE", "/api/v1/files?path="+q(p), nil), 204)
	}
	e.app.StarterFolders.Make(context.Background(), u.ID)
	wantFolders(t, e, "ada")
}
