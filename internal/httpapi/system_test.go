package httpapi_test

import (
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"

	"hearth/internal/config"
)

// testMailServer is a throwaway SMTP server in the test: it takes any
// sign-in, refuses nobody@hearth.test as an unknown mailbox, and keeps
// what it was given.
type testMailServer struct {
	mu   sync.Mutex
	msgs []string
}

func (s *testMailServer) NewSession(*smtp.Conn) (smtp.Session, error) {
	return &testMailSession{s: s}, nil
}

type testMailSession struct{ s *testMailServer }

func (*testMailSession) AuthMechanisms() []string { return []string{sasl.Plain} }
func (*testMailSession) Auth(string) (sasl.Server, error) {
	return sasl.NewPlainServer(func(string, string, string) error { return nil }), nil
}
func (*testMailSession) Mail(string, *smtp.MailOptions) error { return nil }
func (*testMailSession) Rcpt(to string, _ *smtp.RcptOptions) error {
	if to == "nobody@hearth.test" {
		return &smtp.SMTPError{Code: 550, EnhancedCode: smtp.EnhancedCode{5, 1, 1}, Message: "No such mailbox here"}
	}
	return nil
}
func (m *testMailSession) Data(r io.Reader) error {
	b, err := io.ReadAll(r)
	m.s.mu.Lock()
	m.s.msgs = append(m.s.msgs, string(b))
	m.s.mu.Unlock()
	return err
}
func (*testMailSession) Reset()        {}
func (*testMailSession) Logout() error { return nil }

func startTestMail(t *testing.T) (*testMailServer, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	box := &testMailServer{}
	srv := smtp.NewServer(box)
	srv.Domain, srv.AllowInsecureAuth = "mail.hearth.test", true
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { srv.Close() })
	return box, ln.Addr().(*net.TCPAddr).Port
}

// Administration, System and Mail server are admins' only; the page has
// this process's sample once it has sampled.
func TestAdminSystem(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Role = config.RoleAll })
	e.user("root", true, "user")
	e.user("ada", false, "user")
	admin, ada := e.client(), e.client()
	must(t, admin.signin("root", pw), 200)
	must(t, ada.signin("ada", pw), 200)
	for _, p := range []string{"/api/v1/admin/system", "/api/v1/admin/mail-server"} {
		must(t, ada.do("GET", p, nil), 403)
	}
	must(t, ada.do("POST", "/api/v1/admin/mail-server/test", map[string]string{"to": "ada@hearth.test"}), 403)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.app.System.Run(ctx) // its first sample at once
	var v map[string]any
	// The page is read again at most every 5 s (sysinfo overviewEvery).
	for start := time.Now(); time.Since(start) < 12*time.Second; time.Sleep(500 * time.Millisecond) {
		v = must(t, admin.do("GET", "/api/v1/admin/system", nil), 200).body
		if ps, _ := v["processes"].([]any); len(ps) == 1 {
			break
		}
	}
	ps, _ := v["processes"].([]any)
	if len(ps) != 1 {
		t.Fatalf("no sample: %v", v)
	}
	s := ps[0].(map[string]any)["sample"].(map[string]any)
	if s["role"] != "all" || s["serves"] != true || s["goroutines"].(float64) <= 0 {
		t.Fatalf("sample %v", s)
	}
	for _, k := range []string{"database", "valkey", "lanes", "services", "people", "totals"} {
		if v[k] == nil {
			t.Fatalf("%s missing: %v", k, v)
		}
	}
	if m, _ := v["services"].([]any); len(m) == 0 || m[len(m)-1].(map[string]any)["name"] != "Mail server" || m[len(m)-1].(map[string]any)["state"] != "off" {
		t.Fatalf("services %v", v["services"])
	}
	// Mail off: the settings say so and the test is refused.
	if r := must(t, admin.do("GET", "/api/v1/admin/mail-server", nil), 200); r.body["configured"] != false {
		t.Fatalf("mail off: %v", r.body)
	}
	if r := must(t, admin.do("POST", "/api/v1/admin/mail-server/test", map[string]string{"to": "root@hearth.test"}), 503); r.code() != "mail_off" {
		t.Fatalf("test with mail off: %v", r.body)
	}
}

// The test message through a mail server: the settings shown with the
// password only as set, the server's own answers, taken or refused, and
// no message to a placeholder address.
func TestAdminMailServerTest(t *testing.T) {
	box, port := startTestMail(t)
	e := newEnv(t, func(c *config.Config) {
		c.Mail = config.Mail{Host: "127.0.0.1", Port: port, TLS: "none", Username: "noreply", Password: "a-secret-word", From: "noreply@hearth.test", FromName: "Hearth"}
	})
	e.user("root", true, "user")
	admin := e.client()
	must(t, admin.signin("root", pw), 200)

	r := must(t, admin.do("GET", "/api/v1/admin/mail-server", nil), 200)
	set := r.body["settings"].(map[string]any)
	if r.body["configured"] != true || set["host"] != "127.0.0.1" || set["port"] != float64(port) || set["tls"] != "none" ||
		set["username"] != "noreply" || set["password"] != true || set["from"] != "noreply@hearth.test" {
		t.Fatalf("settings %v", r.body)
	}
	if strings.Contains(string(r.raw), "a-secret-word") {
		t.Fatal("the password was sent")
	}

	a := must(t, admin.do("POST", "/api/v1/admin/mail-server/test", map[string]string{"to": "root@hearth.test"}), 200).body
	if a["sent"] != true || !strings.HasPrefix(a["reply"].(string), "250 ") {
		t.Fatalf("taken: %v", a)
	}
	box.mu.Lock()
	got := strings.Join(box.msgs, "")
	box.mu.Unlock()
	if !strings.Contains(got, "Subject: Test mail from") || !strings.Contains(got, "To: <root@hearth.test>") {
		t.Fatalf("the message: %q", got)
	}

	a = must(t, admin.do("POST", "/api/v1/admin/mail-server/test", map[string]string{"to": "nobody@hearth.test"}), 200).body
	if a["sent"] != false || a["code"] != float64(550) || !strings.Contains(a["error"].(string), "rcpt: 550 5.1.1 No such mailbox here") {
		t.Fatalf("refused: %v", a)
	}
	if r := must(t, admin.do("POST", "/api/v1/admin/mail-server/test", map[string]string{"to": "someone@example.com"}), 400); r.code() != "placeholder_address" {
		t.Fatalf("placeholder: %v", r.body)
	}
	box.mu.Lock()
	n := len(box.msgs)
	box.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d messages kept, want the one taken", n)
	}

	// The mail server's reachability on the System page: it answers.
	v := must(t, admin.do("GET", "/api/v1/admin/system", nil), 200).body
	for _, c := range v["services"].([]any) {
		if c := c.(map[string]any); c["name"] == "Mail server" && c["state"] != "ok" {
			t.Fatalf("mail server %v", c)
		}
	}
}
