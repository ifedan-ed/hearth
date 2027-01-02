package e2ee

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"hearth/internal/testenv"
)

// An envelope the Rust core signed (crypt/vectors/metadata.json) passes
// the server's check, and fails it for any other folder, counter or
// signer.
func TestRustEnvelope(t *testing.T) {
	raw, err := os.ReadFile("../../crypt/vectors/metadata.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Vectors []struct {
			Envelope     string `json:"envelope"`
			SignerPublic string `json:"signerPublic"`
			Folder       string `json:"folder"`
			Counter      int64  `json:"counter"`
		} `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &file); err != nil || len(file.Vectors) == 0 {
		t.Fatalf("vectors: %v", err)
	}
	for _, v := range file.Vectors {
		pub, err := base64.StdEncoding.DecodeString(v.SignerPublic)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := Fingerprint(pub); !ok {
			t.Fatal("the core's public bundle is not the shape the server expects")
		}
		folder, _ := strconv.ParseInt(v.Folder, 10, 64)
		env := []byte(v.Envelope)
		if !CheckEnvelope(env, folder, v.Counter, [][]byte{pub}) {
			t.Fatal("the core's envelope does not verify on the server")
		}
		if CheckEnvelope(env, folder+1, v.Counter, [][]byte{pub}) || CheckEnvelope(env, folder, v.Counter+1, [][]byte{pub}) {
			t.Fatal("accepted for another folder or counter")
		}
		other := append([]byte(nil), pub...)
		other[len(other)-1] ^= 1
		if CheckEnvelope(env, folder, v.Counter, [][]byte{other}) {
			t.Fatal("accepted with another signer")
		}
	}
}

// Of two first set-ups at the same moment one is stored and the other is
// told so: it must not take the place of keys somebody has just been given
// the recovery key for. A reset replaces them.
func TestTwoFirstSetUps(t *testing.T) {
	ctx := t.Context()
	pool := testenv.Postgres(t)
	var uid int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, kind, password_hash, webauthn_handle)
		VALUES ('keys','user','x',sha256('keys'::bytea)) RETURNING id`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	keys := func(fill byte) Identity {
		return Identity{Public: append([]byte("HRTP\x01"), bytes.Repeat([]byte{fill}, BundleLen-5)...),
			SealedPrivate: []byte{fill}, PassWrap: []byte{fill}, RecoveryWrap: []byte{fill}}
	}
	s := NewIdentities(pool)
	// The first is written and not yet committed when the second comes.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	first := keys(1)
	fp, _ := Fingerprint(first.Public)
	if _, err := tx.Exec(ctx, `INSERT INTO crypt_identities (user_id, public_bundle, fingerprint, sealed_private, pass_wrap, recovery_wrap)
		VALUES ($1,$2,$3,$4,$5,$6)`, uid, first.Public, fp, first.SealedPrivate, first.PassWrap, first.RecoveryWrap); err != nil {
		t.Fatal(err)
	}
	second := make(chan error, 1)
	go func() {
		_, err := s.Put(ctx, uid, keys(2), false)
		second <- err
	}()
	for waiting, end := false, time.Now().Add(10*time.Second); !waiting; time.Sleep(10 * time.Millisecond) {
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if time.Now().After(end) {
			t.Fatal("the second set-up does not wait for the first")
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-second; !errors.Is(err, ErrHasIdentity) {
		t.Fatalf("the second set-up: %v", err)
	}
	if id, err := s.Get(ctx, uid); err != nil || id.Fingerprint != fp {
		t.Fatalf("the first keys were not kept: %v", err)
	}
	if _, err := s.Put(ctx, uid, keys(3), false); !errors.Is(err, ErrHasIdentity) {
		t.Fatalf("a later set-up: %v", err)
	}
	if _, err := s.Put(ctx, uid, keys(4), true); err != nil {
		t.Fatalf("a reset: %v", err)
	}
	if id, err := s.Get(ctx, uid); err != nil || !bytes.Equal(id.SealedPrivate, []byte{4}) {
		t.Fatalf("the reset's keys were not stored: %v", err)
	}
}
