package httpapi_test

import (
	"context"
	"fmt"
	"io"
	"net/netip"
	"strings"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/config"
)

// TestProfileReinstallNeverLocksOut is 2026-12-07's loop on a phone:
// each new contacts-and-calendars profile is a new Mail app password,
// the one it replaces is revoked, and the phone's accounts go on sending
// the revoked one for a while, on every protocol, until the new profile
// is in. The revoked password is counted and held back as any wrong one
// (its own count: tries per secret); the new password signs in at
// once all the same, from the same phone, during that wait, however
// often the profile is made again. The held-back rows name the phone's
// address, not the mail server's.
func TestProfileReinstallNeverLocksOut(t *testing.T) {
	e, srv := channelEnv(t)
	ada := e.user("ada", false, "user")
	e.setNative(ada.ID, "ada@corp.example")
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	const phone = "2001:db8:15:5a32::4"

	current, _, currentID := newAppPassword(t, a, "Contacts and calendars (iPhone)", "mail")
	if status, _, _ := mailAuth(t, srv, "ada@corp.example", current, "activesync", phone); status != 200 {
		t.Fatalf("the first profile: %d", status)
	}
	for install := 1; install <= 5; install++ {
		next, _, nextID := newAppPassword(t, a, "Contacts and calendars (iPhone)", "mail")
		must(t, a.do("DELETE", fmt.Sprintf("/api/v1/me/app-passwords/%d", currentID), nil), 204)
		// The phone's accounts keep sending the revoked one: two free
		// tries, then it waits.
		held := false
		for i, protocol := range []string{"activesync", "imap", "smtp", "activesync", "imap", "smtp", "activesync"} {
			status, body, _ := mailAuth(t, srv, "ada@corp.example", current, protocol, phone)
			switch status {
			case 401:
			case 429:
				held = held || body["error"] == "locked"
			default:
				t.Fatalf("install %d, revoked try %d: %d", install, i, status)
			}
		}
		if !held {
			t.Fatalf("install %d: the revoked password was never held back", install)
		}
		// The new profile's password, from the same phone, during that
		// wait: in at once, on every protocol.
		for _, protocol := range []string{"activesync", "imap", "smtp"} {
			if status, _, _ := mailAuth(t, srv, "ada@corp.example", next, protocol, phone); status != 200 {
				t.Fatalf("install %d: the new password over %s during the old one's wait: %d", install, protocol, status)
			}
		}
		current, currentID = next, nextID
	}
	// Each held-back row names the phone, as Hearth Mail saw it.
	if n := e.dbCount(`SELECT count(*) FROM audit_log WHERE action = $1 AND ip <> $2`, audit.SigninThrottled, phone); n != 0 {
		t.Fatalf("%d signin.throttled rows without the phone's address", n)
	}
	if n := e.dbCount(`SELECT count(*) FROM audit_log WHERE action = $1 AND ip = $2`, audit.SigninThrottled, phone); n == 0 {
		t.Fatal("no signin.throttled row for the revoked passwords")
	}
}

// TestAdminClearsSigninWaits: Administration, People, "Clear sign-in
// waits". A person shut out by wrong passwords is let in again at once,
// the act is audited with the admin's name, and nobody else may do it.
func TestAdminClearsSigninWaits(t *testing.T) {
	e := newEnv(t)
	e.user("root", true, "user")
	bea := e.user("bea", false, "user")
	adm := e.client()
	must(t, adm.signin("root", pw), 200)

	// A stranger's wrong passwords put the account into a wait: the right
	// one is refused meanwhile.
	b := e.client()
	for i := 0; i < 3; i++ {
		b.signin("bea", "not-her-password")
	}
	must(t, b.signin("bea", pw), 429)

	// Signed out, nobody can lift it; an admin can.
	must(t, e.client().do("POST", fmt.Sprintf("/api/v1/admin/users/%d/clear-signin-waits", bea.ID), nil), 401)
	must(t, adm.do("POST", fmt.Sprintf("/api/v1/admin/users/%d/clear-signin-waits", bea.ID), nil), 204)
	must(t, b.signin("bea", pw), 200)
	if n := e.dbCount(`SELECT count(*) FROM audit_log WHERE action = $1 AND actor_name = 'root' AND target_id = $2 AND (details->>'cleared')::int >= 1`,
		audit.UserSigninWaitsCleared, fmt.Sprint(bea.ID)); n != 1 {
		t.Fatalf("%d audit rows for the clear; want 1", n)
	}
	// A member who is no admin is refused.
	must(t, b.do("POST", fmt.Sprintf("/api/v1/admin/users/%d/clear-signin-waits", bea.ID), nil), 403)
	// Nobody: 404.
	must(t, adm.do("POST", "/api/v1/admin/users/999999/clear-signin-waits", nil), 404)
}

