package smb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hirochachacha/go-smb2"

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

// TestConnectionLost: a connection that broke between two requests (the
// server restarted, or closed an idle one) is made again.
func TestConnectionLost(t *testing.T) {
	b, err := New(testConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx := context.Background()
	for range 2 {
		if _, err := b.Stat(ctx, ""); err != nil {
			t.Fatal(err)
		}
		b.ops.conn.Close()
	}
	if _, err := b.List(ctx, ""); err != nil {
		t.Fatal(err)
	}
}

// TestIsBroken: as above, without a server: the library's error for a
// lost connection, as its calls give it.
func TestIsBroken(t *testing.T) {
	if !isBroken(&os.PathError{Op: "stat", Path: "a", Err: &smb2.TransportError{Err: io.EOF}}) {
		t.Fatal("a lost connection is not seen")
	}
	if isBroken(&os.PathError{Op: "stat", Path: "a", Err: os.ErrNotExist}) {
		t.Fatal("a missing file is taken for a lost connection")
	}
}

// TestSilentServer: a server that takes the connection and says nothing
// is not waited for without end, by a request that has no end of its own.
func TestSilentServer(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	b, err := New(Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, Username: "u", Password: "p", Share: "s", Timeout: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := b.ops.mount(context.Background()); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("mounted")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still waiting")
	}
}
