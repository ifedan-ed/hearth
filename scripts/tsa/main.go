// Command tsa is a throwaway RFC 3161 timestamp authority for the browser
// tests of signing (web/e2e/signing.spec.ts): a fresh root and TSA
// certificate in memory, answering timestamp requests on the address
// given. Never for real use: its timestamps prove nothing to anyone else.
//
//	E2E_PDF_TSA=1 npx playwright test signing
//
// scripts/e2e-server.sh builds and starts it on the free port
// web/playwright.config.ts chose (E2E_PDF_TSA_PORT).
package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"io"
	"log"
	"math/big"
	"net/http"
	"os"
	"time"

	"github.com/digitorus/timestamp"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: tsa host:port")
	}
	caKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	tsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	now := time.Now().Add(-time.Hour)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Hearth e2e Root"}, NotBefore: now, NotAfter: now.AddDate(1, 0, 0),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		log.Fatal(err)
	}
	ca, _ = x509.ParseCertificate(caDER)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "Hearth e2e TSA"}, NotBefore: now, NotAfter: now.AddDate(1, 0, 0),
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature,
		// id-kp-timeStamping, critical, as RFC 3161 requires (Go would
		// write it non-critical).
		ExtraExtensions: []pkix.Extension{{Id: asn1.ObjectIdentifier{2, 5, 29, 37}, Critical: true, Value: ekuTimeStamping()}}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &tsaKey.PublicKey, caKey)
	if err != nil {
		log.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		req, err := timestamp.ParseRequest(body)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		ts := timestamp.Timestamp{HashAlgorithm: req.HashAlgorithm, HashedMessage: req.HashedMessage, Time: time.Now().UTC(), Nonce: req.Nonce,
			Policy: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 99999, 1}, Accuracy: time.Second, AddTSACertificate: req.Certificates,
			SerialNumber: big.NewInt(time.Now().UnixNano())}
		resp, err := ts.CreateResponseWithOpts(cert, tsaKey, crypto.SHA256)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/timestamp-reply")
		_, _ = w.Write(resp)
	})
	log.Printf("timestamp authority on http://%s", os.Args[1])
	log.Fatal(http.ListenAndServe(os.Args[1], nil))
}

// ekuTimeStamping is the extended key usage extension's value: the one
// purpose id-kp-timeStamping.
func ekuTimeStamping() []byte {
	v, _ := asn1.Marshal([]asn1.ObjectIdentifier{{1, 3, 6, 1, 5, 5, 7, 3, 8}})
	return v
}
