// Command fedbed runs whole Hearths beside each other and has them share,
// chat and fail (scripts/test-federation.sh). Each has a name, a
// certificate, a database, a cache, a master key and files of its own,
// with Caddy in front, as somebody who sets one up has it.
//
// They reach each other over https at their names, on a Docker network
// whose addresses are of a block that is no private one: so the guard
// against private addresses (internal/netguard) stands as on a real
// server, and FEDERATION_ALLOW_INSECURE is never set.
package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"hearth/internal/talk"
	"hearth/internal/talk/talktest"
)

const (
	appImage   = "postgres:18.6-alpine" // any small image: the binary is static
	kvImage    = "valkey/valkey:9.1.2-alpine"
	caddyImage = "caddy:2-alpine"
	password   = "correct horse battery"
)

// blocks are the documentation's address blocks, which no real server has.
var blocks = []string{"203.0.113.0/24", "198.51.100.0/24", "192.0.2.0/24"}

// bed is the servers and what they share: a network and an authority that
// signed their certificates.
type bed struct {
	id, dir, net, block string
	ca                  *x509.Certificate
	caKey               *ecdsa.PrivateKey
	roots               *x509.CertPool
	servers             []*server
	// livekit is deploy/livekit, for a LiveKit for each server; "": no calls.
	livekit string
}

// server is one Hearth.
type server struct {
	b      *bed
	name   string // harbor
	host   string // harbor.test
	bin    string // the folder with its hearth
	port   string // Caddy's, on this machine
	people map[string]*person
	clock  time.Duration // how wrong its Hearth's clock is
}

// docker runs a docker command and gives what it says.
func docker(stdin string, args ...string) (string, error) {
	cmd := exec.Command("docker", args...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, bad bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &bad
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("docker %s: %w: %s", strings.Join(args[:min(3, len(args))], " "), err, bad.String())
	}
	return strings.TrimSpace(out.String()), nil
}

