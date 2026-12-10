package kdctest

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The directories Kerberos sign-in must work against beyond MIT's own KDC
// (Maintainer, 2026-12-07: "prove" them): Active Directory, as Samba's AD DC
// speaks it (PAC included), and FreeIPA, from its own server image. Each
// runs in a container on Docker's default bridge with its KDC published
// on this machine's 127.0.0.1; the joined computer is a second container
// on the host's network (Computer: MIT's kinit, curl and python3-gssapi),
// which reaches that KDC and the test's Hearth on 127.0.0.1, under the
// service's host name. They are slow (FreeIPA installs for minutes), so
// the tests that use them build only with -tags kerberos_interop, on the
// Dell.

//go:embed samba/Dockerfile
var sambaDockerfile []byte

//go:embed samba/dc.sh
var sambaScript []byte

// MutualPy is the mutual-authentication check (mutual.py), to run in a
// container as `python3 - URL` with it on standard input.
func MutualPy() []byte { return mutualPy }

// Domain is one running directory (or the computer joined to it): its
// realm, Hearth's host name in it, its KDC's port on 127.0.0.1, and its
// container.
type Domain struct {
	Realm, Host string
	KDCPort     int
	container   string
}

// Computer is a computer joined to the directory d: a container on the
// host's network with MIT's client (the KDC image's kinit, curl and
// mutual.py's python3-gssapi), its krb5.conf naming d's KDC, and
// Hearth's host name pointing at 127.0.0.1, where the test's Hearth is.
func Computer(t *testing.T, d *Domain) *Domain {
	t.Helper()
	image := build(t)
	name := "hearth-test-computer-" + random()
	run(t, "docker", "run", "-d", "--rm", "--network", "host", "--add-host", d.Host+":127.0.0.1", "--name", name, "--entrypoint", "sleep", image, "infinity")
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
	c := &Domain{Realm: d.Realm, Host: d.Host, KDCPort: d.KDCPort, container: name}
	c.Sh(t, `cat > /etc/krb5.conf <<CONF
[libdefaults]
  default_realm = `+d.Realm+`
  dns_lookup_kdc = false
  dns_lookup_realm = false
  rdns = false
  dns_canonicalize_hostname = false
  qualify_shortname = ""
  udp_preference_limit = 1
[realms]
  `+d.Realm+` = {
    kdc = 127.0.0.1:`+strconv.Itoa(d.KDCPort)+`
  }
[domain_realm]
  `+d.Host+` = `+d.Realm+`
CONF
`, nil)
	return c
}

// StartSamba provisions an Active Directory domain on a Samba DC with
// Hearth's service account (SPN HTTP/<host>, keytab exported) and the
// users, and waits until its KDC gives users tickets.
func StartSamba(t *testing.T, realm, domain, host string, users ...User) *Domain {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker is not here: the Active Directory test needs it")
	}
	image := buildImage(t, "hearth-test-samba-dc", map[string][]byte{"Dockerfile": sambaDockerfile, "dc.sh": sambaScript})
	name := "hearth-test-samba-" + random()
	var us []string
	for _, u := range users {
		us = append(us, u.Name+":"+u.Password)
	}
	port := freePort(t)
	run(t, "docker", "run", "-d", "--name", name, "-h", "dc1", "-p", "127.0.0.1:"+strconv.Itoa(port)+":88",
		"-e", "REALM="+realm, "-e", "DOMAIN="+domain, "-e", "SERVICE_HOST="+host, "-e", "USERS="+strings.Join(us, " "), image)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
	d := &Domain{Realm: realm, Host: host, KDCPort: port, container: name}
	probe := "test -f /srv/ready && echo '" + users[0].Password + "' | kinit " + users[0].Name + " >/dev/null && kdestroy"
	d.wait(t, 3*time.Minute, func() bool { return exec.Command("docker", "exec", name, "sh", "-c", probe).Run() == nil })
	return d
}

// FreeIPAImage is the FreeIPA server image the test installs.
const FreeIPAImage = "quay.io/freeipa/freeipa-server:almalinux-9"

