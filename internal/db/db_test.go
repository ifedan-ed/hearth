package db_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

func handle(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

func TestSchemaRules(t *testing.T) {
	ctx := context.Background()
	pool := testenv.Postgres(t)
	q := store.New(pool)
	mk := func(name string, h byte, kind string, admin bool) error {
		_, err := q.CreateUser(ctx, store.CreateUserParams{Username: name, PasswordHash: "x", Kind: kind, IsAdmin: admin, WebauthnHandle: handle(h)})
		return err
	}
	if err := mk("Dan", 1, "user", true); err != nil {
		t.Fatal(err)
	}
	if err := mk("dan", 2, "user", false); !db.IsUniqueViolation(err) {
		t.Fatalf("username unique regardless of case: %v", err)
	}
	if err := mk("has space", 3, "user", false); !db.IsCheckViolation(err) {
		t.Fatalf("bad username accepted: %v", err)
	}
	if err := mk("guest1", 4, "guest", true); !db.IsCheckViolation(err) {
		t.Fatalf("guest admin accepted: %v", err)
	}
	if u, err := q.FindUserByLogin(ctx, "DAN"); err != nil || u.Username != "Dan" {
		t.Fatalf("login lookup: %v %v", u.Username, err)
	}
	if err := q.InsertAudit(ctx, store.InsertAuditParams{Action: "test", Details: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{"UPDATE audit_log SET action = 'x'", "DELETE FROM audit_log", "TRUNCATE audit_log"} {
		_, err := pool.Exec(ctx, stmt)
		if err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Errorf("%s: %v", stmt, err)
		}
	}
}
