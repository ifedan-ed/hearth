// Package pdftest is what the PDF signing tests share: a throwaway
// certificate authority that issues signing identities and revocation
// lists, a timestamp authority on a local port, and pyHanko in a container
// as the independent verifier. Only tests import it.
package pdftest

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/digitorus/timestamp"
	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
	pkcs12 "software.sslmate.com/src/go-pkcs12"
)

// PKI is a root certificate authority with a timestamp authority under it.
type PKI struct {
	CA     *x509.Certificate
	caKey  *rsa.PrivateKey
	TSA    *x509.Certificate
	tsaKey *rsa.PrivateKey
	// TSAURL is the timestamp authority's address (http://127.0.0.1:port).
	TSAURL string
	serial atomic.Int64
	// Stamps counts the timestamps issued.
	Stamps atomic.Int64
}

func key(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// New makes the authorities; the timestamp server stops with the test.
func New(t *testing.T) *PKI {
	t.Helper()
	p := &PKI{caKey: key(t), tsaKey: key(t)}
	p.serial.Store(100)
	now := time.Now().Add(-time.Hour)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Hearth Test Root CA"},
		NotBefore: now, NotAfter: now.AddDate(5, 0, 0), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &p.caKey.PublicKey, p.caKey)
	if err != nil {
		t.Fatal(err)
	}
	p.CA, _ = x509.ParseCertificate(der)
	srv := httptest.NewServer(http.HandlerFunc(p.stamp))
	t.Cleanup(srv.Close)
	p.TSAURL = srv.URL
	p.TSA = p.issue(t, &x509.Certificate{
		Subject:         pkix.Name{CommonName: "Hearth Test TSA"},
		KeyUsage:        x509.KeyUsageDigitalSignature,
		ExtraExtensions: []pkix.Extension{timeStampingEKU()},
	}, &p.tsaKey.PublicKey)
	return p
}

// timeStampingEKU is the extended key usage RFC 3161 (2.3) requires of a
// timestamp authority's certificate: id-kp-timeStamping alone, marked
// critical. Go writes the extension non-critical, which strict validators
// (DSS) refuse, so it is written here by hand.
func timeStampingEKU() pkix.Extension {
	v, _ := asn1.Marshal([]asn1.ObjectIdentifier{{1, 3, 6, 1, 5, 5, 7, 3, 8}})
	return pkix.Extension{Id: asn1.ObjectIdentifier{2, 5, 29, 37}, Critical: true, Value: v}
}

// issue signs tmpl with the root (serial, validity filled in).
func (p *PKI) issue(t *testing.T, tmpl *x509.Certificate, pub crypto.PublicKey) *x509.Certificate {
	t.Helper()
	tmpl.SerialNumber = big.NewInt(p.serial.Add(1))
	tmpl.NotBefore = time.Now().Add(-time.Hour)
	tmpl.NotAfter = time.Now().AddDate(1, 0, 0)
	tmpl.BasicConstraintsValid = true
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.CA, pub, p.caKey)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	return c
}

// stamp answers one RFC 3161 request.
func (p *PKI) stamp(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	req, err := timestamp.ParseRequest(body)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	ts := timestamp.Timestamp{
		HashAlgorithm: req.HashAlgorithm, HashedMessage: req.HashedMessage, Time: time.Now().UTC(),
		Nonce: req.Nonce, Policy: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 99999, 1},
		Ordering: false, Accuracy: time.Second, Qualified: false, AddTSACertificate: req.Certificates,
		SerialNumber: big.NewInt(time.Now().UnixNano()),
	}
	resp, err := ts.CreateResponseWithOpts(p.TSA, p.tsaKey, crypto.SHA256)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	p.Stamps.Add(1)
	w.Header().Set("Content-Type", "application/timestamp-reply")
	_, _ = w.Write(resp)
}

// Identity issues a signing identity for name and returns it as PKCS#12
// (with the root in the chain) under password.
func (p *PKI) Identity(t *testing.T, name, email, password string) []byte {
	t.Helper()
	k := key(t)
	c := p.issue(t, &x509.Certificate{
		Subject:        pkix.Name{CommonName: name},
		EmailAddresses: []string{email},
		KeyUsage:       x509.KeyUsageDigitalSignature | x509.KeyUsageContentCommitment,
		ExtKeyUsage:    []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection},
	}, &k.PublicKey)
	data, err := pkcs12.Modern.Encode(k, c, []*x509.Certificate{p.CA}, password)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// CRL is a revocation list issued now (so newer than any signature made
