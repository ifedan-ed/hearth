package pdfengine

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/pdfengine/pdftest"
)

// The address of a revocation list comes from a certificate, which anyone
// can make: whatever way it writes an address of this machine or a
// private network, the engine does not go there.
func TestRevocationListsAreFetchedFromTheInternetOnly(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { hits.Add(1) }))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	hosts := []string{"127.0.0.1", "localhost", "[::1]", "[::ffff:127.0.0.1]", "0.0.0.0", "[::ffff:0.0.0.0]", "[::]", "[::127.0.0.1]",
		"[::ffff:169.254.169.254]", "169.254.169.254", "[64:ff9b::a9fe:a9fe]", "[2002:7f00:1::]", "[fec0::1]", "10.0.0.1", "[::ffff:6440:1]"}
	var urls []string
	for _, h := range hosts {
		urls = append(urls, fmt.Sprintf("http://%s:%s/x.crl", h, u.Port()))
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "crafted"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), CRLDistributionPoints: urls},
		&x509.Certificate{Subject: pkix.Name{CommonName: "nobody"}}, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	e := engine(t, nil)
	j := job(t, e)
	textPDF(t, j, "doc.pdf", "Agreement")
	pki := pdftest.New(t)
	for name, data := range map[string][]byte{"id.p12": pki.Identity(t, "Jane", "jane@example.org", "pw"), "bad.der": der} {
		if err := j.PutBytes(name, data); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := j.Run(context.Background(), []Step{
		{Tool: "hearth_sign", Args: map[string]any{"path": "doc.pdf", "out": "signed.pdf", "id": "id.p12", "password": "pw"}},
		{Tool: "hearth_ltv", Args: map[string]any{"path": "signed.pdf", "out": "ltv.pdf", "certs": []string{"bad.der"}, "fetch": true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var said struct {
		Notes []string `json:"notes"`
	}
	if err := rep.First(1, &said); err != nil {
		t.Fatal(err)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the engine reached this machine %d times", n)
	}
	for _, at := range urls {
		if !strings.Contains(strings.Join(said.Notes, "\n"), at+": ") {
			t.Errorf("%s was not looked at: %q", at, said.Notes)
		}
	}
	for _, n := range said.Notes {
		if !strings.Contains(n, "not a public address") {
			t.Errorf("not refused for its address: %s", n)
		}
	}
}
