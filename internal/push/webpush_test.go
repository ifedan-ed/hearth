package push

// Web Push held to its RFCs and to a stand-in push service: the encryption
// against RFC 8291's worked example (Appendix A), both ways; the VAPID
// token checked as a push service checks it; the endpoint rule; the key
// pair's checks; and a send end to end, the stand-in decrypting what it
// was sent as a browser would, and answering what a push service answers.

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// RFC 8291 Appendix A.
const (
	rfcPlaintext = "When I grow up, I want to be a watermelon"
	rfcASPrivate = "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"
	rfcUAPrivate = "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"
	rfcUAPublic  = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	rfcAuth      = "BTBZMqHH6r4Tts7J_aSIgg"
	rfcSalt      = "DGv6ra1nlYgDCS1FRnbzlw"
	rfcBody      = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
)

func mustB64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := b64(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// decrypt is the browser's side (RFC 8291 section 3.4 read backwards),
// written apart from encrypt so the two check each other.
func decrypt(t *testing.T, body []byte, uaPrivate *ecdh.PrivateKey, authSecret []byte) []byte {
	t.Helper()
	if len(body) < 21 {
		t.Fatalf("body of %d bytes", len(body))
	}
	salt, rs, idlen := body[:16], binary.BigEndian.Uint32(body[16:20]), int(body[20])
	if rs != 4096 || idlen != 65 {
		t.Fatalf("header rs=%d idlen=%d", rs, idlen)
	}
	asPublic := body[21 : 21+idlen]
	as, err := ecdh.P256().NewPublicKey(asPublic)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := uaPrivate.ECDH(as)
	if err != nil {
		t.Fatal(err)
	}
	prkKey, _ := hkdf.Extract(sha256.New, shared, authSecret)
	ikm, _ := hkdf.Expand(sha256.New, prkKey, "WebPush: info\x00"+string(uaPrivate.PublicKey().Bytes())+string(asPublic), 32)
	prk, _ := hkdf.Extract(sha256.New, ikm, salt)
	cek, _ := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, body[21+idlen:], nil)
	if err != nil {
		t.Fatalf("does not decrypt: %v", err)
	}
	// The last record ends in 0x02, then any zero padding.
	end := bytes.LastIndexByte(plain, 0x02)
	if end < 0 || len(bytes.Trim(plain[end+1:], "\x00")) != 0 {
		t.Fatal("no last-record delimiter")
	}
	return plain[:end]
}

func TestEncryptionIsRFC8291sExample(t *testing.T) {
	ua, err := ecdh.P256().NewPrivateKey(mustB64(t, rfcUAPrivate))
	if err != nil {
		t.Fatal(err)
	}
	if got := base64.RawURLEncoding.EncodeToString(ua.PublicKey().Bytes()); got != rfcUAPublic {
		t.Fatalf("the example's browser key: %s", got)
	}
	if got := decrypt(t, mustB64(t, rfcBody), ua, mustB64(t, rfcAuth)); string(got) != rfcPlaintext {
		t.Fatalf("the RFC's body decrypts to %q", got)
	}
	as, err := ecdh.P256().NewPrivateKey(mustB64(t, rfcASPrivate))
	if err != nil {
		t.Fatal(err)
	}
	body, err := encrypt([]byte(rfcPlaintext), mustB64(t, rfcUAPublic), mustB64(t, rfcAuth), as, mustB64(t, rfcSalt))
	if err != nil {
		t.Fatal(err)
	}
	if got := base64.RawURLEncoding.EncodeToString(body); got != rfcBody {
		t.Fatalf("body\n got %s\nwant %s", got, rfcBody)
	}
}

func TestEncryptionRefusesWhatCannotBeSent(t *testing.T) {
	as, _ := ecdh.P256().GenerateKey(rand.Reader)
	salt := make([]byte, 16)
	if _, err := encrypt(make([]byte, maxPlaintext+1), mustB64(t, rfcUAPublic), mustB64(t, rfcAuth), as, salt); err == nil {
		t.Error("a message over the push services' size was encrypted")
	}
	if _, err := encrypt([]byte("x"), []byte{4, 1, 2}, mustB64(t, rfcAuth), as, salt); err == nil {
		t.Error("a key that is not a P-256 point was used")
	}
	if _, err := encrypt([]byte("x"), mustB64(t, rfcUAPublic), []byte("short"), as, salt); err == nil {
		t.Error("an auth secret that is not 16 bytes was used")
	}
}

// vapidPair is a fresh VAPID key pair as the settings hold it.
func vapidPair(t *testing.T) (pub, priv string, k *ecdsa.PrivateKey) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := k.PublicKey.Bytes()
	d, _ := k.Bytes()
	return base64.RawURLEncoding.EncodeToString(p), base64.RawURLEncoding.EncodeToString(d), k
}

