// Package kdctest starts a real MIT Kerberos KDC in a container for a
// test: the realm, its users, Hearth's service principal and its keytab,
// made by MIT's own tools (Dockerfile, realm.sh). The same container's
// kinit and curl stand in for a browser on a domain-joined computer, and
// mutual.py checks the server's mutual-authentication token with MIT's
// GSS-API library, so a test proves the whole exchange against software
// Hearth did not write.
//
// The container runs on the host's network: its curl reaches the test's
// Hearth on 127.0.0.1, and its KDC listens on a free port there. The
// image is built once per version of the Dockerfile and the script (its
// tag is their hash). Without docker the test is skipped with a message;
// with docker, a KDC that does not start fails the test.
package kdctest

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

//go:embed Dockerfile
var dockerfile []byte

//go:embed realm.sh
var script []byte

//go:embed mutual.py
var mutualPy []byte

// KDC is one running realm.
type KDC struct {
	Realm, Host string
	container   string
}

// User is a principal the realm is made with: its name and password.
type User struct{ Name, Password string }

// Start makes the realm with the service principal HTTP/<host> and the
// users, and runs its KDC until the test ends.
func Start(t *testing.T, realm, host string, users ...User) *KDC {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker is not here: the real KDC's test needs it")
	}
	image := build(t)
	port := freePort(t)
	name := "hearth-test-kdc-" + random()
	var us []string
	for _, u := range users {
		us = append(us, u.Name+":"+u.Password)
	}
	run(t, "docker", "run", "-d", "--rm", "--network", "host", "--name", name,
		"-e", "REALM="+realm, "-e", "KDC_PORT="+strconv.Itoa(port), "-e", "SERVICE_HOST="+host, "-e", "USERS="+strings.Join(us, " "), image)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
	k := &KDC{Realm: realm, Host: host, container: name}
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if exec.Command("docker", "exec", name, "test", "-f", "/srv/ready").Run() == nil {
			// The KDC is started right after the mark: wait for its port.
			if c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), time.Second); err == nil {
				c.Close()
				return k
			}
		}
		if time.Now().After(deadline) {
			logs, _ := exec.Command("docker", "logs", name).CombinedOutput()
			t.Fatalf("the KDC did not start in a minute: %s", logs)
		}
	}
}

// Keytab is the service's keytab file, as an admin exports it.
func (k *KDC) Keytab(t *testing.T) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(run(t, "docker", "exec", k.container, "base64", "-w0", "/srv/http.keytab"))))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Sh runs a shell script in the container (kinit, curl) and returns its
// output and error output together, failing the test when it fails.
func (k *KDC) Sh(t *testing.T, script string) []byte {
	t.Helper()
	return run(t, "docker", "exec", k.container, "sh", "-ec", script)
}

// build makes the KDC's image when its tag is not there yet.
func build(t *testing.T) string {
	t.Helper()
	return buildImage(t, "hearth-test-kdc", map[string][]byte{"Dockerfile": dockerfile, "realm.sh": script, "mutual.py": mutualPy})
}

// buildImage builds an image from files (a Dockerfile and what it
// copies), tagged repo:<their hash>, unless that tag is there already.
func buildImage(t *testing.T, repo string, files map[string][]byte) string {
	t.Helper()
	h := sha256.New()
	for _, name := range []string{"Dockerfile", "realm.sh", "mutual.py", "dc.sh"} {
		h.Write(files[name])
	}
	image := repo + ":" + hex.EncodeToString(h.Sum(nil)[:6])
	if exec.Command("docker", "image", "inspect", image).Run() == nil {
		return image
	}
	dir := t.TempDir()
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run(t, "docker", "build", "-q", "-t", image, dir)
	return image
}

// run runs a command, failing the test with its output when it fails.
func run(t *testing.T, name string, args ...string) []byte {
	t.Helper()
	var out bytes.Buffer
	cmd := exec.Command(name, args...)
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out.Bytes())
	}
	return out.Bytes()
}

// freePort is a port nothing listens on now.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func random() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%x", b)
}
