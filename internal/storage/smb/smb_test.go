package smb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strconv"
	"strings"
	"testing"

	"hearth/internal/storage"
	"hearth/internal/storage/storagetest"
)

// testConfig reads the throwaway Samba server from the environment
// (scripts/test-external.sh; CI's samba service).
func testConfig(t *testing.T) Config {
	addr := os.Getenv("TEST_SMB_ADDR")
	if addr == "" {
		t.Skip("TEST_SMB_ADDR not set: run scripts/test-external.sh (SMB tests need a real Samba)")
	}
	host, port, _ := strings.Cut(addr, ":")
	n, _ := strconv.Atoi(port)
	return Config{Host: host, Port: n, Username: os.Getenv("TEST_SMB_USER"), Password: os.Getenv("TEST_SMB_PASSWORD"),
		Share: os.Getenv("TEST_SMB_SHARE")}
}

func newBackend(t *testing.T) storage.Backend {
	cfg := testConfig(t)
	base, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var buf [6]byte
	rand.Read(buf[:])
	dir := "t-" + hex.EncodeToString(buf[:])
	ctx := context.Background()
	if err := base.MakeDir(ctx, dir); err != nil {
		t.Fatal(err)
	}
	sub := cfg
	sub.Root = dir
	b, err := New(sub)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		b.Close()
		if err := base.Remove(ctx, dir); err != nil {
			t.Errorf("cleanup: %v", err)
		}
		base.Close()
	})
	return b
}

func TestContract(t *testing.T) { storagetest.Run(t, newBackend) }

func TestWrongPassword(t *testing.T) {
	cfg := testConfig(t)
	cfg.Password = "wrong password"
	b, _ := New(cfg)
	if err := b.Check(context.Background()); err == nil {
		t.Fatal("wrong password accepted")
	}
}