// before), revoking nothing.
func (p *PKI) CRL(t *testing.T) []byte {
	t.Helper()
	der, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
		Number: big.NewInt(time.Now().UnixNano()), ThisUpdate: time.Now(), NextUpdate: time.Now().Add(7 * 24 * time.Hour),
	}, p.CA, p.caKey)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

// CAPEM is the root as PEM, for a verifier's trust list.
func (p *PKI) CAPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: p.CA.Raw})
}

// PyHankoImage is the verifier's image (scripts/pyhanko/Dockerfile).
const PyHankoImage = "hearth-pyhanko-test"

// PyHanko validates pdf offline (no network) with pyHanko, trusting only
// p's root, as PAdES long-term validation when ltv is set. It returns
// pyHanko's report and whether it judged the signatures valid. Skips the
// test when Docker or the image is missing (scripts/pyhanko/build.sh).
func PyHanko(t *testing.T, p *PKI, pdf []byte, ltv bool) (string, bool) {
	t.Helper()
	return PyHankoTrusting(t, [][]byte{p.CAPEM()}, pdf, ltv)
}

// PyHankoTrusting is PyHanko with the given trusted roots (PEM).
func PyHankoTrusting(t *testing.T, roots [][]byte, pdf []byte, ltv bool) (string, bool) {
	t.Helper()
	return PyHankoArgs(t, roots, pdf, ltv)
}

// PyHankoArgs is PyHankoTrusting with more of pyHanko's validate options
// (the fidelity harness passes --no-diff-analysis for comments added
// after signing, which pyHanko's change analysis does not cover).
func PyHankoArgs(t *testing.T, roots [][]byte, pdf []byte, ltv bool, extra ...string) (string, bool) {
	t.Helper()
	if exec.Command("docker", "image", "inspect", PyHankoImage).Run() != nil {
		t.Skipf("the %s image is missing (scripts/pyhanko/build.sh)", PyHankoImage)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "doc.pdf"), pdf, 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"run", "--rm", "--network", "none", "-v", dir + ":/w:ro", "-w", "/w", PyHankoImage,
		"sign", "validate", "--pretty-print", "--trust-replace"}
	for i, r := range roots {
		name := fmt.Sprintf("ca%d.pem", i)
		if err := os.WriteFile(filepath.Join(dir, name), r, 0o644); err != nil {
			t.Fatal(err)
		}
		args = append(args, "--trust", name)
	}
	if ltv {
		args = append(args, "--ltv-profile", "pades")
	}
	args = append(args, extra...)
	args = append(args, "doc.pdf")
	var out bytes.Buffer
	cmd := exec.Command("docker", args...)
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err == nil && strings.Contains(out.String(), "judged VALID")
}

// PyHankoSig is pyHanko's verdict on one signature, read through its
// own API rather than its command line, so an encrypted file is opened
// as any reader opens it (the empty user password) and each signature's
// verdict comes apart: Intact (the digest of the signed bytes matches),
// Valid (the signature value checks), Trusted (the chain reaches a given
// root), Coverage (ENTIRE_FILE, ENTIRE_REVISION, ...), Modification
// (NONE, LTA_UPDATES, FORM_FILLING, ANNOTATIONS, OTHER: what changed
// after it was made) and DocMDPOK (those changes are ones its locks and
// certification allow).
type PyHankoSig struct {
	Field        string `json:"field"`
	Intact       bool   `json:"intact"`
	Valid        bool   `json:"valid"`
	Trusted      bool   `json:"trusted"`
	Coverage     string `json:"coverage"`
	Modification string `json:"modification"`
	DocMDPOK     bool   `json:"docmdp_ok"`
	// Why is what pyHanko found wrong with the changes after it.
	Why string `json:"why"`
}

