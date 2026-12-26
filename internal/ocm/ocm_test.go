package ocm

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestSpecificationsExample: the signed request printed in the
// specification (Appendix B) verifies with the key printed there, and
// not with a byte of it changed. (Its made-up secret is written in two
// halves: the public copy's check takes it for a real one.)
func TestSpecificationsExample(t *testing.T) {
	key := JWK{Kty: "OKP", Crv: "Ed25519", Alg: "Ed25519", Kid: "sender.example.org#key1", X: "AzeStPAdQ-vbi6bJVxcQjBPF2I7fDZdfDZ_XZ3J4Azs"}
	q := Request{Method: "POST", Target: "/ocm/shares", Header: http.Header{
		"Content-Digest":  {"sha-256=:/Uz47cfD1HOdMTIqcWjd84iMLQ4gVJdC7ZFACf1ViqU=:"},
		"Signature-Input": {`sig1=("@method" "@target-uri" "content-digest" "content-length");created=1785060500;keyid="sender.example.org#key1";alg="ed25519";tag="ocm"`},
		"Signature":       {"sig1=:Epax4XFqvbrrDzQUAaNl+uECasEKbArgz8AlEkXspvYX2fSkQFlCkaXImZnYU898C2t0IdmbFhjR8bkN0hZgCg==:"},
	}, Body: []byte(`{
  "shareWith": "marie@receiver.example.org",
  "name": "spec.yaml",
  "providerId": "7c084226-d9a1-11e6-bf26-cec0c932ce01",
  "owner": "einstein@sender.example.org",
  "sender": "einstein@sender.example.org",
  "ownerDisplayName": "Albert Einstein",
  "senderDisplayName": "Albert Einstein",
  "shareType": "user",
  "resourceType": "file",
  "protocol": {
    "name": "multi",
    "webdav": {
      "uri": "spec.yaml",
      "sharedSecret": "` + "hfiuhworz" + `wnur98d3wjiwhr",
      "permissions": ["read", "write"]
    }
  }
}`)}
	judge := func(q Request, now int64) error {
		sig, err := q.signature()
		if err != nil {
			return err
		}
		if err := sig.check(q, time.Unix(now, 0)); err != nil {
			return err
		}
		base, err := sig.base(q, "https://receiver.example.org"+q.Target)
		if err != nil {
			return err
		}
		return key.verify(sig.alg, base, sig.value)
	}
	if err := judge(q, 1785060510); err != nil {
		t.Fatal(err)
	}
	if judge(q, 1785060500+3600) == nil || judge(q, 1785060500-3600) == nil {
		t.Error("taken an hour late, or early")
	}
	other := q
	other.Target = "/ocm/notifications"
	if judge(other, 1785060510) == nil {
		t.Error("taken at another address")
	}
	other = q
	other.Body = bytes.Replace(q.Body, []byte("marie"), []byte("maria"), 1)
	if judge(other, 1785060510) == nil {
		t.Error("taken with another body")
	}
}

// server is a Service on the network: its documents, its keys, and
// /ocm/echo, which answers what it makes of a request said to come from
// the server in the body.
func server(t *testing.T, master string) *Service {
	t.Helper()
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s := New(Config{Log: slog.Default(), Origin: srv.URL, MasterKey: []byte(master), Enabled: true, AllowInsecure: true})
	answer := func(v func() any) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(v()) }
	}
	mux.HandleFunc("GET /.well-known/ocm", answer(func() any { return s.Document(false) }))
	mux.HandleFunc("GET /ocm/jwks", answer(func() any { return s.Keys() }))
	mux.HandleFunc("POST /ocm/echo", func(w http.ResponseWriter, r *http.Request) {
		var from string
		q, err := Read(r, 1<<10, &from)
		if err != nil {
			t.Error(err)
		}
		if signed, err := s.Proven(r.Context(), q, from); err != nil {
			w.WriteHeader(http.StatusUnauthorized)
		} else if !signed {
			w.WriteHeader(http.StatusAccepted)
		}
	})
	return s
}

