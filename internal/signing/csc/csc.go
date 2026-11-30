// Package csc is Hearth's client for a remote signing service speaking
// the Cloud Signature Consortium API (version 2; the protocol qualified
// trust service providers offer for remote qualified signatures, aligned
// with ETSI TS 119 432). It is the integration point for a QTSP: it can
// read what the service is, sign in to it as Hearth (OAuth 2.0 client
// credentials) and list the signing credentials there, with the facts
// that matter for the level a signature can reach: whether the
// certificate is qualified (the ETSI QcCompliance statement), whether its
// key is in a qualified signature creation device (QcSSCD) and the
// service's sole-control level (SCAL1 or SCAL2).
//
// Signing a document with a remote key is not here yet: it needs the PDF
// engine to sign with a key it does not hold (PdfCraft has the hook,
// ExternalKey) and, for SCAL2 credentials, the signer's own authorisation
// at the QTSP for each signature (docs/signing-legal.md, "A remote QTSP").
// Nothing in this package is tied to one provider.
package csc

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client talks to one service.
type Client struct {
	// Base is the API's base address, ending in /csc/v2.
	Base         string
	ClientID     string
	ClientSecret string
	HTTP         *http.Client
}

// Info is the service's own description (the info method).
type Info struct {
	Specs       string   `json:"specs"`
	Name        string   `json:"name"`
	Region      string   `json:"region"`
	Description string   `json:"description"`
	AuthType    []string `json:"authType"`
	// OAuth2 is the authorisation server's base address, when the service
	// uses OAuth 2.0.
	OAuth2  string   `json:"oauth2"`
	Methods []string `json:"methods"`
}

// Credential is one signing credential as Hearth judges it.
type Credential struct {
	ID       string    `json:"id"`
	Subject  string    `json:"subject"`
	Issuer   string    `json:"issuer"`
	ValidTo  time.Time `json:"validTo"`
	KeyAlgo  string    `json:"keyAlgo"`
	KeyLen   int       `json:"keyLen"`
	SCAL     string    `json:"scal"`
	AuthMode string    `json:"authMode"`
	// Qualified: the certificate states it is an EU qualified certificate
	// (QcCompliance); QSCD: its key is in a qualified signature creation
	// device (QcSSCD). Both are what the certificate says of itself; the
	// EU trusted lists are what confirms them.
	Qualified bool `json:"qualified"`
	QSCD      bool `json:"qscd"`
}

// Error is the service's refusal, with its error code.
type Error struct {
	Status      int
	Code        string
	Description string
}

func (e *Error) Error() string {
	if e.Description != "" {
		return fmt.Sprintf("the signing service refused (%d %s): %s", e.Status, e.Code, e.Description)
	}
	return fmt.Sprintf("the signing service refused (%d %s)", e.Status, e.Code)
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 20 * time.Second}
}

// call posts a JSON body to method and reads the JSON answer into out.
func (c *Client) call(ctx context.Context, token, method string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.Base, "/")+"/"+method, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return c.do(req, out)
}

func (c *Client) do(req *http.Request, out any) error {
	res, err := c.http().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		var e struct {
			Error       string `json:"error"`
			Description string `json:"error_description"`
		}
		_ = json.Unmarshal(data, &e)
		return &Error{Status: res.StatusCode, Code: e.Error, Description: e.Description}
	}
	return json.Unmarshal(data, out)
}

// Info reads the service's description (no sign-in needed).
func (c *Client) Info(ctx context.Context) (Info, error) {
	var out Info
	err := c.call(ctx, "", "info", map[string]string{"lang": "en"}, &out)
	return out, err
}

