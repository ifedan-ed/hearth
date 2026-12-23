package push

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// testKey is a fresh P-256 key as Apple's .p8 files hold it (PKCS#8 PEM).
func testKey(t *testing.T) (*ecdsa.PrivateKey, string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return k, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// fakeApple is Apple's push service over HTTP/2 with TLS: it checks the
// provider token and headers, keeps what it got, and answers as told.
type fakeApple struct {
	t      *testing.T
	pub    *ecdsa.PublicKey
	mu     sync.Mutex
	got    []map[string]any
	header []http.Header
	paths  []string
	tokens []string
	answer func(device string) (int, string)
}

func (f *fakeApple) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.ProtoMajor != 2 {
		f.t.Errorf("APNs needs HTTP/2, got %s", r.Proto)
	}
	tok := strings.TrimPrefix(r.Header.Get("authorization"), "bearer ")
	parsed, err := jwt.Parse(tok, func(*jwt.Token) (any, error) { return f.pub, nil }, jwt.WithValidMethods([]string{"ES256"}))
	if err != nil || parsed.Header["kid"] != "KEY123" {
		f.t.Errorf("bad provider token: %v %v", err, parsed)
	}
	if c, _ := parsed.Claims.(jwt.MapClaims); c["iss"] != "TEAM123" {
		f.t.Errorf("issuer: %v", c)
	}
	// Notifications go to the app's topic as alerts; calls to the Talk
	// app's VoIP topic as voip pushes.
	// Talk's new messages to Talk's own topic as alerts, their reading as
	// background pushes.
	alert := r.Header.Get("apns-topic") == "com.example.app" && r.Header.Get("apns-push-type") == "alert"
	voip := r.Header.Get("apns-topic") == "com.example.talk.voip" && r.Header.Get("apns-push-type") == "voip"
	talk := r.Header.Get("apns-topic") == "com.example.talk" &&
		(r.Header.Get("apns-push-type") == "alert" || r.Header.Get("apns-push-type") == "background")
	if !alert && !voip && !talk {
		f.t.Errorf("headers: %v", r.Header)
	}
	var body map[string]any
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &body)
	device := strings.TrimPrefix(r.URL.Path, "/3/device/")
	f.mu.Lock()
	f.got, f.paths, f.tokens = append(f.got, body), append(f.paths, device), append(f.tokens, tok)
	f.header = append(f.header, r.Header.Clone())
	f.mu.Unlock()
	status, reason := f.answer(device)
	w.WriteHeader(status)
	if reason != "" {
		_, _ = w.Write([]byte(`{"reason":"` + reason + `"}`))
	}
}

func newFakeApple(t *testing.T) (*APNs, *fakeApple) {
	k, pemKey := testKey(t)
	f := &fakeApple{t: t, pub: &k.PublicKey, answer: func(string) (int, string) { return 200, "" }}
	srv := httptest.NewUnstartedServer(f)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	a, err := NewAPNs(APNsConfig{Key: pemKey, KeyID: "KEY123", TeamID: "TEAM123", Topic: "com.example.app",
		VoIPTopic: "com.example.talk.voip"})
	if err != nil {
		t.Fatal(err)
	}
	a.client = srv.Client()
	a.hosts = map[string]string{EnvProduction: srv.URL, EnvDevelopment: srv.URL}
	return a, f
}

func TestAPNsSends(t *testing.T) {
	a, f := newFakeApple(t)
	m := Message{Title: "Hearth", Body: "Ada shared Plans", ID: 7, Kind: "share", Link: "/files?path=/Plans", Badge: 3}
	if err := a.Send(t.Context(), EnvProduction, "abcd", m); err != nil {
		t.Fatal(err)
	}
	if f.paths[0] != "abcd" {
		t.Fatal(f.paths)
	}
	aps := f.got[0]["aps"].(map[string]any)
	alert := aps["alert"].(map[string]any)
	if alert["title"] != "Hearth" || alert["body"] != "Ada shared Plans" || aps["badge"] != 3.0 || aps["thread-id"] != "share" ||
		aps["category"] != "bell" ||
		f.got[0]["link"] != "/files?path=/Plans" || f.got[0]["id"] != 7.0 {
		t.Fatalf("payload: %v", f.got[0])
	}
	// A push that is no notification of the bell (the test push) is plain.
	_ = a.Send(t.Context(), EnvProduction, "abcd", Message{Title: "Hearth", Body: "Test"})
	if plain := f.got[1]["aps"].(map[string]any); plain["category"] != nil {
		t.Fatalf("test push: %v", plain)
	}
	// The provider token is reused, not signed for every push...
	_ = a.Send(t.Context(), EnvProduction, "abcd", m)
	if f.tokens[0] != f.tokens[1] {
		t.Fatal("token signed again within its life")
	}
	// ...and renewed once it is old.
	now := time.Now()
	a.now = func() time.Time { return now.Add(jwtLife + time.Minute) }
	_ = a.Send(t.Context(), EnvProduction, "abcd", m)
	if f.tokens[3] == f.tokens[2] {
		t.Fatal("old token kept")
	}
}

func TestAPNsDeadTokens(t *testing.T) {
	a, f := newFakeApple(t)
	f.answer = func(d string) (int, string) {
		switch d {
		case "gone":
			return 410, "Unregistered"
		case "bad":
			return 400, "BadDeviceToken"
		case "expired":
			return 403, "ExpiredProviderToken"
		}
		return 500, "InternalServerError"
	}
	for _, d := range []string{"gone", "bad"} {
		if err := a.Send(t.Context(), EnvProduction, d, Message{}); !errors.Is(err, ErrUnregistered) {
			t.Fatalf("%s: %v", d, err)
		}
	}
	// A refused provider token is no dead device; the next push signs a
	// new token.
	if err := a.Send(t.Context(), EnvProduction, "expired", Message{}); err == nil || errors.Is(err, ErrUnregistered) {
		t.Fatal(err)
	}
	if a.jwt != "" {
		t.Fatal("refused provider token kept")
	}
	if err := a.Send(t.Context(), EnvProduction, "other", Message{}); err == nil || errors.Is(err, ErrUnregistered) {
		t.Fatal(err)
	}
	if err := a.Send(t.Context(), "staging", "x", Message{}); err == nil {
		t.Fatal("unknown environment accepted")
	}
}

func TestAPNsRefusesBadKeys(t *testing.T) {
	if _, err := NewAPNs(APNsConfig{Key: "not a key"}); err == nil {
		t.Fatal("accepted text")
	}
}
