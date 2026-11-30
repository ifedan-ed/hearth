package csc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// mockQTSP answers as a CSC v2 service does (the methods' names, bodies
// and error form from the specification): one qualified credential with
// its key in a QSCD (SCAL2), one plain credential.
func mockQTSP(t *testing.T) *httptest.Server {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	cert := func(cn string, qualified bool) string {
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(365 * 24 * time.Hour)}
		if qualified {
			type st struct{ ID asn1.ObjectIdentifier }
			v, _ := asn1.Marshal([]st{{oidQcCompliance}, {oidQcSSCD}})
			tmpl.ExtraExtensions = []pkix.Extension{{Id: oidQCStatements, Value: v}}
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		return base64.StdEncoding.EncodeToString(der)
	}
	creds := map[string]string{"q-1": cert("Ada Qualified", true), "p-2": cert("Plain Seal", false)}
	var srv *httptest.Server
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	authed := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") != "Bearer tok-123" {
			w.WriteHeader(401)
			reply(w, map[string]string{"error": "invalid_token", "error_description": "The access token is not valid"})
			return false
		}
		return true
	}
	mux.HandleFunc("POST /csc/v2/info", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]any{"specs": "2.0.0.2", "name": "Mock QTSP", "region": "IT", "authType": []string{"oauth2client"},
			"oauth2": srv.URL, "methods": []string{"credentials/list", "credentials/info", "signatures/signHash"}})
	})
	mux.HandleFunc("POST /oauth2/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("grant_type") != "client_credentials" || r.Form.Get("client_id") != "hearth" || r.Form.Get("client_secret") != "s3cret" {
			w.WriteHeader(400)
			reply(w, map[string]string{"error": "invalid_client"})
			return
		}
		reply(w, map[string]any{"access_token": "tok-123", "token_type": "Bearer", "expires_in": 3600})
	})
	mux.HandleFunc("POST /csc/v2/credentials/list", func(w http.ResponseWriter, r *http.Request) {
		if authed(w, r) {
			reply(w, map[string]any{"credentialIDs": []string{"q-1", "p-2"}})
		}
	})
	mux.HandleFunc("POST /csc/v2/credentials/info", func(w http.ResponseWriter, r *http.Request) {
		if !authed(w, r) {
			return
		}
		var in struct {
			CredentialID string `json:"credentialID"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		scal := "SCAL2"
		if in.CredentialID == "p-2" {
			scal = ""
		}
		reply(w, map[string]any{"key": map[string]any{"status": "enabled", "algo": []string{"1.2.840.10045.2.1"}, "len": 256},
			"cert": map[string]any{"status": "valid", "certificates": []string{creds[in.CredentialID]}}, "authMode": "oauth2code", "SCAL": scal})
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestCredentialsFromAMockQTSP(t *testing.T) {
	srv := mockQTSP(t)
	ctx := context.Background()
	c := &Client{Base: srv.URL + "/csc/v2", ClientID: "hearth", ClientSecret: "s3cret"}
	info, err := c.Info(ctx)
	if err != nil || info.Name != "Mock QTSP" || info.Specs != "2.0.0.2" {
		t.Fatalf("info: %+v %v", info, err)
	}
	tok, err := c.Token(ctx, info)
	if err != nil || tok != "tok-123" {
		t.Fatalf("token: %q %v", tok, err)
	}
	creds, err := c.Credentials(ctx, tok)
	if err != nil || len(creds) != 2 {
		t.Fatalf("credentials: %+v %v", creds, err)
	}
	q, p := creds[0], creds[1]
	if !q.Qualified || !q.QSCD || q.SCAL != "SCAL2" || !strings.Contains(q.Subject, "Ada Qualified") || q.KeyLen != 256 {
		t.Errorf("qualified credential: %+v", q)
	}
	if p.Qualified || p.QSCD || p.SCAL != "SCAL1" {
		t.Errorf("plain credential: %+v", p)
	}

	// Wrong secret and a bad token come back as the service's refusals.
	bad := &Client{Base: c.Base, ClientID: "hearth", ClientSecret: "nope"}
	var e *Error
	if _, err := bad.Token(ctx, info); !errors.As(err, &e) || e.Code != "invalid_client" {
		t.Errorf("wrong secret: %v", err)
	}
	if _, err := c.Credentials(ctx, "forged"); !errors.As(err, &e) || e.Status != 401 || e.Code != "invalid_token" {
		t.Errorf("bad token: %v", err)
	}
	// A service without OAuth 2.0 for services cannot be signed in to.
	if _, err := c.Token(ctx, Info{}); err == nil {
		t.Error("signed in without an authorisation server")
	}
}
