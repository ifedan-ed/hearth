package push

// Web Push from Hearth to a browser: the message encrypted for that
// browser alone (RFC 8291, the "aes128gcm" content coding of RFC 8188) and
// the request signed with the server's VAPID key (RFC 8292), posted to the
// push service the browser chose (RFC 8030: Google's for Chrome and Edge
// on Android, Mozilla's for Firefox, Apple's for Safari, Microsoft's for
// Edge on Windows). The browser hands the message to Hearth's service
// worker (web/public/sw.js), which shows it.
//
// The standard library and no package, as another app does it: the whole of it
// is an ECDH, two HKDFs, one AES-GCM seal and one ES256 signature, all in
// Go's crypto; a dependency would be more code to trust than this file.
// webpush_test.go holds it to RFC 8291's own worked example.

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
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// recordSize is the one record's size the body declares (RFC 8188's rs).
// A notification is far smaller, so a message is always one record.
const recordSize = 4096

// maxPlaintext is the most a message may hold: push services take 4096
// bytes of body, less the header (86), the AES-GCM tag (16) and the
// delimiter (1).
const maxPlaintext = 3993

// encrypt is RFC 8291 section 3.4 for one message to one browser. uaPublic
// and authSecret are the subscription's p256dh and auth; asPrivate and salt
// are fresh for every message (passed in only so the RFC's example can be
// reproduced).
func encrypt(plaintext, uaPublic, authSecret []byte, asPrivate *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	if len(plaintext) > maxPlaintext {
		return nil, fmt.Errorf("message of %d bytes is over the %d a push service takes", len(plaintext), maxPlaintext)
	}
	ua, err := ecdh.P256().NewPublicKey(uaPublic)
	if err != nil {
		return nil, fmt.Errorf("subscription key: %w", err)
	}
	if len(authSecret) != 16 {
		return nil, fmt.Errorf("subscription auth secret is %d bytes, not 16", len(authSecret))
	}
	shared, err := asPrivate.ECDH(ua)
	if err != nil {
		return nil, err
	}
	asPublic := asPrivate.PublicKey().Bytes()
	// IKM: the shared secret bound to the browser's auth secret and both keys.
	prkKey, err := hkdf.Extract(sha256.New, shared, authSecret)
	if err != nil {
		return nil, err
	}
	ikm, err := hkdf.Expand(sha256.New, prkKey, "WebPush: info\x00"+string(uaPublic)+string(asPublic), 32)
	if err != nil {
		return nil, err
	}
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	// One record, the last: the content then the delimiter 0x02, no padding.
	record := append(append(make([]byte, 0, len(plaintext)+1), plaintext...), 0x02)
	// The header: salt, record size, the sender's key with its length.
	body := make([]byte, 0, 16+4+1+len(asPublic)+len(record)+gcm.Overhead())
	body = append(body, salt...)
	body = binary.BigEndian.AppendUint32(body, recordSize)
	body = append(body, byte(len(asPublic)))
	body = append(body, asPublic...)
	return gcm.Seal(body, nonce, record, nil), nil
}