// StartFreeIPA installs a FreeIPA server (realm, domain, its own host
// ipa.<domain>) unattended, with the admin's password, and waits until the
// install says it is done (minutes).
func StartFreeIPA(t *testing.T, realm, domain, host, adminPassword string) *Domain {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker is not here: the FreeIPA test needs it")
	}
	name := "hearth-test-ipa-" + random()
	port := freePort(t)
	// -t: the image's init writes the install's progress to its console,
	// which docker logs shows only with a terminal. The image runs
	// systemd, which must write its own cgroup: on a cgroup v2 host Docker
	// gives a private namespace read-only ("Failed to create /init.scope
	// control group"), so the host's namespace with the tree writable,
	// and --skip-mem-check, as the install cannot read the RAM limit from
	// there. With --privileged instead the install's own client step
	// failed (Apache's Negotiate: gssproxy found no credentials).
	// Test machines only.
	run(t, "docker", "run", "-d", "-t", "--name", name, "-h", "ipa."+domain, "--sysctl", "net.ipv6.conf.all.disable_ipv6=0",
		"--cgroupns=host", "-v", "/sys/fs/cgroup:/sys/fs/cgroup:rw",
		"-p", "127.0.0.1:"+strconv.Itoa(port)+":88", "-v", "/data", FreeIPAImage,
		"ipa-server-install", "-U", "-r", realm, "-n", domain, "-p", adminPassword, "-a", adminPassword, "--no-ntp", "--no-host-dns", "--skip-mem-check")
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", "-v", name).Run() })
	d := &Domain{Realm: realm, Host: host, KDCPort: port, container: name}
	d.wait(t, 30*time.Minute, func() bool {
		logs, _ := exec.Command("docker", "logs", name).CombinedOutput()
		if bytes.Contains(logs, []byte("ipa-server-install command failed")) || bytes.Contains(logs, []byte("FreeIPA server configuration failed")) {
			t.Fatalf("FreeIPA's install failed:\n%s\n%s", tail(logs), d.logs())
		}
		if bytes.Contains(logs, []byte("FreeIPA server configured.")) {
			return true
		}
		// The install's own log says it too, whatever the console shows.
		return exec.Command("docker", "exec", name, "grep", "-q", "The ipa-server-install command was successful", "/var/log/ipaserver-install.log").Run() == nil
	})
	return d
}

// wait polls ready until it holds or the time is up (then the container's
// log ends the test).
func (d *Domain) wait(t *testing.T, limit time.Duration, ready func() bool) {
	t.Helper()
	for deadline := time.Now().Add(limit); !ready(); time.Sleep(2 * time.Second) {
		// A container that stopped will never get ready: said at once.
		status, _ := exec.Command("docker", "inspect", "-f", "{{.State.Status}}", d.container).Output()
		if time.Now().After(deadline) || string(bytes.TrimSpace(status)) == "exited" {
			logs, _ := exec.Command("docker", "logs", d.container).CombinedOutput()
			state, _ := exec.Command("docker", "inspect", "-f", "{{.State.Status}} exit {{.State.ExitCode}} {{.State.Error}}", d.container).CombinedOutput()
			t.Fatalf("%s did not get ready (in %v at most; %s):\n%s\n%s", d.container, limit, bytes.TrimSpace(state), tail(logs), d.logs())
		}
	}
}

// logs is the end of the FreeIPA install's own logs (kept under /data,
// readable from a stopped container too), for a failure's message.
func (d *Domain) logs() []byte {
	out, _ := exec.Command("sh", "-c", "for f in /var/log/ipaclient-install.log /var/log/httpd/error_log /var/log/krb5kdc.log; do echo \"== $f\"; "+
		"docker cp "+d.container+":/data$f - 2>&1 | tar -xO 2>&1 | grep -v '^$' | tail -60; done").CombinedOutput()
	return out
}

// tail is the end of a log, enough to see why.
func tail(b []byte) []byte {
	if len(b) > 6000 {
		return b[len(b)-6000:]
	}
	return b
}

// Sh runs a shell script in the directory's container with stdin on its
// standard input, returning the output; a failing script fails the test.
func (d *Domain) Sh(t *testing.T, script string, stdin []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	cmd := exec.Command("docker", "exec", "-i", d.container, "sh", "-ec", script)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(stdin), &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("in %s: %v\n%s", d.container, err, out.Bytes())
	}
	return out.Bytes()
}

// File is a file of the container's.
func (d *Domain) File(t *testing.T, path string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(run(t, "docker", "exec", d.container, "base64", "-w0", path))))
	if err != nil {
		t.Fatal(err)
	}
	return b
}
