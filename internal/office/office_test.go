package office

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"math/big"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// ConvertService sends the public /converter codes, including for
// failures discovered on a later poll. Its internal errors are a
// different set of numbers. An unknown reply is an engine failure.
func TestConvertServiceErrorCodes(t *testing.T) {
	for _, tc := range []struct {
		reply int
		want  error
	}{
		{-1, ErrConvertEngine},    // unspecified
		{-2, ErrConvertTimeout},   // timeout or dead letter
		{-3, ErrConvertFailed},    // conversion failure, including limits on older servers
		{-4, ErrConvertEngine},    // the engine could not fetch the source
		{-5, ErrConvertProtected}, // password or rights protection
		{-6, ErrConvertEngine},    // task queue or result
		{-7, ErrConvertFailed},    // parameters
		{-8, ErrConvertEngine},    // request authentication
		{-9, ErrConvertFailed},    // format detection
		{-10, ErrConvertTooLarge}, // conversion limits
		{-93, ErrConvertEngine},   // untranslated internal CONVERT_LIMITS
		{12345, ErrConvertEngine}, // unknown
	} {
		if got := convertError(tc.reply); !errors.Is(got, tc.want) {
			t.Errorf("ConvertService error %d returned %v, want %v", tc.reply, got, tc.want)
		}
	}
}

func TestDecodeUTF7(t *testing.T) {
	for in, want := range map[string]string{
		"report.docx":         "report.docx",
		"Caf+AOk-.docx":       "Café.docx",
		"a+-b":                "a+b",
		"+ZeVnLIqe-":          "日本語",
		"Plan+ACE-":           "Plan!",
		"Ünïcode.docx":        "Ünïcode.docx", // plain UTF-8 is taken as it is
		"x +AOkA6QDp-y.xlsx":  "x éééy.xlsx",
		"+2D3eAA-":            "\U0001F600",
		"name with spaces.md": "name with spaces.md",
	} {
		got, err := decodeUTF7(in)
		if err != nil || got != want {
			t.Errorf("decodeUTF7(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

// TestProof signs as the engines do (wopiUtils.js generateProofBuffer) and
// checks the three ways a proof may pass and the ways it fails.
func TestProof(t *testing.T) {
	cur, _ := rsa.GenerateKey(rand.Reader, 2048)
	old, _ := rsa.GenerateKey(rand.Reader, 2048)
	now := time.Now()
	ticks := now.UnixNano()/100 + ticksAtUnix
	url := "http://hearth:8080/api/v1/wopi/files/7?access_token=abc.def"
	sign := func(k *rsa.PrivateKey, u string) string {
		sum := sha256.Sum256(proofData("abc.def", u, ticks))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, sum[:])
		return base64.StdEncoding.EncodeToString(sig)
	}
	stamp := itoa(ticks)
	keys := proofKeys{current: &cur.PublicKey, old: &old.PublicKey}
	ok := func(proof, proofOld string, at time.Time) bool {
		return checkProof(keys, "abc.def", url, stamp, proof, proofOld, at)
	}
	if !ok(sign(cur, url), "", now) {
		t.Error("current key refused")
	}
	if !ok("", sign(cur, url), now) || !ok("bad", sign(cur, url), now) {
		t.Error("old proof with the current key refused")
	}
	if !ok(sign(old, url), "", now) {
		t.Error("proof with the old key refused")
	}
	if ok(sign(cur, url+"&x"), "", now) {
		t.Error("proof for another address accepted")
	}
	if ok(sign(cur, url), "", now.Add(21*time.Minute)) {
		t.Error("a stale proof accepted")
	}
	if checkProof(proofKeys{}, "abc.def", url, stamp, sign(cur, url), "", now) {
		t.Error("accepted with no keys")
	}
	// The address is compared in upper case, as signed.
	if !checkProof(keys, "abc.def", strings.ToLower(url), stamp, sign(cur, url), "", now) {
		t.Error("case of the address mattered")
	}
}

func TestParseDiscovery(t *testing.T) {
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	mod := base64.StdEncoding.EncodeToString(k.N.Bytes())
	exp := base64.StdEncoding.EncodeToString(big.NewInt(int64(k.E)).Bytes())
	doc := `<wopi-discovery><net-zone name="external-http">
<app name="Word"><action name="edit" ext="docx" urlsrc="http://ho:80/hosting/wopi/word/edit?&lt;rs=DC_LLCC&amp;&gt;&lt;ui=UI_LLCC&amp;&gt;"/>
<action name="view" ext="docx" urlsrc="http://ho:80/hosting/wopi/word/view?"/>
<action name="view" ext="pdf" urlsrc="http://ho:80/hosting/wopi/pdf/view?"/>
<action name="edit" ext="" urlsrc="http://ho:80/x"/></app></net-zone>
<proof-key value="x" modulus="` + mod + `" exponent="` + exp + `" oldmodulus="` + mod + `" oldexponent="` + exp + `"/></wopi-discovery>`
	d, err := parseDiscovery(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	if d.proof.current == nil || d.proof.current.E != k.E || d.proof.current.N.Cmp(k.N) != 0 {
		t.Fatal("proof key not read")
	}
	edit, view := d.extensions()
	if strings.Join(edit, ",") != "docx" || strings.Join(view, ",") != "pdf" {
		t.Fatalf("edit %v view %v", edit, view)
	}
	d.public, d.internal = "https://office.example", "http://ho:80"
	u, act, err := d.actionURL("docx", "mobileEdit", "edit")
	if err != nil || act != "edit" || u != "https://office.example/hosting/wopi/word/edit?" {
		t.Fatalf("actionURL: %q %q %v", u, act, err)
	}
	if _, _, err := d.actionURL("xlsx", "edit"); err != ErrFileType {
		t.Fatalf("missing action: %v", err)
	}
	// Behind a path on the public side.
	d.public = "https://example.org/office"
	if u, _, _ := d.actionURL("pdf", "view"); u != "https://example.org/office/hosting/wopi/pdf/view?" {
		t.Fatalf("with a path: %q", u)
	}
	if _, err := parseDiscovery(strings.NewReader("<wopi-discovery/>")); err == nil {
		t.Fatal("an empty discovery accepted")
	}
}

func TestAllowed(t *testing.T) {
	list := []string{"172.31.184.0/24", "10.1.2.3"}
	for addr, want := range map[string]bool{"172.31.184.7": true, "10.1.2.3": true, "10.1.2.4": false, "8.8.8.8": false} {
		if got := allowed(list, mustAddr(addr)); got != want {
			t.Errorf("allowed(%s) = %v", addr, got)
		}
	}
	if !allowed(nil, mustAddr("8.8.8.8")) {
		t.Error("an empty list refused")
	}
}

func mustAddr(s string) netip.Addr { return netip.MustParseAddr(s) }