func TestWebKeysAreChecked(t *testing.T) {
	pub, priv, _ := vapidPair(t)
	other, _, _ := vapidPair(t)
	good := WebConfig{PublicKey: pub, PrivateKey: priv, Subject: "https://hearth.example"}
	if _, err := NewWeb(good); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]WebConfig{
		"another pair's public key": {PublicKey: other, PrivateKey: priv, Subject: "https://hearth.example"},
		"not a key":                 {PublicKey: "abc", PrivateKey: priv, Subject: "https://hearth.example"},
		"not a private key":         {PublicKey: pub, PrivateKey: "abc", Subject: "https://hearth.example"},
		"no subject":                {PublicKey: pub, PrivateKey: priv},
		"subject not an address":    {PublicKey: pub, PrivateKey: priv, Subject: "hearth"},
		"test service not http":     {PublicKey: pub, PrivateKey: priv, Subject: "mailto:a@b.example", TestService: "https://127.0.0.1:1"},
		"test service with a path":  {PublicKey: pub, PrivateKey: priv, Subject: "mailto:a@b.example", TestService: "http://127.0.0.1:1/x"},
	} {
		if _, err := NewWeb(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestOnlyBrowserPushServicesAreEndpoints(t *testing.T) {
	pub, priv, _ := vapidPair(t)
	w, err := NewWeb(WebConfig{PublicKey: pub, PrivateKey: priv, Subject: "https://hearth.example"})
	if err != nil {
		t.Fatal(err)
	}
	for endpoint, ok := range map[string]bool{
		"https://fcm.googleapis.com/fcm/send/abc":                true,
		"https://updates.push.services.mozilla.com/wpush/v2/abc": true,
		"https://wns2-par02p.notify.windows.com/w/?token=abc":    true,
		"https://web.push.apple.com/QGuQyavXutnMH":               true,
		"https://fcm.googleapis.com:443/fcm/send/abc":            true,
		"http://fcm.googleapis.com/fcm/send/abc":                 false, // not https
		"https://fcm.googleapis.com:8443/x":                      false, // another port
		"https://evil.example/fcm.googleapis.com":                false,
		"https://fcm.googleapis.com.evil.example/x":              false,
		"https://notfcm.googleapis.com/x":                        false, // not a subdomain
		"https://user@fcm.googleapis.com/x":                      false,
		"https://10.0.0.1/x":                                     false,
		"http://127.0.0.1:9000/x":                                false, // the tests' stand-in, not set here
		"fcm.googleapis.com/fcm/send/abc":                        false,
	} {
		_, err := w.checkEndpoint(endpoint)
		if (err == nil) != ok {
			t.Errorf("%s: allowed %v, want %v", endpoint, err == nil, ok)
		}
	}
}

// browser is a subscribed browser: its keys as a subscription gives them.
type browser struct {
	key    *ecdh.PrivateKey
	auth   []byte
	p256dh string
	secret string
}

func newBrowser(t *testing.T) browser {
	t.Helper()
	k, _ := ecdh.P256().GenerateKey(rand.Reader)
	a := make([]byte, 16)
	_, _ = rand.Read(a)
	return browser{key: k, auth: a, p256dh: base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()),
		secret: base64.RawURLEncoding.EncodeToString(a)}
}

// pushService is a stand-in push service on plain HTTP (allowed as
// WebConfig.TestService): it records each request and answers the status
// its path names (/ok, /gone, /missing, /busy, /redirect; anything else
// 201).
type pushService struct {
	*httptest.Server
	mu   sync.Mutex
	got  []*http.Request
	body [][]byte
}

func newPushService(t *testing.T) *pushService {
	p := &pushService{}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.got = append(p.got, r)
		p.body = append(p.body, b)
		p.mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/gone"):
			w.WriteHeader(http.StatusGone)
		case strings.HasSuffix(r.URL.Path, "/missing"):
			w.WriteHeader(http.StatusNotFound)
		case strings.HasSuffix(r.URL.Path, "/busy"):
			w.WriteHeader(http.StatusTooManyRequests)
		case strings.HasSuffix(r.URL.Path, "/redirect"):
			http.Redirect(w, r, "/ok", http.StatusTemporaryRedirect)
		default:
			w.WriteHeader(http.StatusCreated)
		}
	}))
	t.Cleanup(p.Close)
	return p
}

// sent is what the stand-in got so far: the requests and their bodies.
func (p *pushService) sent() ([]*http.Request, [][]byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]*http.Request(nil), p.got...), append([][]byte(nil), p.body...)
}