// Token signs in as Hearth with the client credentials grant (service
// authorisation) and returns the access token.
func (c *Client) Token(ctx context.Context, info Info) (string, error) {
	base := info.OAuth2
	if base == "" {
		return "", errors.New("the signing service offers no OAuth 2.0 sign-in for services")
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {c.ClientID}, "client_secret": {c.ClientSecret}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var out struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
	}
	if err := c.do(req, &out); err != nil {
		return "", err
	}
	if out.AccessToken == "" || !strings.EqualFold(out.TokenType, "bearer") {
		return "", errors.New("the signing service gave no bearer token")
	}
	return out.AccessToken, nil
}

// credentialInfo is credentials/info's answer, the parts Hearth reads.
type credentialInfo struct {
	Key struct {
		Status string   `json:"status"`
		Algo   []string `json:"algo"`
		Len    int      `json:"len"`
	} `json:"key"`
	Cert struct {
		Status       string   `json:"status"`
		Certificates []string `json:"certificates"`
	} `json:"cert"`
	AuthMode string `json:"authMode"`
	SCAL     string `json:"SCAL"`
}

// Credentials lists the credentials the service gives Hearth (at most
// 20), each described from its certificate.
func (c *Client) Credentials(ctx context.Context, token string) ([]Credential, error) {
	var list struct {
		CredentialIDs []string `json:"credentialIDs"`
	}
	if err := c.call(ctx, token, "credentials/list", map[string]any{"maxResults": 20}, &list); err != nil {
		return nil, err
	}
	out := make([]Credential, 0, len(list.CredentialIDs))
	for _, id := range list.CredentialIDs {
		var ci credentialInfo
		if err := c.call(ctx, token, "credentials/info", map[string]any{"credentialID": id, "certificates": "chain", "certInfo": true, "authInfo": true}, &ci); err != nil {
			return nil, err
		}
		cr, err := describe(id, ci)
		if err != nil {
			return nil, err
		}
		out = append(out, cr)
	}
	return out, nil
}

// describe reads a credential's end-entity certificate.
func describe(id string, ci credentialInfo) (Credential, error) {
	if len(ci.Cert.Certificates) == 0 {
		return Credential{}, fmt.Errorf("credential %s comes without its certificate", id)
	}
	der, err := base64.StdEncoding.DecodeString(ci.Cert.Certificates[0])
	if err != nil {
		return Credential{}, fmt.Errorf("credential %s: certificate: %w", id, err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return Credential{}, fmt.Errorf("credential %s: certificate: %w", id, err)
	}
	q, sscd := qcStatements(cert)
	scal := ci.SCAL
	if scal == "" {
		// The specification's default when the service says nothing.
		scal = "SCAL1"
	}
	return Credential{ID: id, Subject: cert.Subject.String(), Issuer: cert.Issuer.String(), ValidTo: cert.NotAfter,
		KeyAlgo: cert.PublicKeyAlgorithm.String(), KeyLen: ci.Key.Len, SCAL: scal, AuthMode: ci.AuthMode, Qualified: q, QSCD: sscd}, nil
}

// The ETSI EN 319 412-5 statements a qualified certificate carries.
var (
	oidQCStatements = asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 1, 3}
	oidQcCompliance = asn1.ObjectIdentifier{0, 4, 0, 1862, 1, 1}
	oidQcSSCD       = asn1.ObjectIdentifier{0, 4, 0, 1862, 1, 4}
)

// qcStatements reports whether cert claims to be qualified and to have its
// key in a QSCD.
func qcStatements(cert *x509.Certificate) (qualified, sscd bool) {
	for _, ext := range cert.Extensions {
		if !ext.Id.Equal(oidQCStatements) {
			continue
		}
		var statements []struct {
			ID   asn1.ObjectIdentifier
			Info asn1.RawValue `asn1:"optional"`
		}
		if _, err := asn1.Unmarshal(ext.Value, &statements); err != nil {
			return false, false
		}
		for _, st := range statements {
			qualified = qualified || st.ID.Equal(oidQcCompliance)
			sscd = sscd || st.ID.Equal(oidQcSSCD)
		}
	}
	return qualified, sscd
}
