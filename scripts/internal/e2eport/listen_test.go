package e2eport

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestReservedPortIsSkipped(t *testing.T) {
	// Force a collision on the first pick without depending on the
	// kernel happening to reuse a port or another checkout running.
	first := 0
	ln, err := pick("127.0.0.1:0", func(port int) bool {
		if first == 0 {
			first = port
			return true
		}
		return false
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if first == 0 || first == ln.Addr().(*net.TCPAddr).Port {
		t.Fatal("assigned the port already planned for a later service")
	}
}

func TestPublishedPortStaysBound(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "first.port")
	ln, err := open([]string{"helper", "127.0.0.1:0", path})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	b, err := os.ReadFile(path)
	if err != nil || string(b) != strconv.Itoa(ln.Addr().(*net.TCPAddr).Port) {
		t.Fatalf("readiness file does not describe the open listener: %v", err)
	}
	// A second service given that exact address cannot report ready,
	// fall back to another port or publish the first service's address.
	other := filepath.Join(dir, "second.port")
	if second, err := open([]string{"helper", ln.Addr().String(), other}); err == nil {
		second.Close()
		t.Fatal("second helper reused the published address")
	}
	if _, err := os.Stat(other); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed bind published a readiness file")
	}
}