// PyHankoSignatures validates every signature in pdf with pyHanko,
// offline, trusting only roots (PEM). Skips the test without Docker or
// the image.
func PyHankoSignatures(t *testing.T, roots [][]byte, pdf []byte) []PyHankoSig {
	t.Helper()
	files := map[string][]byte{"doc.pdf": pdf}
	for i, r := range roots {
		files[fmt.Sprintf("ca%d.pem", i)] = r
	}
	const script = `
import glob, json
from pyhanko.keys import load_cert_from_pemder
from pyhanko.pdf_utils.reader import PdfFileReader
from pyhanko.sign.validation import validate_pdf_signature
from pyhanko_certvalidator import ValidationContext
roots = [load_cert_from_pemder(p) for p in sorted(glob.glob('/w/ca*.pem'))]
r = PdfFileReader(open('/w/doc.pdf', 'rb'))
if r.encrypted:
    r.decrypt('')
out = []
for s in r.embedded_regular_signatures:
    st = validate_pdf_signature(s, ValidationContext(trust_roots=roots))
    out.append({'field': s.field_name, 'intact': bool(st.intact), 'valid': bool(st.valid), 'trusted': bool(st.trusted),
                'coverage': st.coverage.name if st.coverage else '',
                'modification': st.modification_level.name if st.modification_level else '',
                'docmdp_ok': bool(st.docmdp_ok),
                'why': str(st.diff_result) if isinstance(st.diff_result, Exception) else ''})
print(json.dumps(out))
`
	out, _ := PyHankoScript(t, files, script)
	var sigs []PyHankoSig
	if err := json.Unmarshal(lastLine(out), &sigs); err != nil {
		t.Fatalf("pyHanko's answer: %v\n%s", err, out)
	}
	return sigs
}

// PyHankoScript runs a Python script in the pyHanko image (pyHanko's
// own API, for what its command line cannot do) with files (by name) in
// /w, writable, and returns what it printed and the folder mounted at
// /w, to read what it wrote there. Fails the test when the script
// fails; skips it without Docker or the image.
func PyHankoScript(t *testing.T, files map[string][]byte, script string) (string, string) {
	t.Helper()
	if exec.Command("docker", "image", "inspect", PyHankoImage).Run() != nil {
		t.Skipf("the %s image is missing (scripts/pyhanko/build.sh)", PyHankoImage)
	}
	dir := t.TempDir()
	_ = os.Chmod(dir, 0o777)
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("docker", "run", "--rm", "--network", "none", "-v", dir+":/w", "--entrypoint", "python3", PyHankoImage, "-c", script)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("pyHanko's script: %v\n%s", err, out.String())
	}
	return out.String(), dir
}

// lastLine is the last non-empty line of s (a script's answer after any
// warnings it printed).
func lastLine(s string) []byte {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return []byte(lines[len(lines)-1])
}

