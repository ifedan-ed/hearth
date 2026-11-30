package sftp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"

	"hearth/internal/storage"
	"hearth/internal/storage/storagetest"
)

// testConfig reads the throwaway SFTP server from the environment
// (scripts/test-external.sh; CI's sftp service): TEST_SFTP_ADDR host:port,
// TEST_SFTP_USER, TEST_SFTP_PASSWORD, TEST_SFTP_HOSTKEY (fingerprint) and
// TEST_SFTP_ROOT, a writable folder.
func testConfig(t *testing.T) Config {
	addr := os.Getenv("TEST_SFTP_ADDR")
	if addr == "" {
		t.Skip("TEST_SFTP_ADDR not set: run scripts/test-external.sh (SFTP tests need a real server)")
	}
	host, port, _ := strings.Cut(addr, ":")
	n, _ := strconv.Atoi(port)
	cfg := Config{Host: host, Port: n, Username: os.Getenv("TEST_SFTP_USER"), Password: os.Getenv("TEST_SFTP_PASSWORD"),
		HostKey: os.Getenv("TEST_SFTP_HOSTKEY"), Root: os.Getenv("TEST_SFTP_ROOT")}
	if cfg.HostKey == "" {
		cfg.InsecureHostKey = true // CI's service: its key is new each run
	}
	return cfg
}

// newBackend gives each subtest a fresh folder under the root.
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
	sub.Root = cfg.Root + "/" + dir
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

func TestWrongHostKeyRefused(t *testing.T) {
	cfg := testConfig(t)
	cfg.InsecureHostKey = false
	cfg.HostKey = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	b, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	err = b.Check(context.Background())
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("a wrong host key was accepted: %v", err)
	}
}

func TestWrongPassword(t *testing.T) {
	cfg := testConfig(t)
	cfg.Password = "not the password"
	b, _ := New(cfg)
	if err := b.Check(context.Background()); err == nil || errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("wrong password: %v", err)
	}
}

func TestConfigNeedsHostKey(t *testing.T) {
	if _, err := New(Config{Host: "h", Username: "u", Password: "p"}); err == nil {
		t.Fatal("no host key and not insecure: accepted")
	}
}
