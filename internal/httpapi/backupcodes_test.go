package httpapi_test

import (
	"context"
	"crypto/sha256"
	"regexp"
	"strings"
	"testing"
	"time"

	"hearth/internal/auth/totp"
)

// withTOTP turns the authenticator app on for a signed-in client and
// gives the backup codes that come with it.
func withTOTP(t *testing.T, c *client) []string {
	t.Helper()
	setup := must(t, c.do("POST", "/api/v1/me/totp/begin", nil), 200)
	secret := decodeSecret(t, setup.body["secret"].(string))
	conf := must(t, c.do("POST", "/api/v1/me/totp/confirm", map[string]string{"code": totp.Code(secret, totp.Step(time.Now()))}), 200)
	var codes []string
	for _, x := range conf.body["codes"].([]any) {
		codes = append(codes, x.(string))
	}
	return codes
}

// TestBackupCodesKeyedAndVersioned: new backup codes are 80 bits and
// kept as a keyed hash (version 2), so a copy of the database gives
// nothing to search; a code from before (50 bits, a bare SHA-256,
// version 1) still signs in, once; and the row's version decides the
// rule, so a bare SHA-256 in a version 2 row opens nothing. Before
// migration 00143 every code was version 1's (the identity audit of
// 2026-12-04, item 7).
func TestBackupCodesKeyedAndVersioned(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	dan, eve := e.user("dan", false, "user"), e.user("eve", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	codes := withTOTP(t, c)

	// Ten codes of sixteen letters: 80 random bits each.
	shape := regexp.MustCompile(`^[a-z2-7]{4}(-[a-z2-7]{4}){3}$`)
	if len(codes) != 10 {
		t.Fatalf("%d codes", len(codes))
	}
	for _, code := range codes {
		if !shape.MatchString(code) {
			t.Fatalf("a code of another shape: %q", code)
		}
	}
	// Kept as version 2, and not as the hash anyone can compute.
	bare := func(code string) []byte {
		sum := sha256.Sum256([]byte(strings.ReplaceAll(code, "-", "")))
		return sum[:]
	}
	var v2, guessable int
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE version = 2), count(*) FILTER (WHERE code_hash = $2)
		FROM backup_codes WHERE user_id = $1`, dan.ID, bare(codes[0])).Scan(&v2, &guessable); err != nil {
		t.Fatal(err)
	}
	if v2 != 10 || guessable != 0 {
		t.Fatalf("%d codes of version 2 (want 10), %d kept as a bare SHA-256 (want 0)", v2, guessable)
	}

	// A code from before, as its row was written then: it signs in once.
	const old = "abcde-23456"
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO backup_codes (user_id, code_hash, version) VALUES ($1, $2, 1)`, dan.ID, bare(old)); err != nil {
		t.Fatal(err)
	}
	must(t, c.do("POST", "/api/v1/auth/signout", nil), 204)
	must(t, c.signin("dan", pw), 200)
	if r := must(t, c.do("POST", "/api/v1/auth/signin/backup-code", map[string]string{"code": "ABCDE 23456"}), 200); r.body["signedIn"] != true {
		t.Fatal(r.raw)
	}
	// A new one too, and making new codes ends every old one.
	must(t, c.do("POST", "/api/v1/auth/signout", nil), 204)
	must(t, c.signin("dan", pw), 200)
	must(t, c.do("POST", "/api/v1/auth/signin/backup-code", map[string]string{"code": codes[1]}), 200)
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO backup_codes (user_id, code_hash, version) VALUES ($1, $2, 1)`, dan.ID, bare("zzzzz-22222")); err != nil {
		t.Fatal(err)
	}
	must(t, c.do("POST", "/api/v1/me/backup-codes", nil), 200)
	var v1 int
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM backup_codes WHERE user_id = $1 AND version = 1`, dan.ID).Scan(&v1); err != nil || v1 != 0 {
		t.Fatalf("%d old codes left after new ones were made (%v)", v1, err)
	}
	must(t, c.do("POST", "/api/v1/auth/signout", nil), 204)
	must(t, c.signin("dan", pw), 200)
	must(t, c.do("POST", "/api/v1/auth/signin/backup-code", map[string]string{"code": old}), 401) // used, and replaced

	// The row's version is the rule: a bare SHA-256 written into a
	// version 2 row (what someone who can write the table but lacks the
	// master key could make) is no code.
	b := e.client()
	must(t, b.signin("eve", pw), 200)
	withTOTP(t, b)
	const forged = "forge-dcode-2345"
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO backup_codes (user_id, code_hash, version) VALUES ($1, $2, 2)`, eve.ID, bare(forged)); err != nil {
		t.Fatal(err)
	}
	must(t, b.do("POST", "/api/v1/auth/signout", nil), 204)
	must(t, b.signin("eve", pw), 200)
	must(t, b.do("POST", "/api/v1/auth/signin/backup-code", map[string]string{"code": forged}), 401)
}