// Text reads every page's text with PDFium (the previews' engine,
// independent of PdfCraft), so a check of the engine's output is not the
// engine grading itself.
func Text(t *testing.T, data []byte) string {
	t.Helper()
	pool, err := webassembly.Init(webassembly.Config{MinIdle: 1, MaxIdle: 1, MaxTotal: 1, FSConfig: wazero.NewFSConfig()})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	inst, err := pool.GetInstance(30 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return pdfiumText(t, inst, data)
}

// pdfiumText is every page's text of data, read by inst.
func pdfiumText(t *testing.T, inst pdfium.Pdfium, data []byte) string {
	t.Helper()
	doc, err := inst.OpenDocument(&requests.OpenDocument{File: &data})
	if err != nil {
		t.Fatal(err)
	}
	n, err := inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i := 0; i < n.PageCount; i++ {
		r, err := inst.GetPageText(&requests.GetPageText{Page: requests.Page{ByIndex: &requests.PageByIndex{Document: doc.Document, Index: i}}})
		if err != nil {
			t.Fatal(err)
		}
		b.WriteString(r.Text)
	}
	_, _ = inst.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
	return b.String()
}

// TextPNG draws lines of text as a scanned page would show them: black
// letters (Go's 7x13 bitmap face, scaled 4 times) on white, at about 200
// dpi, for OCR tests with no fonts installed.
func TextPNG(t *testing.T, lines ...string) []byte {
	t.Helper()
	const scale = 4
	small := image.NewGray(image.Rect(0, 0, 400, 20*len(lines)+20))
	draw.Draw(small, small.Bounds(), image.White, image.Point{}, draw.Src)
	d := font.Drawer{Dst: small, Src: image.Black, Face: basicfont.Face7x13}
	for i, l := range lines {
		d.Dot = fixed.P(10, 20*(i+1))
		d.DrawString(l)
	}
	big := image.NewGray(image.Rect(0, 0, small.Bounds().Dx()*scale, small.Bounds().Dy()*scale))
	for y := 0; y < big.Bounds().Dy(); y++ {
		for x := 0; x < big.Bounds().Dx(); x++ {
			big.SetGray(x, y, small.GrayAt(x/scale, y/scale))
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, big); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// StrictParse reads pdf as a strict reader does, with qpdf --check and
// poppler's pdfinfo in the PDF tools image (scripts/pdftools), and
// returns what they said and whether the file is clean: no warning or
// error from qpdf, and no complaint from poppler about the
// cross-reference table ("xref ... try to reconstruct"), the trailer or
// the file's structure. A reader that has to rebuild the table is the
// one Acrobat calls damaged, which also hides the signatures' panel. Skips
// the test when Docker or the image is missing (scripts/pdftools/build.sh).
func StrictParse(t *testing.T, pdf []byte) (string, bool) {
	t.Helper()
	const image = "hearth-pdftools-test"
	if exec.Command("docker", "image", "inspect", image).Run() != nil {
		t.Skipf("the %s image is missing (scripts/pdftools/build.sh)", image)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "doc.pdf"), pdf, 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := exec.Command("docker", "run", "--rm", "--network", "none", "-v", dir+":/w:ro", "--entrypoint", "sh", image, "-c",
		"qpdf --check /w/doc.pdf; echo qpdf-status=$?; pdfinfo /w/doc.pdf >/dev/null")
	cmd.Stdout, cmd.Stderr = &out, &out
	_ = cmd.Run()
	s := out.String()
	return s, strictClean(s)
}

// strictClean reads what qpdf --check (followed by "qpdf-status=$?") and
// pdfinfo said of a file: clean when qpdf passed with no warning and
// poppler did not complain about the file's structure.
func strictClean(s string) bool {
	bad := !strings.Contains(s, "qpdf-status=0") || strings.Contains(s, "WARNING") ||
		regexp.MustCompile(`(?i)xref|reconstruct|trailer|damaged|Syntax Error: (?:Couldn't|Invalid|Bad|Missing)`).MatchString(strings.ReplaceAll(s, "No syntax or stream encoding errors", ""))
	return !bad
}

// Reading is what readers that share no code with PdfCraft make of one
// PDF: its text by poppler (pdftotext, default order) and by PDFium, and
// qpdf's and pdfinfo's word on its structure (StrictParse's).
type Reading struct {
	Poppler, PDFium string
	Strict          string
	Clean           bool
}

// ReadAll reads many PDFs at once (by name): one container for qpdf,
// pdfinfo and pdftotext over all of them and one PDFium instance, so a test
// of dozens of files does not start dozens of each. Skips the test when
// Docker or the PDF tools image is missing.
func ReadAll(t *testing.T, files map[string][]byte) map[string]Reading {
	t.Helper()
	const image = "hearth-pdftools-test"
	if exec.Command("docker", "image", "inspect", image).Run() != nil {
		t.Skipf("the %s image is missing (scripts/pdftools/build.sh)", image)
	}
	dir := t.TempDir()
	for _, sub := range []string{"in", "out"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o777); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Chmod(filepath.Join(dir, "out"), 0o777)
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, "in", name+".pdf"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script := `for f in /w/in/*.pdf; do n=$(basename "$f" .pdf); { qpdf --check "$f"; echo qpdf-status=$?; pdfinfo "$f" >/dev/null; } > "/w/out/$n.strict" 2>&1; pdftotext -enc UTF-8 "$f" "/w/out/$n.txt"; done`
	if out, err := exec.Command("docker", "run", "--rm", "--network", "none", "-v", dir+":/w", "--entrypoint", "sh", image, "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("the PDF tools: %v\n%s", err, out)
	}
	pool, err := webassembly.Init(webassembly.Config{MinIdle: 1, MaxIdle: 1, MaxTotal: 1, FSConfig: wazero.NewFSConfig()})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	inst, err := pool.GetInstance(30 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	read := make(map[string]Reading, len(files))
	for name, data := range files {
		strict, _ := os.ReadFile(filepath.Join(dir, "out", name+".strict"))
		text, _ := os.ReadFile(filepath.Join(dir, "out", name+".txt"))
		read[name] = Reading{Poppler: string(text), PDFium: pdfiumText(t, inst, data), Strict: string(strict), Clean: strictClean(string(strict))}
	}
	return read
}