// TestProven: a request passes when the server it names signed it, for
// this server; not when another did, when it is not signed though its
// server signs, and not under a second signature.
func TestProven(t *testing.T) {
	ctx := context.Background()
	here, there := server(t, "one"), server(t, "two")
	if status, _, err := there.Post(ctx, here.origin, "/echo", there.Host()); err != nil || status != 200 {
		t.Fatalf("signed by the server named: %d %v", status, err)
	}
	if status, _, _ := there.Post(ctx, here.origin, "/echo", server(t, "three").Host()); status != 401 {
		t.Errorf("signed by another server than the one named: %d", status)
	}

	send := func(change func(*http.Request)) int {
		t.Helper()
		body, _ := json.Marshal(there.Host())
		req, _ := http.NewRequest(http.MethodPost, here.origin+"/ocm/echo", bytes.NewReader(body))
		there.sign(req, body, time.Now())
		change(req)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := send(func(r *http.Request) {
		// A proxy's own signature beside it is none of ours.
		r.Header["Signature-Input"] = []string{`proxy=("@authority" "x, y";key="a;b");created=1;keyid="p"`, r.Header.Get("Signature-Input")}
		r.Header["Signature"] = []string{"proxy=:AAAA:", r.Header.Get("Signature")}
	}); got != 200 {
		t.Errorf("beside a proxy's signature: %d", got)
	}
	for what, change := range map[string]func(*http.Request){
		"not signed": func(r *http.Request) {
			for _, h := range []string{"Signature", "Signature-Input"} {
				r.Header.Del(h)
			}
		},
		"no signature in it": func(r *http.Request) { r.Header.Del("Signature") },
		"signed twice":       func(r *http.Request) { r.Header.Add("Signature-Input", "b"+r.Header.Get("Signature-Input")) },
		"another digest":     func(r *http.Request) { r.Header.Set("Content-Digest", "sha-256=:AAAA:") },
		"another digest too": func(r *http.Request) { r.Header.Add("Content-Digest", "sha-512=:AAAA:") },
		"less covered": func(r *http.Request) {
			r.Header.Set("Signature-Input", strings.Replace(r.Header.Get("Signature-Input"), ` "content-digest"`, "", 1))
		},
		"another key's name": func(r *http.Request) {
			r.Header.Set("Signature-Input", strings.Replace(r.Header.Get("Signature-Input"), "#", "#x", 1))
		},
		"another algorithm": func(r *http.Request) {
			r.Header.Set("Signature-Input", r.Header.Get("Signature-Input")+`;alg="hmac-sha256"`)
		},
	} {
		if got := send(change); got != 401 {
			t.Errorf("%s: %d", what, got)
		}
	}

	// A server with a new master key has a new key: it is read again.
	stale := here.known[there.origin]
	stale.at, stale.keys = time.Now().Add(-5*time.Minute), nil
	here.known[there.origin] = stale
	if got := send(func(*http.Request) {}); got != 200 {
		t.Errorf("with a key made since: %d", got)
	}
}

// TestOtherServers: one that signs with ES256, as some do, is proven
// too; one that signs nothing is taken as it is, and gets nothing signed.
func TestOtherServers(t *testing.T) {
	ctx := context.Background()
	here := server(t, "one")
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	point, _ := key.PublicKey.Bytes()
	signs := true
	mux := http.NewServeMux()
	other := httptest.NewServer(mux)
	defer other.Close()
	mux.HandleFunc("GET /ocm-provider/", func(w http.ResponseWriter, _ *http.Request) {
		d := Discovery{Enabled: true, APIVersion: "1.0-proposal1", EndPoint: other.URL + "/index.php/ocm"}
		if signs {
			d.Capabilities, d.JWKSURI = []string{"/notifications", "http-sig"}, other.URL+"/keys"
		}
		_ = json.NewEncoder(w).Encode(d)
	})
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(JWKSet{Keys: []JWK{{Kty: "EC", Crv: "P-256", Alg: "ES256", Kid: "k",
			X: base64.RawURLEncoding.EncodeToString(point[1:33]), Y: base64.RawURLEncoding.EncodeToString(point[33:])}}})
	})
	mux.HandleFunc("POST /index.php/ocm/shares", func(w http.ResponseWriter, r *http.Request) {
		if (r.Header.Get("Signature") != "") != signs {
			t.Errorf("signed: %v, though the server signs: %v", r.Header.Get("Signature") != "", signs)
		}
	})
	if _, _, err := here.Post(ctx, other.URL, "/shares", "x"); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(other.URL)
	sum := sha256.Sum256(body)
	q := Request{Method: "POST", Target: "/ocm/shares", Body: body, Header: http.Header{"Content-Digest": {"sha-256=:" + b64(sum[:]) + ":"}}}
	params := `("@method" "@target-uri" "content-digest" "content-length");created=` + jsonNumber(time.Now().Unix()) + `;keyid="k";tag="ocm"`
	base, err := (&signature{components: covered, params: params}).base(q, here.origin+q.Target)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(base))
	r, v, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 64)
	r.FillBytes(raw[:32])
	v.FillBytes(raw[32:])
	q.Header.Set("Signature-Input", "ocm="+params)
	q.Header.Set("Signature", "ocm=:"+b64(raw)+":")
	if signed, err := here.Proven(ctx, q, other.URL); err != nil || !signed {
		t.Fatalf("signed with ES256: %v %v", signed, err)
	}
	if _, err := here.Proven(ctx, Request{}, other.URL); !errors.Is(err, ErrNotProven) {
		t.Fatalf("not signed: %v", err)
	}

	signs = false
	clear(here.known)
	if signed, err := here.Proven(ctx, Request{}, other.URL); err != nil || signed {
		t.Fatalf("a server that signs nothing: %v %v", signed, err)
	}
	if _, _, err := here.Post(ctx, other.URL, "/shares", "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := here.Proven(ctx, Request{}, "http://127.0.0.1:1"); !errors.Is(err, ErrNotProven) {
		t.Fatalf("a server that is not there: %v", err)
	}
}

// TestKnownServersBounded: servers anyone may name are remembered only so
// many at a time, the one read longest ago forgotten first, and one that
// describes itself without end is not read to the end.
func TestKnownServersBounded(t *testing.T) {
	here := server(t, "one")
	start := time.Now()
	for i := range knownServers + 5 {
		here.keep("https://s"+jsonNumber(int64(i))+".example.org", peer{at: start.Add(time.Duration(i) * time.Second)})
	}
	here.keep("https://s5.example.org", peer{at: start.Add(time.Hour)}) // read again: nobody goes
	if len(here.known) != knownServers {
		t.Fatalf("%d servers remembered", len(here.known))
	}
	for i, want := range map[int64]bool{0: false, 4: false, 5: true, knownServers + 4: true} {
		if _, ok := here.known["https://s"+jsonNumber(i)+".example.org"]; ok != want {
			t.Errorf("server %d remembered: %v", i, ok)
		}
	}

	endless := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(Discovery{Enabled: true, EndPoint: "http://" + r.Host + "/" + strings.Repeat("x", documentSize)})
	}))
	defer endless.Close()
	if _, err := here.Discover(context.Background(), endless.URL); err == nil {
		t.Error("a document of more than its size was read")
	}
}

func jsonNumber(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
