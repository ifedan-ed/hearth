package sftp

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// serve is an SFTP server in the test itself, over this machine's files;
// its address is the Config's, with root as the folder shown.
func serve(t *testing.T, root string) Config {
	t.Helper()
	return serveOn(t, root, func(c net.Conn) net.Conn { return c })
}

// serveOn is serve with each connection passed through wrap first.
func serveOn(t *testing.T, root string, wrap func(net.Conn) net.Conn) Config {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	sc := &ssh.ServerConfig{NoClientAuth: true}
	sc.AddHostKey(signer)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go serveConn(wrap(conn), sc)
		}
	}()
	return Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, Username: "u", Password: "p",
		HostKey: ssh.FingerprintSHA256(signer.PublicKey()), Root: root}
}

func serveConn(conn net.Conn, sc *ssh.ServerConfig) {
	defer conn.Close()
	_, chans, reqs, err := ssh.NewServerConn(conn, sc)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		ch, chReqs, err := nc.Accept()
		if err != nil {
			return
		}
		go func() {
			for r := range chReqs {
				_ = r.Reply(r.Type == "subsystem", nil)
			}
		}()
		s, err := sftp.NewServer(ch)
		if err != nil {
			return
		}
		go func() {
			_ = s.Serve()
			ch.Close()
		}()
	}
}

// TestRemoveLink: a link to a folder outside the storage goes, alone or in
// a folder that is removed, and that folder keeps what it holds.
func TestRemoveLink(t *testing.T) {
	ctx := context.Background()
	root, outside := t.TempDir(), t.TempDir()
	kept := filepath.Join(outside, "kept.txt")
	if err := os.WriteFile(kept, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"photos", "dir/photos"} {
		if err := os.Symlink(outside, filepath.Join(root, p)); err != nil {
			t.Fatal(err)
		}
	}
	b, err := New(serve(t, root))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	for _, p := range []string{"photos", "dir"} {
		if err := b.Remove(ctx, p); err != nil {
			t.Errorf("remove %s: %v", p, err)
		}
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("removing %s emptied the folder a link points to: %v", p, err)
		}
		if _, err := os.Lstat(filepath.Join(root, p)); err == nil {
			t.Errorf("%s is still there", p)
		}
	}
}

// within fails the test when fn has not ended in time.
func within(t *testing.T, d time.Duration, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s is still waiting after %s", what, d)
	}
}

// TestServerThatSaysNothing: a server that takes the connection and never
// answers holds a request up for a time, not for ever, and a request that
// ends sooner does not wait for that.
func TestServerThatSaysNothing(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	cfg := Config{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, Username: "u", Password: "p", InsecureHostKey: true}
	for _, timeout := range []time.Duration{100 * time.Millisecond, time.Hour} {
		cfg.Timeout = timeout
		b, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.Background(), context.CancelFunc(func() {})
		if timeout == time.Hour {
			ctx, cancel = context.WithTimeout(ctx, 200*time.Millisecond)
		}
		within(t, 10*time.Second, "a check", func() {
			if b.Check(ctx) == nil {
				t.Error("a silent server passed the check")
			}
		})
		cancel()
	}
}

// muted is a server's side of a connection that can fall silent.
type muted struct {
	net.Conn
	silent *atomic.Bool
}

func (m muted) Write(b []byte) (int, error) {
	if m.silent.Load() {
		return len(b), nil
	}
	return m.Conn.Write(b)
}

// TestServerThatFallsSilent: what waits on a connection that has died
// ends, and the storage works again once the server does.
func TestServerThatFallsSilent(t *testing.T) {
	ctx := context.Background()
	var silent atomic.Bool
	cfg := serveOn(t, t.TempDir(), func(c net.Conn) net.Conn { return muted{c, &silent} })
	cfg.Timeout = 100 * time.Millisecond
	b, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.Check(ctx); err != nil {
		t.Fatal(err)
	}
	silent.Store(true)
	within(t, 20*time.Second, "a request to a silent server", func() {
		if b.Check(ctx) == nil {
			t.Error("a silent server passed the check")
		}
	})
	silent.Store(false)
	within(t, 20*time.Second, "a request after it", func() {
		if err := b.Check(ctx); err != nil {
			t.Errorf("the server is back: %v", err)
		}
	})
}