// TestDavProfileLinkDecidesTheAccount: the phone's Safari may be signed
// in to another account than the app that made the link (2026-12-07:
// the app as one member, Safari as another). The download is the
// link's account's profile, whatever session the browser brings.
func TestDavProfileLinkDecidesTheAccount(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	e.user("eve", false, "user")
	dan := e.client()
	must(t, dan.signin("dan", pw), 200)
	r := must(t, dan.do("POST", "/api/v1/me/dav-profile", map[string]string{"device": "iPhone"}), 201)
	link := r.body["url"].(string)

	// Safari, signed in as eve, opens dan's link.
	safari := e.client()
	must(t, safari.signin("eve", pw), 200)
	res, err := safari.hc.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	body := string(raw)
	if res.StatusCode != 200 || !strings.Contains(body, "/remote.php/dav/principals/users/dan/") || strings.Contains(body, "/principals/users/eve/") {
		t.Fatalf("eve's browser got another account's profile than the link's: %d", res.StatusCode)
	}
	if u := between(body, "<key>CalDAVUsername</key>", "</string>"); !strings.HasSuffix(u, "dan") {
		t.Fatalf("the profile signs in as %q, want dan", u)
	}
}

// TestMailboxGoneIsNoLockout: a mailbox moved to another owner while the
// old owner's phone still signs in to it with the profile's password
// (2026-12-07, a mailbox moved to another account). That mailbox is
// refused as a wrong password, every time and without a wait; the same
// password still opens the person's own mailbox; their security history
// says it once a day. A Files and DAV password sent to mail is refused
// the same way: a stored secret is no guess.
func TestMailboxGoneIsNoLockout(t *testing.T) {
	e, srv := channelEnv(t)
	ada := e.user("ada", false, "user")
	bob := e.user("bob", false, "user")
	e.setNative(ada.ID, "ada@corp.example")
	e.setNative(bob.ID, "bob@corp.example")
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	secret, _, secretID := newAppPassword(t, a, "Contacts and calendars (iPhone)", "mail")
	files, _, _ := newAppPassword(t, a, "Laptop", "")
	const phone = "198.51.100.44"
	app := e.appClient()
	must(t, app.signin("ada", pw), 200)
	state := func() map[string]any {
		return must(t, app.do("GET", "/api/v1/native/dav-accounts/"+itoa(secretID), nil), 200).body
	}
	if st := state(); st["lastRefusal"] != nil {
		t.Fatalf("a refusal before any: %v", st["lastRefusal"])
	}
	for i := range 20 {
		if status, _, _ := mailAuth(t, srv, "bob@corp.example", secret, "activesync", phone); status != 401 {
			t.Fatalf("try %d at a mailbox that is not hers: %d, want 401 every time", i, status)
		}
		if status, _, _ := mailAuth(t, srv, "ada@corp.example", files, "imap", phone); status != 401 {
			t.Fatalf("try %d with a Files password at mail: %d, want 401 every time", i, status)
		}
	}
	if status, _, _ := mailAuth(t, srv, "ada@corp.example", secret, "activesync", phone); status != 200 {
		t.Fatalf("her own mailbox beside it: %d", status)
	}
	// The app's Contacts and Calendar screen can say why.
	if r, _ := state()["lastRefusal"].(map[string]any); r == nil || r["reason"] != "not_here" || r["at"] == nil {
		t.Fatalf("lastRefusal: %v", state()["lastRefusal"])
	}
	if n := e.dbCount(`SELECT count(*) FROM audit_log WHERE action = $1 AND actor_id = $2`, audit.SigninNotHere, ada.ID); n != 2 {
		t.Fatalf("%d signin.app_password_not_here rows; want one per password and login", n)
	}
	if n := e.dbCount(`SELECT count(*) FROM audit_log WHERE action = $1`, audit.SigninThrottled); n != 0 {
		t.Fatalf("%d held-back rows: a stored password was counted", n)
	}
}