// checkVAPID is what a push service does with the Authorization header:
// the key is ours, the token signed by it, for this origin, not expired.
func checkVAPID(t *testing.T, header, pub string, k *ecdsa.PrivateKey, origin string, now time.Time) {
	t.Helper()
	token, key, ok := strings.Cut(strings.TrimPrefix(header, "vapid t="), ", k=")
	if !strings.HasPrefix(header, "vapid t=") || !ok || key != pub {
		t.Fatalf("Authorization %q", header)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token %q", token)
	}
	sig := mustB64(t, parts[2])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(sig) != 64 || !ecdsa.Verify(&k.PublicKey, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("the token's signature does not verify with the public key")
	}
	var head, claims map[string]any
	_ = json.Unmarshal(mustB64(t, parts[0]), &head)
	_ = json.Unmarshal(mustB64(t, parts[1]), &claims)
	if head["alg"] != "ES256" || head["typ"] != "JWT" {
		t.Fatalf("header %v", head)
	}
	exp := int64(claims["exp"].(float64))
	if claims["aud"] != origin || claims["sub"] != "https://hearth.example" || exp <= now.Unix() || exp > now.Add(24*time.Hour).Unix() {
		t.Fatalf("claims %v", claims)
	}
}

// standIn is a Web aimed at a stand-in push service.
func standIn(t *testing.T) (*Web, *pushService, string, *ecdsa.PrivateKey) {
	t.Helper()
	svc := newPushService(t)
	pub, priv, k := vapidPair(t)
	w, err := NewWeb(WebConfig{PublicKey: pub, PrivateKey: priv, Subject: "https://hearth.example", TestService: svc.URL})
	if err != nil {
		t.Fatal(err)
	}
	return w, svc, pub, k
}

func TestSendingToABrowser(t *testing.T) {
	ctx := context.Background()
	w, svc, pub, k := standIn(t)
	now := time.Date(2026, 12, 11, 6, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return now }
	b := newBrowser(t)
	payload := []byte(`{"kind":"mail","title":"Ada","tag":"hearth-mail:1:x","url":"/mail"}`)
	if err := w.Send(ctx, svc.URL+"/ok", b.p256dh, b.secret, payload, webSend{ttl: 24 * time.Hour, urgency: "normal"}); err != nil {
		t.Fatal(err)
	}
	if err := w.Send(ctx, svc.URL+"/ok", b.p256dh, b.secret, payload, webSend{ttl: 30 * time.Second, urgency: "high", topic: "call7"}); err != nil {
		t.Fatal(err)
	}
	got, bodies := svc.sent()
	for h, want := range map[string]string{"Content-Encoding": "aes128gcm", "Content-Type": "application/octet-stream",
		"TTL": "86400", "Urgency": "normal", "Topic": ""} {
		if got[0].Header.Get(h) != want {
			t.Errorf("%s: %q", h, got[0].Header.Get(h))
		}
	}
	if got[1].Header.Get("TTL") != "30" || got[1].Header.Get("Urgency") != "high" || got[1].Header.Get("Topic") != "call7" {
		t.Errorf("a call's headers: %v", got[1].Header)
	}
	checkVAPID(t, got[0].Header.Get("Authorization"), pub, k, svc.URL, now)
	if plain := decrypt(t, bodies[0], b.key, b.auth); !bytes.Equal(plain, payload) {
		t.Fatalf("the browser reads %q", plain)
	}
	// Each message has its own sender key and salt.
	if bytes.Equal(bodies[0][:16], bodies[1][:16]) || bytes.Equal(bodies[0][21:86], bodies[1][21:86]) {
		t.Fatal("salt or sender key reused")
	}

	// Gone (404, 410) is ErrUnregistered; anything else an error of its
	// own; a redirect is not followed.
	for path, gone := range map[string]bool{"/gone": true, "/missing": true, "/busy": false, "/redirect": false} {
		err := w.Send(ctx, svc.URL+path, b.p256dh, b.secret, payload, webSend{ttl: time.Hour, urgency: "normal"})
		if err == nil || errors.Is(err, ErrUnregistered) != gone {
			t.Errorf("%s: %v", path, err)
		}
	}
	if got, _ := svc.sent(); len(got) != 6 {
		t.Errorf("%d requests: a redirect was followed", len(got))
	}
	// An address that is no push service is never posted to.
	if err := w.Send(ctx, "https://169.254.169.254/latest", b.p256dh, b.secret, payload, webSend{ttl: time.Hour, urgency: "normal"}); !errors.Is(err, ErrUnregistered) {
		t.Errorf("an address that is no push service: %v", err)
	}
}
