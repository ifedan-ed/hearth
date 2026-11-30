package pdfengine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"hearth/internal/pdfengine/pdftest"
)

// A visible signature with a timestamp, made long-term verifiable, passes
// pyHanko's PAdES B-LT validation offline, trusting only the test root:
// everything it needs is inside the file.
func TestSignedFileValidatesInPyHanko(t *testing.T) {
	e := engine(t, nil)
	pki := pdftest.New(t)
	j := job(t, e)
	textPDF(t, j, "doc.pdf", "Agreement\nThe parties agree.")
	if err := j.PutBytes("id.p12", pki.Identity(t, "Jane Example", "jane@example.org", "pw")); err != nil {
		t.Fatal(err)
	}
	rep, err := j.Run(context.Background(), []Step{{Tool: "hearth_sign", Args: map[string]any{
		"path": "doc.pdf", "out": "signed.pdf", "id": "id.p12", "password": "pw",
		"page": 1, "rect": []float64{300, 40, 520, 110}, "reason": "Agreed", "graphic": map[string]any{"text": "Jane Example"},
		"tsa": pki.TSAURL,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	var signed struct {
		Level string   `json:"level"`
		Certs []string `json:"certs"`
	}
	if err := rep.First(0, &signed); err != nil || signed.Level != "B-T" || len(signed.Certs) != 3 {
		t.Fatalf("sign: %+v %v", signed, err)
	}
	if pki.Stamps.Load() != 1 {
		t.Fatalf("timestamps issued: %d", pki.Stamps.Load())
	}
	// The revocation list is issued after the signature, as validators want.
	if err := j.PutBytes("ca.crl", pki.CRL(t)); err != nil {
		t.Fatal(err)
	}
	rep, err = j.Run(context.Background(), []Step{
		{Tool: "hearth_ltv", Args: map[string]any{"path": "signed.pdf", "out": "ltv.pdf", "certs": signed.Certs, "crls": []string{"ca.crl"}}},
		{Tool: "hearth_dss", Args: map[string]any{"path": "ltv.pdf"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var dss struct {
		Present          bool
		Certs, CRLs, VRI int
	}
	raw, _ := json.Marshal(rep.Steps[1].Result[0])
	_ = json.Unmarshal(raw, &dss)
	if !dss.Present || dss.Certs != 3 || dss.CRLs != 1 || dss.VRI != 1 {
		t.Fatalf("dss = %s", raw)
	}
	data, _ := j.ReadFile("ltv.pdf")
	out, ok := pdftest.PyHanko(t, pki, data, true)
	if !ok {
		t.Fatalf("pyHanko (LTV) refused the file:\n%s", out)
	}
	for _, want := range []string{"Jane Example", "The signer's certificate is trusted", "The TSA certificate is trusted", "The signature is cryptographically sound"} {
		if !strings.Contains(out, want) {
			t.Errorf("pyHanko's report lacks %q:\n%s", want, out)
		}
	}
	// Changing a byte of the signed content breaks it, and pyHanko says so.
	tampered := []byte(strings.Replace(string(data), "The parties agree", "The parties argue", 1))
	if string(tampered) == string(data) {
		// The text is compressed; flip a byte inside the first stream instead.
		i := strings.Index(string(data), "stream\n") + 20
		tampered = append([]byte{}, data...)
		tampered[i] ^= 0xff
	}
	if out, ok := pdftest.PyHanko(t, pki, tampered, false); ok {
		t.Fatalf("pyHanko accepted a changed file:\n%s", out)
	}
}

// PdfCraft's own validation (what Hearth's verify screen shows) agrees.
func TestSignListSeesTheSignature(t *testing.T) {
	e := engine(t, nil)
	pki := pdftest.New(t)
	j := job(t, e)
	textPDF(t, j, "doc.pdf", "Hello")
	_ = j.PutBytes("id.p12", pki.Identity(t, "Ken Signer", "ken@example.org", "pw"))
	_ = j.PutBytes("ca.pem", pki.CAPEM())
	rep, err := j.Run(context.Background(), []Step{
		{Tool: "hearth_sign", Args: map[string]any{"path": "doc.pdf", "out": "s.pdf", "id": "id.p12", "password": "pw", "tsa": pki.TSAURL}},
		{Tool: "doc_open", Args: map[string]any{"path": "s.pdf"}},
		{Tool: "sign_trust", Args: map[string]any{"paths": []string{"ca.pem"}}},
		{Tool: "sign_list", Args: map[string]any{"doc": 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		AllValid   bool `json:"all_valid"`
		Signatures []struct {
			Status    string `json:"status"`
			Signer    string `json:"signer"`
			Timestamp bool   `json:"timestamp"`
		} `json:"signatures"`
	}
	if err := rep.First(3, &list); err != nil {
		t.Fatal(err)
	}
	if !list.AllValid || len(list.Signatures) != 1 || list.Signatures[0].Signer != "Ken Signer" || !list.Signatures[0].Timestamp {
		t.Fatalf("sign_list = %+v", list)
	}
}
