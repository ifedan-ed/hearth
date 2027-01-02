package ftp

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

	"hearth/internal/storage"
	"hearth/internal/storage/storagetest"
)

// testConfig reads the throwaway FTP server from the environment
// (scripts/test-external.sh; CI's ftp service).
func testConfig(t *testing.T) Config {
	addr := os.Getenv("TEST_FTP_ADDR")
	if addr == "" {
		t.Skip("TEST_FTP_ADDR not set: run scripts/test-external.sh (FTP tests need a real server)")
	}
	host, port, _ := strings.Cut(addr, ":")
	n, _ := strconv.Atoi(port)
	return Config{Host: host, Port: n, Username: os.Getenv("TEST_FTP_USER"), Password: os.Getenv("TEST_FTP_PASSWORD")}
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

// TestServerThatSaysNothing: a server that takes the connection and then
// says nothing, at once or after its greeting, holds a request up for a
// time, not for ever; a request that ends sooner does not wait for that.
func TestServerThatSaysNothing(t *testing.T) {
	for _, c := range []struct {
		greeting string
		timeout  time.Duration
	}{{"", 100 * time.Millisecond}, {"220 hello\r\n", 100 * time.Millisecond}, {"", time.Hour}} {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		go func() {
			for {
				conn, err := l.Accept()
				if err != nil {
					return
				}
				_, _ = io.WriteString(conn, c.greeting)
			}
		}()
		b, err := New(Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, Username: "u", Password: "p", Timeout: c.timeout})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.Background(), context.CancelFunc(func() {})
		if c.timeout == time.Hour {
			ctx, cancel = context.WithTimeout(ctx, 200*time.Millisecond)
		}
		done := make(chan error, 1)
		go func() { done <- b.Check(ctx) }()
		select {
		case err := <-done:
			if err == nil {
				t.Error("a silent server passed the check")
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("greeting %q: still waiting", c.greeting)
		}
		cancel()
	}
}