// TestDavProfileReinstallKeepsPayloads: two downloads of a person's
// profile (two app passwords) carry the same payload identifiers and
// UUIDs, so installing the second updates the phone's accounts in place.
func TestDavProfileReinstallKeepsPayloads(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	payloads := func() (ids []string, secret string) {
		r := must(t, c.do("POST", "/api/v1/me/dav-profile", map[string]string{"device": "iPhone"}), 201)
		res, body := profileGet(t, r.body["url"].(string))
		if res.StatusCode != 200 {
			t.Fatalf("download: %d", res.StatusCode)
		}
		for _, key := range []string{"<key>PayloadUUID</key>", "<key>PayloadIdentifier</key>"} {
			rest := body
			for {
				_, after, ok := strings.Cut(rest, key)
				if !ok {
					break
				}
				ids = append(ids, between(key+after, key, "</string>"))
				rest = after
			}
		}
		return ids, between(body, "<key>CalDAVPassword</key>", "</string>")
	}
	first, one := payloads()
	second, two := payloads()
	if one == two {
		t.Fatal("two downloads share a password")
	}
	if len(first) < 6 || strings.Join(first, " ") != strings.Join(second, " ") {
		t.Fatalf("payloads differ between downloads:\n%v\n%v", first, second)
	}
}

// TestBridgeNamesThePhone: Hearth Mail's ActiveSync bridge calls DAV for
// a phone from its own address and names the phone in X-Forwarded-For.
// From a trusted proxy (TRUSTED_PROXIES lists the mail-channel network)
// the phone is what the password's last use shows, and what a wrong
// password is held back and audited against; from anywhere else the
// header is ignored.
func TestBridgeNamesThePhone(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")} })
	e.user("ada", false, "user")
	a := e.client()
	must(t, a.signin("ada", pw), 200)
	secret, _, id := newAppPassword(t, a, "Laptop", "")
	const phone = "2001:db8:15:5a32::4"
	via := map[string]string{"Depth": "0", "X-Forwarded-For": phone}
	if code, _ := davCall(t, "PROPFIND", e.base+"/remote.php/dav/", "ada", secret, davPropfind, via); code != 207 {
		t.Fatalf("the bridge's call: %d", code)
	}
	var ip string
	if err := e.app.Pool.QueryRow(context.Background(), `SELECT last_used_ip FROM app_passwords WHERE id = $1`, id).Scan(&ip); err != nil {
		t.Fatal(err)
	}
	if ip != phone {
		t.Fatalf("last used from %q, want the phone %s", ip, phone)
	}
	// A revoked password the phone still sends: held back, and the row
	// names the phone.
	for range 4 {
		davCall(t, "PROPFIND", e.base+"/remote.php/dav/", "ada", "revoked-aaaa-bbbb-cccc-dddd", davPropfind, via)
	}
	if n := e.dbCount(`SELECT count(*) FROM audit_log WHERE action = $1 AND ip = $2`, audit.SigninThrottled, phone); n != 1 {
		t.Fatalf("%d held-back rows naming the phone; want 1", n)
	}
}