func newBed(dir, livekit string) (*bed, error) {
	b := &bed{id: strconv.Itoa(os.Getpid()), dir: dir, livekit: livekit}
	b.net = "hearth-fedbed-" + b.id
	var err error
	for _, b.block = range blocks {
		if _, err = docker("", "network", "create", "--subnet", b.block, b.net); err == nil {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	b.caKey, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "fedbed"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(48 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &b.caKey.PublicKey, b.caKey)
	if err != nil {
		return b, err
	}
	b.ca, _ = x509.ParseCertificate(der)
	b.roots = x509.NewCertPool()
	b.roots.AddCert(b.ca)
	return b, os.WriteFile(filepath.Join(dir, "ca.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}

// close takes everything away; the servers' logs stay in the folder.
func (b *bed) close() {
	for _, s := range b.servers {
		s.keepLog()
		for _, part := range []string{"caddy", "app", "lk", "kv", "pg"} {
			_, _ = docker("", "rm", "-f", "-v", s.c(part))
		}
	}
	_, _ = docker("", "network", "rm", b.net)
}

func (s *server) c(part string) string { return "hearth-fedbed-" + s.b.id + "-" + s.name + "-" + part }
func (s *server) dir() string          { return filepath.Join(s.b.dir, s.name) }

func (s *server) keepLog() {
	out, _ := exec.Command("docker", "logs", s.c("app")).CombinedOutput()
	f, err := os.OpenFile(filepath.Join(s.b.dir, s.name+".log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		_, _ = f.Write(out)
		_ = f.Close()
	}
}

// add starts a server, with the hearth in the folder bin.
func (b *bed) add(name, bin string) (*server, error) {
	s := &server{b: b, name: name, host: name + ".test", bin: bin, people: map[string]*person{}}
	b.servers = append(b.servers, s)
	for _, d := range []string{"files", "lineage", "web", "certs", "backup"} {
		if err := os.MkdirAll(filepath.Join(s.dir(), d), 0o755); err != nil {
			return s, err
		}
	}
	page := `<html data-theme="system"><head><link rel="icon" href="/favicon.svg" type="image/svg+xml" /><!--hearth:boot--></head></html>`
	caddy := "{\n\tadmin off\n\tauto_https disable_redirects\n}\nhttps://" + s.host + " {\n\ttls /certs/server.crt /certs/server.key\n\tencode zstd gzip\n\treverse_proxy " + s.name + "-app:8080\n}\n"
	if b.livekit != "" {
		caddy += "https://calls." + s.host + " {\n\ttls /certs/server.crt /certs/server.key\n\treverse_proxy " + s.name + "-lk:7880\n}\n"
	}
	if err := errors.Join(s.newKey(), s.certificate(), os.WriteFile(filepath.Join(s.dir(), "web/index.html"), []byte(page), 0o644),
		os.WriteFile(filepath.Join(s.dir(), "Caddyfile"), []byte(caddy), 0o644)); err != nil {
		return s, err
	}
	if _, err := docker("", "run", "-d", "--name", s.c("pg"), "--network", b.net, "--network-alias", s.name+"-pg", "-e", "POSTGRES_PASSWORD=fedbed", "-e", "POSTGRES_DB=hearth",
		"--tmpfs", "/var/lib/postgresql", "-v", filepath.Join(s.dir(), "backup")+":/backup", appImage); err != nil {
		return s, err
	}
	if _, err := docker("", "run", "-d", "--name", s.c("kv"), "--network", b.net, "--network-alias", s.name+"-kv", kvImage); err != nil {
		return s, err
	}
	if err := within(time.Minute, "postgres", func() bool {
		_, err := docker("", "exec", s.c("pg"), "pg_isready", "-h", "127.0.0.1", "-U", "postgres", "-d", "hearth")
		return err == nil
	}); err != nil {
		return s, err
	}
	if err := errors.Join(s.calls(), s.start()); err != nil {
		return s, err
	}
	if _, err := docker("", "run", "-d", "--name", s.c("caddy"), "--network", b.net, "--network-alias", s.host, "--network-alias", "calls."+s.host, "-p", "127.0.0.1::443",
		"-v", filepath.Join(s.dir(), "Caddyfile")+":/etc/caddy/Caddyfile:ro", "-v", filepath.Join(s.dir(), "certs")+":/certs:ro", caddyImage); err != nil {
		return s, err
	}
	return s, s.ready()
}

// lkSecret signs the calls' tokens, on every server of the bed.
const lkSecret = "fedbed-calls-0123456789abcdef0123456789"

// calls starts the server's LiveKit. Its signalling goes through Caddy, at
// wss://calls.NAME.test; sound and pictures come to a port of this
// machine, where the browsers are (web/e2e/servers-calls.spec.ts).
func (s *server) calls() error {
	if s.b.livekit == "" {
		return nil
	}
	image, room, err := deployed(s.b.livekit)
	if err != nil {
		return err
	}
	free, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	_, port, _ := net.SplitHostPort(free.LocalAddr().String())
	_ = free.Close()
	conf := "port: 7880\nrtc: {tcp_port: 7881, udp_port: " + port + ", node_ip: 127.0.0.1, use_external_ip: false}\nkeys: {fedbed: " + lkSecret + "}\n" +
		"webhook: {api_key: fedbed, urls: [\"http://" + s.name + "-app:8080/api/v1/talk/calls/hook\"]}\n" + room + "logging: {level: warn}\n"
	if err := os.WriteFile(filepath.Join(s.dir(), "livekit.yaml"), []byte(conf), 0o644); err != nil {
		return err
	}
	_, err = docker("", "run", "-d", "--name", s.c("lk"), "--network", s.b.net, "--network-alias", s.name+"-lk", "-p", "127.0.0.1:"+port+":"+port+"/udp",
		"-v", filepath.Join(s.dir(), "livekit.yaml")+":/livekit.yaml:ro", image, "--config", "/livekit.yaml")
	return err
}

// deployed is the image Hearth's own LiveKit is made from, and how its
// rooms are set (times and codecs), from deploy/livekit.
func deployed(dir string) (image, room string, err error) {
	docker, err := os.ReadFile(filepath.Join(dir, "Dockerfile"))
	if err != nil {
		return "", "", err
	}
	conf, err := os.ReadFile(filepath.Join(dir, "livekit.yaml"))
	if err != nil {
		return "", "", err
	}
	from := regexp.MustCompile(`(?m)^FROM (\S+)`).FindSubmatch(docker)
	rooms := regexp.MustCompile(`(?m)^room:\n(?:[ ].*\n)+`).Find(conf)
	if from == nil || rooms == nil {
		return "", "", errors.New("deploy/livekit has no image or no room settings")
	}
	return string(from[1]), string(rooms), nil
}

// newKey gives the server a master key, another than before.
func (s *server) newKey() error {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return os.WriteFile(filepath.Join(s.dir(), "master.key"), []byte(hex.EncodeToString(key)), 0o644)
}

func (s *server) certificate() error {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), DNSNames: []string{s.host, "calls." + s.host}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, s.b.ca, &key.PublicKey, s.b.caKey)
	if err != nil {
		return err
	}
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	return errors.Join(err, os.WriteFile(filepath.Join(s.dir(), "certs/server.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644),
		os.WriteFile(filepath.Join(s.dir(), "certs/server.key"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw}), 0o644))
}

// start runs its Hearth, a new container each time.
func (s *server) start() error {
	args := []string{"run", "-d", "--name", s.c("app"), "--network", s.b.net, "--network-alias", s.name + "-app", "-v", s.bin + ":/bin/fedbed:ro", "-v", s.dir() + ":/bed",
		"-v", filepath.Join(s.b.dir, "ca.crt") + ":/ca.crt:ro", "--entrypoint", "/bin/fedbed/hearth"}
	for _, kv := range []string{"PUBLIC_URL=https://" + s.host, "LISTEN=:8080", "DATABASE_URL=postgres://postgres:fedbed@" + s.name + "-pg:5432/hearth?sslmode=disable",
		"VALKEY_URL=redis://" + s.name + "-kv:6379/0", "MASTER_KEY_FILE=/bed/master.key", "STORAGE=local", "STORAGE_DIR=/bed/files", "SYNC_LINEAGE_DIR=/bed/lineage",
		"TALK=true", "TALK_SEALED_COPY_DEFAULT=true", "SIGNIN_FAILURES_PER_IP=10000", "TRUSTED_PROXIES=" + s.b.block, "SSL_CERT_FILE=/ca.crt"} {
		args = append(args, "-e", kv)
	}
	if s.clock != 0 {
		args = append(args, "-e", fmt.Sprintf("FEDBED_CLOCK=%d", int(s.clock.Seconds())))
	}
	if s.b.livekit == "" {
		args = append(args, "-e", "WEB_DIR=/bed/web")
	} else {
		// Browsers come: the web app built into the program.
		args = append(args, "-e", "CALLS_LIVEKIT_URL=wss://calls."+s.host, "-e", "CALLS_LIVEKIT_API_URL=http://"+s.name+"-lk:7880",
			"-e", "CALLS_LIVEKIT_KEY=fedbed", "-e", "CALLS_LIVEKIT_SECRET="+lkSecret)
	}
	_, err := docker("", append(args, appImage, "serve")...)
	return err
}

// ready waits until it answers at its own address.
func (s *server) ready() error {
	port, err := docker("", "port", s.c("caddy"), "443/tcp")
	if err != nil {
		return err
	}
	s.port = port[strings.LastIndexByte(port, ':')+1:]
	err = within(2*time.Minute, s.name+" answers", func() bool {
		res, err := (&http.Client{Transport: s.b.transport(), Timeout: 5 * time.Second}).Get("https://" + s.host + "/readyz")
		if err != nil {
			return false
		}
		_ = res.Body.Close()
		return res.StatusCode == 200
	})
	if err != nil {
		out, _ := exec.Command("docker", "logs", "--tail", "20", s.c("app")).CombinedOutput()
		err = fmt.Errorf("%w\n%s", err, out)
	}
	return err
}

// stop takes its Hearth down; Caddy goes on and answers 502, as while a
// server is upgraded.
func (s *server) stop() error {
	s.keepLog()
	_, err := docker("", "rm", "-f", s.c("app"))
	return err
}

func (s *server) up() error { return errors.Join(s.start(), s.ready()) }

// hang has the server take connections and say nothing more, the worst way
// to be away; wake ends it.
func (s *server) hang() error { _, err := docker("", "pause", s.c("caddy")); return err }
func (s *server) wake() error { _, err := docker("", "unpause", s.c("caddy")); return err }

// sql asks its database.
func (s *server) sql(q string) (string, error) {
	return docker("", "exec", s.c("pg"), "psql", "-U", "postgres", "-d", "hearth", "-Atqc", q)
}

// backup keeps its database, restore puts it back, as after a lost disk:
// the cache is empty and everybody signs in again. The server tells that it
// was put back by a value it renews every half a minute, so the backup is
// left to become older than that, as every real one is.
func (s *server) backup() error {
	_, err := docker("", "exec", s.c("pg"), "pg_dump", "-U", "postgres", "-Fc", "-f", "/backup/hearth.dump", "hearth")
	return err
}

func (s *server) restore() error {
	const value = "SELECT value FROM sync_lineage"
	was, err := s.sql(value)
	if err != nil {
		return err
	}
	if err := within(2*time.Minute, s.name+" renews its value", func() bool { now, err := s.sql(value); return err == nil && now != was }); err != nil {
		return err
	}
	if err := s.stop(); err != nil {
		return err
	}
	for _, c := range [][]string{{s.c("kv"), "valkey-cli", "flushall"}, {s.c("pg"), "dropdb", "-U", "postgres", "--force", "hearth"}, {s.c("pg"), "createdb", "-U", "postgres", "hearth"},
		{s.c("pg"), "pg_restore", "-U", "postgres", "-d", "hearth", "/backup/hearth.dump"}} {
		if _, err := docker("", append([]string{"exec"}, c...)...); err != nil {
			return err
		}
	}
	if err := s.up(); err != nil {
		return err
	}
	return s.signinAll()
}

func (s *server) signinAll() error {
	for _, p := range s.people {
		if err := p.signin(); err != nil {
			return err
		}
	}
	return nil
}

// transport reaches the servers by their names, from this machine.
func (b *bed) transport() *http.Transport {
	return &http.Transport{TLSClientConfig: &tls.Config{RootCAs: b.roots}, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(addr)
		for _, s := range b.servers {
			if s.host == host {
				addr = "127.0.0.1:" + s.port
			}
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
}

// person is an account with a browser signed in to it.
type person struct {
	s    *server
	name string
	id   int64
	hc   *http.Client
	csrf string
	talk talktest.Person // their Talk keys
}

func (p *person) at() string { return p.name + "@" + p.s.host }

// account makes one, not signed in anywhere yet.
func (s *server) account(name, display string, flags ...string) error {
	args := append([]string{"exec", "-i", s.c("app"), "/bin/fedbed/hearth", "user", "create", "--username", name, "--display-name", display}, flags...)
	_, err := docker(password+"\n", args...)
	return err
}

// person makes an account and signs it in.
func (s *server) person(name, display string, flags ...string) (*person, error) {
	if err := s.account(name, display, flags...); err != nil {
		return nil, err
	}
	id, err := s.sql("SELECT id FROM users WHERE username = '" + name + "'")
	if err != nil {
		return nil, err
	}
	p := &person{s: s, name: name}
	p.id, _ = strconv.ParseInt(id, 10, 64)
	s.people[name] = p
	if err := p.signin(); err != nil {
		return nil, err
	}
	p.talk = talktest.NewPerson(p.id)
	unlock := make([]byte, 32)
	_, _ = rand.Read(unlock)
	_, err = p.call(200, "POST", "/talk/keys", map[string]any{"public": p.talk.Public, "sealed": talktest.SealedIdentity(1), "unlock": unlock})
	return p, err
}

func (p *person) signin() error {
	jar, _ := cookiejar.New(nil)
	p.hc, p.csrf = &http.Client{Jar: jar, Transport: p.s.b.transport(), Timeout: 10 * time.Minute}, ""
	_, err := p.call(200, "POST", "/auth/signin", map[string]string{"login": p.name, "password": password})
	return err
}

// raw sends a request; the caller closes the answer's body.
func (p *person) raw(method, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequest(method, "https://"+p.s.host+"/api/v1"+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Origin", "https://"+p.s.host)
	req.Header.Set("X-CSRF-Token", p.csrf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return p.hc.Do(req)
}

// answer is what the API said.
type answer struct {
	status int
	body   map[string]any
	raw    string
}

func (a answer) id() int64    { f, _ := a.body["id"].(float64); return int64(f) }
func (a answer) code() string { c, _ := a.body["code"].(string); return c }
func (a answer) list(key string) []map[string]any {
	var out []map[string]any
	all, _ := a.body[key].([]any)
	for _, v := range all {
		out = append(out, v.(map[string]any))
	}
	return out
}

func (p *person) do(method, path string, body any) (answer, error) {
	var rd io.Reader
	if b, ok := body.(string); ok {
		rd = strings.NewReader(b)
	} else if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	res, err := p.raw(method, path, rd)
	if err != nil {
		return answer{}, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	a := answer{status: res.StatusCode, raw: string(raw)}
	_ = json.Unmarshal(raw, &a.body)
	if tok, _ := a.body["csrf"].(string); tok != "" {
		p.csrf = tok
	}
	return a, err
}

// call is do that has to be answered with want.
func (p *person) call(want int, method, path string, body any) (answer, error) {
	a, err := p.do(method, path, body)
	if err == nil && a.status != want {
		err = fmt.Errorf("%s: %s %s answered %d, not %d: %.300s", p.at(), method, path, a.status, want, a.raw)
	}
	return a, err
}

func q(s string) string { return url.QueryEscape(s) }

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// within waits for something.
func within(d time.Duration, what string, ok func() bool) error {
	for end := time.Now().Add(d); !ok(); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(end) {
			return fmt.Errorf("not within %v: %s", d, what)
		}
	}
	return nil
}

// message is a written one for a Standard chat.
func (p *person) message(room int64, text string) map[string]any {
	words, _ := json.Marshal(text)
	return p.payload(room, `{"v":1,"text":`+string(words)+`}`)
}

func (p *person) payload(room int64, payload string) map[string]any {
	client := make([]byte, 16)
	_, _ = rand.Read(client)
	return map[string]any{"body": talk.PlainMessage(talk.Head{Kind: talk.KindMessage, Room: room, Sender: p.id, Client: client}, []byte(payload))}
}

func (p *person) say(room int64, text string) error {
	_, err := p.call(200, "POST", "/talk/rooms/"+itoa(room)+"/messages", p.message(room, text))
	return err
}

// chat is the texts of a chat as the person's server has them, in order.
func (p *person) chat(room int64) ([]string, error) {
	out, err := p.s.sql("SELECT encode(body, 'hex') FROM talk_messages WHERE kind = 1 AND room_id = " + itoa(room) + " ORDER BY seq")
	if err != nil || out == "" {
		return nil, err
	}
	var texts []string
	for _, line := range strings.Split(out, "\n") {
		raw, _ := hex.DecodeString(line)
		pl, _ := talk.ParsePlain(raw)
		var m struct{ Text string }
		_ = json.Unmarshal(pl.Payload, &m)
		texts = append(texts, m.Text)
	}
	return texts, nil
}

// has waits until the person's server has a message, and says how long it
// took.
func (p *person) has(room int64, text string, d time.Duration) (time.Duration, error) {
	start := time.Now()
	var last []string
	err := within(d, p.at()+" has the message "+strconv.Quote(text), func() bool {
		last, _ = p.chat(room)
		for _, t := range last {
			if t == text {
				return true
			}
		}
		return false
	})
	if err != nil {
		err = fmt.Errorf("%w; it has %d, the last %q", err, len(last), last[max(0, len(last)-3):])
	}
	return time.Since(start).Round(100 * time.Millisecond), err
}
