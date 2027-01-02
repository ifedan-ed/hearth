package passwords

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/auth/tries"
	"hearth/internal/fault"
	"hearth/internal/secretbox"
	"hearth/internal/testenv"
	"hearth/internal/vaultwarden"
)

// These tests run against a real, throwaway Vaultwarden
// (scripts/test.sh starts one: TEST_VAULTWARDEN_URL and
// TEST_VAULTWARDEN_ADMIN_TOKEN). The keys they hand it are random but
// well formed: Vaultwarden stores them as the browser would send them and
// never opens them, so whether they decrypt is the browser tests' and
// scripts/test-passwords.sh's business, not this one's.

// fakeTwoFactor stands in for Hearth's sign-in: the people listed have a
// second factor set up.
type fakeTwoFactor map[int64]bool

func (f fakeTwoFactor) HasSecondFactor(_ context.Context, id int64) (bool, error) { return f[id], nil }

type fixture struct {
	t *testing.T
	s *Service
	// twoFactor: whose Hearth accounts have a second factor.
	twoFactor fakeTwoFactor
	pool      *pgxpool.Pool
	box       *secretbox.Box
	vw        *vaultwarden.Client
	kv        valkey.Client
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	url, token := os.Getenv("TEST_VAULTWARDEN_URL"), os.Getenv("TEST_VAULTWARDEN_ADMIN_TOKEN")
	if url == "" {
		t.Skip("TEST_VAULTWARDEN_URL not set; run scripts/test.sh")
	}
	pool := testenv.Postgres(t)
	kvc := testenv.Valkey(t)
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, _ := secretbox.New(key)
	vw := vaultwarden.New(url, token)
	tf := fakeTwoFactor{}
	s := New(Deps{Pool: pool, KV: kvc, Box: box, VW: vw, EmailDomain: "vault.hearth.test", PublicURL: "https://vault.hearth.test",
		Tries: tries.New(kvc, 30, time.Minute), TwoFactor: tf, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	return &fixture{t: t, s: s, twoFactor: tf, pool: pool, box: box, vw: vw, kv: kvc}
}

var testIP = netip.MustParseAddr("192.0.2.7")

var nameSeq = time.Now().UnixNano() % 1_000_000

// person makes a Hearth account row with a name no earlier run used
// (Vaultwarden outlives the database between tests).
func (f *fixture) person(prefix string) Person {
	f.t.Helper()
	nameSeq++
	name := fmt.Sprintf("%s%d", prefix, nameSeq)
	var id int64
	err := f.pool.QueryRow(context.Background(), `INSERT INTO users (username, password_hash, webauthn_handle) VALUES ($1, 'x', $2) RETURNING id`,
		name, randBytes(32)).Scan(&id)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = f.s.Remove(context.Background(), id) })
	return Person{ID: id, Username: name}
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// cipher is a well-formed type 2 cipher string of random bytes.
func cipher(n int) string {
	return "2." + b64(randBytes(16)) + "|" + b64(randBytes(n)) + "|" + b64(randBytes(32))
}

func newVault(signin bool) (NewVault, []byte) {
	mem, par := 64, 4
	userKey := randBytes(UserKeyLen)
	n := NewVault{AuthHash: b64(randBytes(32)), WrappedUserKey: cipher(80), PublicKey: b64(randBytes(294)),
		WrappedPrivateKey: cipher(1232), KDF: vaultwarden.KDF{Type: 1, Iterations: 3, Memory: &mem, Parallelism: &par}, UnlockWithSignin: signin}
	if signin {
		n.UserKey = userKey
	}
	return n, userKey
}

func (f *fixture) create(p Person, signin bool) (NewVault, []byte) {
	f.t.Helper()
	n, key := newVault(signin)
	if _, err := f.s.Create(context.Background(), p, testIP, n); err != nil {
		f.t.Fatal(err)
	}
	return n, key
}

func (f *fixture) pass(p Person, method, path string, body any) *vaultwarden.Response {
	f.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	res, err := f.s.Pass(context.Background(), p, Call{Method: method, Path: path, Body: rd, IP: testIP})
	if err != nil {
		f.t.Fatalf("%s %s: %v", method, path, err)
	}
	return res
}

func TestCreateSealsAndOpens(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.person("ada")
	st, err := f.s.State(ctx, p)
	if err != nil || st.HasVault || st.Email != p.Username+"@vault.hearth.test" {
		t.Fatalf("before: %+v %v", st, err)
	}
	n, key := f.create(p, true)
	st, err = f.s.State(ctx, p)
	if err != nil || !st.HasVault || !st.SigninKeyKept || st.Settings.AutoLockMinutes != 15 || st.Settings.ClipboardSeconds != 30 || st.PublicURL == "" {
		t.Fatalf("after: %+v %v", st, err)
	}
	if _, err := f.s.Create(ctx, p, testIP, n); !errors.Is(err, ErrHasVault) {
		t.Fatalf("second create: %v", err)
	}

	// What the database holds opens with the master key only, and holds
	// neither the user key nor the API key nor the hash in the clear.
	a, _ := f.s.account(ctx, p.ID)
	var dump bytes.Buffer
	rows, _ := f.pool.Query(ctx, `SELECT row_to_json(a)::text FROM password_accounts a`)
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		dump.WriteString(s)
	}
	rows.Close()
	apiKey, err := f.box.Open(a.ApiKeySealed, apiKeyContext(p.ID))
	if err != nil {
		t.Fatal(err)
	}
	for what, secret := range map[string][]byte{"user key": key, "api key": apiKey, "hash": []byte(n.AuthHash)} {
		for _, form := range []string{string(secret), b64(secret), fmt.Sprintf("%x", secret)} {
			if strings.Contains(dump.String(), form) {
				t.Fatalf("the %s is in the database in the clear", what)
			}
		}
	}
	// The sealed key is bound to its row: under another person's id it
	// does not open.
	if _, err := f.box.Open(a.UserKeySealed, userKeyContext(p.ID+1)); err == nil {
		t.Fatal("the sealed key opened for someone else")
	}

	got, err := f.s.SigninKey(ctx, p)
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("signin key: %v", err)
	}
	var n2 int
	_ = f.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'security.passwords_unlock'`).Scan(&n2)
	if n2 != 1 {
		t.Fatalf("unlocks recorded: %d", n2)
	}

	// The relay works as the person: a sync shows their account.
	res := f.pass(p, "GET", "/api/sync", nil)
	if res.Status != 200 || !bytes.Contains(res.Body, []byte(st.Email)) || !bytes.Contains(res.Body, []byte(n.WrappedUserKey)) {
		t.Fatalf("sync: %d %.300s", res.Status, res.Body)
	}
	// The kept token is sealed in Valkey.
	raw, err := f.kv.Do(ctx, f.kv.B().Get().Key("hearth:pw:tok:"+fmt.Sprint(p.ID)).Build()).AsBytes()
	if err != nil || bytes.HasPrefix(raw, []byte("eyJ")) {
		t.Fatalf("token kept as %q, %v", raw[:min(10, len(raw))], err)
	}
}

func TestSettings(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.person("bea")
	_, key := f.create(p, false)
	if _, err := f.s.SigninKey(ctx, p); !errors.Is(err, ErrNoKey) {
		t.Fatalf("key without the setting: %v", err)
	}
	on := Settings{UnlockWithSignin: true, AutoLockMinutes: 5, ClipboardSeconds: 10}
	if _, err := f.s.SetSettings(ctx, p, on, nil); err == nil {
		t.Fatal("turned on without the key")
	}
	if _, err := f.s.SetSettings(ctx, p, on, key[:10]); err == nil {
		t.Fatal("a short key accepted")
	}
	st, err := f.s.SetSettings(ctx, p, on, key)
	if err != nil || !st.SigninKeyKept || st.Settings != on {
		t.Fatalf("on: %+v %v", st, err)
	}
	if got, err := f.s.SigninKey(ctx, p); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("key: %v", err)
	}
	// Other settings change without sending the key again.
	on.AutoLockMinutes = 60
	if st, err = f.s.SetSettings(ctx, p, on, nil); err != nil || !st.SigninKeyKept {
		t.Fatalf("change: %+v %v", st, err)
	}
	// An app moved the account to the second encryption: its longer key
	// takes the kept one's place.
	moved := randBytes(69)
	if _, err = f.s.SetSettings(ctx, p, on, moved); err != nil {
		t.Fatal(err)
	}
	if got, err := f.s.SigninKey(ctx, p); err != nil || !bytes.Equal(got, moved) {
		t.Fatalf("the new key: %v", err)
	}
	off := Settings{UnlockWithSignin: false, AutoLockMinutes: 60, ClipboardSeconds: 0}
	if st, err = f.s.SetSettings(ctx, p, off, nil); err != nil || st.SigninKeyKept {
		t.Fatalf("off: %+v %v", st, err)
	}
	var sealed []byte
	_ = f.pool.QueryRow(ctx, `SELECT user_key_sealed FROM password_accounts WHERE user_id = $1`, p.ID).Scan(&sealed)
	if sealed != nil {
		t.Fatal("the sealed key stayed after turning the setting off")
	}
	if _, err := f.s.SetSettings(ctx, p, Settings{AutoLockMinutes: 7, ClipboardSeconds: 30}, nil); err == nil {
		t.Fatal("an unoffered value accepted")
	}
	if _, err := f.s.SetSettings(ctx, Person{ID: p.ID + 999, Username: "nobody"}, off, nil); !errors.Is(err, ErrNoVault) {
		t.Fatalf("no vault: %v", err)
	}
}

func TestCreateRefusesBadValues(t *testing.T) {
	f := newFixture(t)
	p := f.person("cid")
	for name, change := range map[string]func(*NewVault){
		"weak pbkdf2":  func(n *NewVault) { n.KDF = vaultwarden.KDF{Type: 0, Iterations: 100_000} },
		"weak argon2":  func(n *NewVault) { m := 16; n.KDF.Memory = &m },
		"bad key":      func(n *NewVault) { n.WrappedUserKey = "plain text" },
		"key, no flag": func(n *NewVault) { n.UnlockWithSignin = false },
		"flag, no key": func(n *NewVault) { n.UserKey = nil },
	} {
		n, _ := newVault(true)
		change(&n)
		if _, err := f.s.Create(context.Background(), p, testIP, n); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestRelayAllowsOnlyItsList: Vaultwarden's sign-in, API key, account
// deletion and admin page are not reachable through Hearth.
func TestRelayAllowsOnlyItsList(t *testing.T) {
	f := newFixture(t)
	p := f.person("dot")
	f.create(p, false)
	for _, c := range [][2]string{
		{"POST", "/identity/connect/token"}, {"POST", "/api/accounts/api-key"}, {"POST", "/api/accounts/rotate-api-key"},
		{"DELETE", "/api/accounts"}, {"POST", "/api/accounts/delete"}, {"GET", "/admin"}, {"POST", "/admin/invite"},
		{"POST", "/api/accounts/verify-password"}, {"POST", "/api/accounts/kdf"}, {"GET", "/api/sends"},
		{"POST", "/api/two-factor/authenticator"}, {"GET", "/api/sync/../admin"}, {"GET", "/api/ciphers/not-a-uuid/attachment/x"},
		{"PUT", "/api/sync"},
	} {
		_, err := f.s.Pass(context.Background(), p, Call{Method: c[0], Path: c[1]})
		if fe, ok := fault.As(err); !ok || fe.Code != "not_relayed" {
			t.Errorf("%s %s: %v", c[0], c[1], err)
		}
	}
	// Someone without a vault gets nothing.
	other := f.person("eve")
	if _, err := f.s.Pass(context.Background(), other, Call{Method: "GET", Path: "/api/sync"}); !errors.Is(err, ErrNoVault) {
		t.Errorf("no vault: %v", err)
	}
}

func TestRelayWritesAndThrottles(t *testing.T) {
	f := newFixture(t)
	p := f.person("fay")
	f.create(p, false)
	res := f.pass(p, "POST", "/api/folders", map[string]string{"name": cipher(16)})
	if res.Status != 200 {
		t.Fatalf("folder: %d %s", res.Status, res.Body)
	}
	// A wrong vault password where Vaultwarden checks one: counted by
	// sign-in's ladder, two free, and the third answered with the wait.
	wrong := map[string]string{"masterPasswordHash": b64(randBytes(32)), "newMasterPasswordHash": b64(randBytes(32)), "key": cipher(80)}
	for i := 0; i < 2; i++ {
		if res := f.pass(p, "POST", "/api/accounts/password", wrong); res.Status != 400 {
			t.Fatalf("wrong password %d: %d %s", i, res.Status, res.Body)
		}
	}
	for i := 0; i < 2; i++ {
		body, _ := json.Marshal(wrong)
		_, err := f.s.Pass(context.Background(), p, Call{Method: "POST", Path: "/api/accounts/password", IP: testIP,
			Body: bytes.NewReader(body)})
		if fe, ok := fault.As(err); !ok || fe.Status != 429 || fe.Message != "Too many tries. Wait 1 minute." {
			t.Fatalf("try %d after two wrong: %v", 3+i, err)
		}
	}
}

// TestRemoveHandsOverOrganisations: deleting an organisation's only
// owner makes the next member the owner; deleting the last member deletes
// it; both vault accounts are gone afterwards.
func TestRemoveHandsOverOrganisations(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.person("gus"), f.person("hal")
	f.create(a, false)
	f.create(b, false)
	stB, _ := f.s.State(ctx, b)

	org := f.pass(a, "POST", "/api/organizations", map[string]any{
		"name": "Family", "billingEmail": a.Username + "@vault.hearth.test", "collectionName": cipher(16), "key": "4." + b64(randBytes(256)),
		"keys": map[string]string{"publicKey": b64(randBytes(294)), "encryptedPrivateKey": cipher(1232)}, "planType": 0,
	})
	var o struct{ ID string }
	_ = json.Unmarshal(org.Body, &o)
	if org.Status != 200 || o.ID == "" {
		t.Fatalf("organisation: %d %s", org.Status, org.Body)
	}
	if res := f.pass(a, "POST", "/api/organizations/"+o.ID+"/users/invite", map[string]any{
		"emails": []string{stB.Email}, "type": 2, "collections": []any{}, "groups": []any{}, "accessAll": false, "permissions": map[string]any{},
	}); res.Status != 200 {
		t.Fatalf("invite: %d %s", res.Status, res.Body)
	}
	var members struct {
		Data []struct {
			ID, UserID string
			Status     int
		}
	}
	_ = json.Unmarshal(f.pass(a, "GET", "/api/organizations/"+o.ID+"/users", nil).Body, &members)
	for _, m := range members.Data {
		if res := f.pass(a, "GET", "/api/users/"+m.UserID+"/public-key", nil); res.Status != 200 {
			t.Fatalf("public key: %d", res.Status)
		}
		if m.Status != memberActive {
			if res := f.pass(a, "POST", "/api/organizations/"+o.ID+"/users/"+m.ID+"/confirm", map[string]string{"key": "4." + b64(randBytes(256))}); res.Status != 200 {
				t.Fatalf("confirm: %d %s", res.Status, res.Body)
			}
		}
	}

	// The owner's own delete reaches Vaultwarden, which refuses a wrong
	// vault password (a route it does not have answers 404).
	if res := f.pass(a, "DELETE", "/api/organizations/"+o.ID, map[string]string{"masterPasswordHash": b64(randBytes(32))}); res.Status != 400 {
		t.Fatalf("delete with a wrong vault password: %d %s", res.Status, res.Body)
	}

	if err := f.s.Remove(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	stA, _ := f.s.State(ctx, a)
	if stA.HasVault {
		t.Fatal("A's record stayed")
	}
	if _, err := f.vw.UserByEmail(ctx, stA.Email); !vaultwarden.IsStatus(err, 404) {
		t.Fatalf("A's vault account stayed: %v", err)
	}
	var profile struct {
		Organizations []struct {
			ID   string
			Type int
		}
	}
	_ = json.Unmarshal(f.pass(b, "GET", "/api/sync", nil).Body, &struct{ Profile any }{&profile})
	if len(profile.Organizations) != 1 || profile.Organizations[0].Type != orgOwner {
		t.Fatalf("B after A left: %+v", profile.Organizations)
	}
	if err := f.s.Remove(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.vw.UserByEmail(ctx, stB.Email); !vaultwarden.IsStatus(err, 404) {
		t.Fatalf("B's vault account stayed: %v", err)
	}
}

func TestDisableStopsTheVault(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.person("ida")
	f.create(p, false)
	if err := f.s.SetDisabled(ctx, p.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Pass(ctx, p, Call{Method: "GET", Path: "/api/sync"}); !errors.Is(err, ErrVaultServer) {
		t.Fatalf("disabled: %v", err)
	}
	if err := f.s.SetDisabled(ctx, p.ID, false); err != nil {
		t.Fatal(err)
	}
	if res := f.pass(p, "GET", "/api/sync", nil); res.Status != 200 {
		t.Fatalf("enabled again: %d", res.Status)
	}
}

// TestCreateAfterAHalfMadeAccount: an account Vaultwarden has but Hearth
// never recorded (a failure between the two) is replaced, not a dead end.
func TestCreateAfterAHalfMadeAccount(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.person("joy")
	n, _ := newVault(false)
	if _, err := f.vw.Register(ctx, vaultwarden.Registration{Email: f.s.emailFor(p.Username), AuthHash: n.AuthHash, WrappedUserKey: n.WrappedUserKey,
		PublicKey: n.PublicKey, WrappedPrivateKey: n.WrappedPrivateKey, KDF: n.KDF}, vaultwarden.Device{ID: "5c7e0ad4-5d5a-4f53-8e57-5d1a3e1f0a11", Name: "t"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Create(ctx, p, testIP, n); err != nil {
		t.Fatal(err)
	}
}

// TestRemoveAfterTheVaultWasDeleted: a vault its person deleted in a
// Bitwarden app holds up neither the disabling nor the deletion of their
// Hearth account.
func TestRemoveAfterTheVaultWasDeleted(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.person("kim")
	f.create(p, false)
	a, err := f.s.account(ctx, p.ID)
	if err != nil || a == nil {
		t.Fatal(err)
	}
	if err := f.vw.DeleteUser(ctx, a.VwID); err != nil {
		t.Fatal(err)
	}
	for _, disabled := range []bool{true, false} {
		if err := f.s.SetDisabled(ctx, p.ID, disabled); err != nil {
			t.Fatalf("disabled %v: %v", disabled, err)
		}
	}
	// The person is offered to set up Passwords anew.
	if st, err := f.s.State(ctx, p); err != nil || st.HasVault || !st.VaultDeleted || st.Email == "" {
		t.Fatalf("after the vault was deleted: %+v %v", st, err)
	}
	f.create(p, false)
	if st, err := f.s.State(ctx, p); err != nil || !st.HasVault || st.VaultDeleted {
		t.Fatalf("after setting up again: %+v %v", st, err)
	}
	if res := f.pass(p, "GET", "/api/sync", nil); res.Status != 200 {
		t.Fatalf("the new vault: %d", res.Status)
	}
	if a, err = f.s.account(ctx, p.ID); err != nil || a == nil {
		t.Fatal(err)
	}
	if err := f.vw.DeleteUser(ctx, a.VwID); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Remove(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if a, err := f.s.account(ctx, p.ID); err != nil || a != nil {
		t.Fatalf("Hearth's record stayed: %v", err)
	}
}

// TestTwoSetUpsAtOnce: of two tabs setting up together one makes the
// vault, and it is there afterwards.
func TestTwoSetUpsAtOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.person("lee")
	errs := make(chan error, 2)
	for range 2 {
		n, _ := newVault(false)
		go func() {
			_, err := f.s.Create(ctx, p, testIP, n)
			errs <- err
		}()
	}
	made := 0
	for range 2 {
		if err := <-errs; err == nil {
			made++
		} else if !errors.Is(err, ErrHasVault) {
			t.Errorf("the second set-up: %v", err)
		}
	}
	if made != 1 {
		t.Fatalf("%d set-ups made a vault", made)
	}
	if res := f.pass(p, "GET", "/api/sync", nil); res.Status != 200 {
		t.Fatalf("the vault after both: %d", res.Status)
	}
}

// TestOnlyACertainAnswerMeansDeleted: a vault server that is down, fails,
// or is not Vaultwarden at all never makes a vault count as deleted.
func TestOnlyACertainAnswerMeansDeleted(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := f.person("mia")
	f.create(p, false)
	real := f.s.d.VW
	defer func() { f.s.d.VW = real }()
	answer := func(status int, body string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && r.URL.Path == "/admin" {
				http.SetCookie(w, &http.Cookie{Name: "VW_ADMIN", Value: "x", Path: "/admin"})
				w.WriteHeader(http.StatusSeeOther)
				return
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		}))
	}
	down := answer(200, "")
	down.Close()
	broken, proxy := answer(500, `{"message":"User doesn't exist"}`), answer(404, "404 page not found")
	defer broken.Close()
	defer proxy.Close()
	for name, srv := range map[string]*httptest.Server{"down": down, "broken": broken, "another server": proxy} {
		f.s.d.VW = vaultwarden.New(srv.URL, "x")
		if st, err := f.s.State(ctx, p); err != nil || !st.HasVault || st.VaultDeleted {
			t.Errorf("%s: %+v %v", name, st, err)
		}
		n, _ := newVault(false)
		if _, err := f.s.Create(ctx, p, testIP, n); err == nil {
			t.Errorf("%s: a second vault was made", name)
		}
		if a, err := f.s.account(ctx, p.ID); err != nil || a == nil {
			t.Fatalf("%s: Hearth's record went: %v", name, err)
		}
	}
}