// vapidToken is the Authorization header's JWT for one push service (its
// origin is the audience), valid 12 hours (RFC 8292 allows up to 24).
func vapidToken(signer *ecdsa.PrivateKey, audience, subject string, now time.Time) (string, error) {
	enc := base64.RawURLEncoding
	head := enc.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`))
	claims, err := json.Marshal(map[string]any{"aud": audience, "exp": now.Add(12 * time.Hour).Unix(), "sub": subject})
	if err != nil {
		return "", err
	}
	unsigned := head + "." + enc.EncodeToString(claims)
	digest := sha256.Sum256([]byte(unsigned))
	r, s, err := ecdsa.Sign(rand.Reader, signer, digest[:])
	if err != nil {
		return "", err
	}
	// JWS's ES256 signature is r and s, 32 bytes each, not ASN.1.
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return unsigned + "." + enc.EncodeToString(sig), nil
}

// pushHosts are the push services a subscription's endpoint may name (and
// their subdomains). Hearth posts to the endpoint a browser handed over,
// so without this anyone signed in could make the server post wherever
// they liked (an address inside the network). Every browser that can
// subscribe uses one of these.
var pushHosts = []string{
	"fcm.googleapis.com",        // Chrome, Edge on Android, Opera, Brave, Samsung
	"push.services.mozilla.com", // Firefox (updates.push.services.mozilla.com)
	"notify.windows.com",        // Edge on Windows (*.notify.windows.com)
	"push.apple.com",            // Safari (web.push.apple.com)
}

// errEndpoint is an endpoint that is not one of the push services.
var errEndpoint = errors.New("not a browser push service's address")

// WebConfig is the server's VAPID key pair and contact (config.Push), and
// TestService, an origin the browser tests' stand-in push service listens
// on (PUSH_WEB_TEST_SERVICE; empty everywhere else).
type WebConfig struct {
	PublicKey   string
	PrivateKey  string
	Subject     string
	TestService string
}

// Web sends Web Push messages.
type Web struct {
	// public is the VAPID public key as browsers take it (base64url of
	// the uncompressed point): applicationServerKey and the header's k.
	public  string
	signer  *ecdsa.PrivateKey
	subject string
	// test is WebConfig.TestService's origin, allowed beside pushHosts.
	test   string
	client *http.Client
	now    func() time.Time
}

// NewWeb checks the key pair (the two must be one pair: a mismatch would
// fail at every browser with a 403) and the subject (RFC 8292: a mailto:
// or https: address the push services can reach the sender at).
func NewWeb(c WebConfig) (*Web, error) {
	pub, err := b64(c.PublicKey)
	if err != nil || len(pub) != 65 || pub[0] != 4 {
		return nil, errors.New("PUSH_WEB_VAPID_PUBLIC_KEY is not a P-256 public key (base64url of the 65-byte uncompressed point)")
	}
	d, err := b64(c.PrivateKey)
	if err != nil {
		return nil, errors.New("PUSH_WEB_VAPID_PRIVATE_KEY is not base64url")
	}
	signer, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), d)
	if err != nil {
		return nil, errors.New("PUSH_WEB_VAPID_PRIVATE_KEY is not a P-256 private key (base64url of its 32 bytes)")
	}
	derived, err := signer.PublicKey.Bytes()
	if err != nil || !bytes.Equal(derived, pub) {
		return nil, errors.New("PUSH_WEB_VAPID_PUBLIC_KEY is not the public key of PUSH_WEB_VAPID_PRIVATE_KEY: generate the two together")
	}
	if !strings.HasPrefix(c.Subject, "mailto:") && !strings.HasPrefix(c.Subject, "https://") {
		return nil, fmt.Errorf(`PUSH_WEB_VAPID_SUBJECT must be a "mailto:" or "https://" address, got %q`, c.Subject)
	}
	w := &Web{public: base64.RawURLEncoding.EncodeToString(pub), signer: signer, subject: c.Subject, now: time.Now,
		// 15 seconds: a push service answers in well under one; a hung one
		// must not hold a worker. Redirects are not followed: a push
		// service never redirects, and one that did could point anywhere.
		client: &http.Client{Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if c.TestService != "" {
		u, err := url.Parse(c.TestService)
		if err != nil || u.Scheme != "http" || u.Host == "" || u.Path != "" {
			return nil, fmt.Errorf("PUSH_WEB_TEST_SERVICE must be an http origin such as http://127.0.0.1:9000, got %q", c.TestService)
		}
		w.test = u.Scheme + "://" + u.Host
	}
	return w, nil
}

// PublicKey is the VAPID public key browsers subscribe with.
func (w *Web) PublicKey() string { return w.public }

// checkEndpoint is the endpoint as Hearth may post to it: https, port
// 443, no user name, on one of pushHosts (or the tests' stand-in).
func (w *Web) checkEndpoint(endpoint string) (*url.URL, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.User != nil {
		return nil, errEndpoint
	}
	if w.test != "" && u.Scheme+"://"+u.Host == w.test {
		return u, nil
	}
	if u.Scheme != "https" || (u.Port() != "" && u.Port() != "443") {
		return nil, errEndpoint
	}
	host := strings.ToLower(u.Hostname())
	for _, h := range pushHosts {
		if host == h || strings.HasSuffix(host, "."+h) {
			return u, nil
		}
	}
	return nil, errEndpoint
}

// webSend is how one message is sent: how long the push service keeps
// trying (TTL), how urgently it delivers (Urgency, RFC 8030 5.3: a call
// is high, anything else normal) and the Topic that replaces a message of
// the same topic still waiting (a call's end replaces its ring).
type webSend struct {
	ttl     time.Duration
	urgency string
	topic   string
}

// Send encrypts payload for one subscription and posts it. A subscription
// the push service calls gone is ErrUnregistered.
func (w *Web) Send(ctx context.Context, endpoint, p256dh, auth string, payload []byte, o webSend) error {
	u, err := w.checkEndpoint(endpoint)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnregistered, err)
	}
	uaPublic, err1 := b64(p256dh)
	secret, err2 := b64(auth)
	if err1 != nil || err2 != nil {
		return fmt.Errorf("%w: keys are not base64url", ErrUnregistered)
	}
	asPrivate, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	body, err := encrypt(payload, uaPublic, secret, asPrivate, salt)
	if err != nil {
		return err
	}
	token, err := vapidToken(w.signer, u.Scheme+"://"+u.Host, w.subject, w.now())
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", strconv.Itoa(int(o.ttl/time.Second)))
	req.Header.Set("Urgency", o.urgency)
	if o.topic != "" {
		req.Header.Set("Topic", o.topic)
	}
	req.Header.Set("Authorization", "vapid t="+token+", k="+w.public)
	res, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	switch {
	case res.StatusCode >= 200 && res.StatusCode < 300:
		return nil
	// RFC 8030 and the services' own pages: 404 and 410 both mean the
	// subscription has gone (unsubscribed, expired, the browser reset).
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone:
		return ErrUnregistered
	default:
		return fmt.Errorf("web push: %s answered %d", u.Host, res.StatusCode)
	}
}

// b64 is base64url without padding, the encoding every Web Push key and
// the VAPID token use. Padding is tolerated on reading (some tools write
// it).
func b64(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}
