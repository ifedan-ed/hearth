package signing

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
	"hearth/internal/signing/trail"
	"hearth/internal/typst"
)

// typstService is a Service with only Typst (TEST_TYPST and its fonts):
// enough to set records and statements without a database.
func typstService(t testing.TB) *Service {
	t.Helper()
	p := os.Getenv("TEST_TYPST")
	if p == "" {
		t.Skip("TEST_TYPST not set (scripts/fetch-typst.sh)")
	}
	te, err := typst.New(typst.Config{Path: p, Fonts: os.Getenv("TEST_TYPST_FONTS"), Jail: jailtest.Program(t), Workers: 2, Wait: 10 * time.Second, Threads: 2,
		Timeout: time.Minute, MemoryMB: 1536, MaxInput: 16 << 20, MaxFiles: 50, MaxOutput: 32 << 20, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return &Service{d: Deps{Origin: "https://hearth.example.org", Typst: te, Log: slog.New(slog.DiscardHandler)}}
}

func fakeSum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

// hostileNames are what people may be called, or call themselves: Typst
// markup and code of every kind, scripts written right to left, scripts
// none of the Latin fonts have, emoji, control characters and a name
// with no place to break.
var hostileNames = []string{
	`#set page(width: 1pt) [x] "q" $x$ <l> @r ` + "`raw`" + ` \ *b* _i_ = h`,
	`")) #panic("x") /* // #read("/etc/passwd") #import "@preview/x:1.0.0": *`,
	`] } ) #let x = 1 #{ while true {} }`,
	"Adébáyọ̀ Ọláolúwa", "Ọlọ́rúnṣẹ́gun", "أحمد بن علي", "محمد 2026 علي 42", "שלום עליכם", "张伟", "김민준", "देवनागरी नाम", "Ελένη", "Сергей Иванов",
	"Emoji 🙂👩🏽‍⚖️", "ሰላም สวัสดี தமிழ் \ue000", "tab\there\u0000nul‮right-to-left override", strings.Repeat("Verylongname", 20),
}

// hostileExport is a request's trail with signers and events named from
// hostileNames.
func hostileExport(signers, events int) trail.Export {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	disc := fakeSum("d")
	ex := trail.Export{Format: trail.Format, Request: 42, Origin: "https://hearth.example.org", Head: fakeSum("head"),
		Texts:    map[string]string{disc: "I agree to sign electronically.\n#import \"x\": * ][\nSecond paragraph."},
		Document: trail.ExportDocument{Name: `Contract #1 [final] "v2" — العقد.pdf`, OriginalSHA256: fakeSum("o"), SignedSHA256: fakeSum("s"), SignedBytes: 123456, Status: "completed"}}
	for i := 0; i < signers; i++ {
		tm := at.Add(time.Duration(i) * time.Minute)
		ex.Signers = append(ex.Signers, trail.ExportSigner{ID: int64(i + 1), Position: i + 1, Name: hostileNames[i%len(hostileNames)],
			Email: fmt.Sprintf("s%d@example.org", i), Account: hostileNames[(i+3)%len(hostileNames)], Status: "signed",
			Method: []string{VerifyLink, VerifyEmailCode, VerifyAccount}[i%3], Verified: "code to s@example.org", VerifiedAt: &tm,
			ConsentedAt: &tm, Disclosure: disc, SignedAt: &tm})
	}
	for i := 0; i < events; i++ {
		ex.Events = append(ex.Events, trail.Event{Seq: i + 1, At: at.Add(time.Duration(i) * time.Second), Kind: "signed",
			Actor: hostileNames[i%len(hostileNames)], IP: "203.0.113.7", UserAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) " + hostileNames[(i+1)%len(hostileNames)],
			SHA256Before: fakeSum(fmt.Sprint("b", i)), SHA256After: fakeSum(fmt.Sprint("a", i)), Detail: "Signed field ]#{" + fmt.Sprint(i), Hash: fakeSum(fmt.Sprint("e", i))})
	}
	return ex
}

// TestRecordTypstHostile sets records with hostile names and checks that
// they compiled as data: PDF/A-3, the trail attached byte for byte, and
// as many pages as the same record with plain names (markup that ran
// would change the layout: a page 1 pt wide, a panic, a loop).
func TestRecordTypstHostile(t *testing.T) {
	s := typstService(t)
	ctx := context.Background()
	set := func(ex trail.Export) ([]byte, []byte) {
		js, err := json.MarshalIndent(ex, "", " ")
		if err != nil {
			t.Fatal(err)
		}
		pdf, err := s.typeset(ctx, "record.typ", s.recordData(User{DisplayName: hostileNames[0]}, ex), jobFiles{"audit-trail.json": js})
		if err != nil {
			t.Fatal(err)
		}
		return pdf, js
	}
	hostile, js := set(hostileExport(len(hostileNames), 3*len(hostileNames)))
	if !strings.Contains(string(hostile), "<pdfaid:part>3</pdfaid:part>") || !strings.Contains(string(hostile), "<pdfaid:conformance>U</pdfaid:conformance>") {
		t.Error("the record is not PDF/A-3u")
	}
	// Ethiopic, Thai and Tamil have no bundled font and NUL may never be in
	// PDF/A: shown by their code points, with the notice.
	if !strings.Contains(string(hostile), "/AFRelationship /Data") {
		t.Error("the trail is not an associated file")
	}
	if got, _ := attachedJSON(context.Background(), hostile, trail.Format); string(got) != strings.TrimSpace(string(js)) {
		t.Errorf("the attached trail is not the trail given (%d bytes, want %d)", len(got), len(js))
	}
	if text, ok := pdfText(t, hostile); ok {
		for _, want := range []string{"[U+1230]", "[U+0000]", "张伟", "Adébáyọ̀", "#set page(width: 1pt)", `#panic("x")`, "Characters that none of the record's fonts can show"} {
			if !strings.Contains(text, want) {
				t.Errorf("the record's text lacks %q", want)
			}
		}
		// Every word of every name in a script with a font copies out
		// exactly: Arabic and Hebrew letters in their order, none doubled
		// (Noto Sans Arabic's separate dots once doubled them), Yoruba's
		// stacked tones, Devanagari's clusters. pdftotext gives right-to-
		// left words in display order, marked with embedding controls, so
		// words are compared, not whole names; and it may put a space after
		// a stacked tone (its ActualText span), so spaces are left out.
		flat := strings.NewReplacer("\u202a", "", "\u202b", "", "\u202c", "", " ", "").Replace(text)
		for _, name := range []string{"Ọlọ́rúnṣẹ́gun", "Adébáyọ̀ Ọláolúwa", "أحمد بن علي", "محمد 2026 علي 42", "שלום עליכם", "देवनागरी नाम", "김민준", "Ελένη"} {
			for _, w := range strings.Fields(name) {
				if !strings.Contains(flat, w) {
					t.Errorf("the record's text lacks the word %q of %q", w, name)
				}
			}
		}
		for _, doubled := range []string{"عليي", "بنن", "أأحمد"} {
			if strings.Contains(flat, doubled) {
				t.Errorf("the record's text doubles a letter: %q", doubled)
			}
		}
	}
	if out := os.Getenv("RECORD_OUT"); out != "" {
		_ = os.WriteFile(out+"/record-hostile.pdf", hostile, 0o644)
	}
	plain := hostileExport(len(hostileNames), 3*len(hostileNames))
	for i := range plain.Signers {
		plain.Signers[i].Name, plain.Signers[i].Account = "Plain Name", "Plain Name"
	}
	for i := range plain.Events {
		plain.Events[i].Actor = "Plain Name"
	}
	plainPDF, _ := set(plain)
	if a, b := typst.PageCount(hostile), typst.PageCount(plainPDF); a == 0 || a > b+2 || a < b {
		t.Errorf("pages: %d with hostile names, %d with plain ones", a, b)
	}
}

// pdfText is pdf's text by pdftotext, with runs of space made one; ok
// is false where pdftotext is not installed.
func pdfText(t *testing.T, pdf []byte) (string, bool) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		return "", false
	}
	cmd := exec.Command("pdftotext", "-raw", "-", "-")
	cmd.Stdin = bytes.NewReader(pdf)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(out)), " "), true
}

// TestStatementTypstHostile sets a statement whose document name is
// Typst markup.
func TestStatementTypstHostile(t *testing.T) {
	s := typstService(t)
	d := statementDoc{Made: "2026-11-25 12:00:00 UTC", Chain: "intact", Head: fakeSum("h"),
		Records: [][2]string{{"Request", `42, "` + hostileNames[1] + `", status completed`}, {"Original document SHA-256", fakeSum("o")}},
		System:  []string{hostileNames[2]}, Steps: hostileNames[:4], Checks: hostileNames[0]}
	pdf, err := s.typeset(context.Background(), "statement.typ", d, nil)
	if err != nil {
		t.Fatal(err)
	}
	if typst.PageCount(pdf) != 1 || !strings.Contains(string(pdf), "<pdfaid:part>3</pdfaid:part>") {
		t.Errorf("statement: %d pages", typst.PageCount(pdf))
	}
}

// The templates read people's text only through json() and show it as
// text: no eval, no file read but the job's own files, no markup built
// from a string. A change that adds one fails here and must be argued.
func TestTemplatesNeverEvaluateData(t *testing.T) {
	read := regexp.MustCompile(`\b(read|json|yaml|toml|csv|xml|cbor|image|plugin)\("([^"]*)"`)
	allowed := map[string]bool{"record.json": true, "statement.json": true}
	err := fs.WalkDir(templates, "typst", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, _ := templates.ReadFile(p)
		src := string(b)
		for _, bad := range []string{"eval(", "raw(", "include ", "plugin("} {
			if strings.Contains(src, bad) {
				t.Errorf("%s uses %s", p, bad)
			}
		}
		for _, m := range read.FindAllStringSubmatch(src, -1) {
			if !allowed[m[2]] {
				t.Errorf("%s reads %q", p, m[2])
			}
		}
		if strings.Contains(src, "pdf.attach(") && !strings.Contains(src, `pdf.attach(
  "audit-trail.json"`) {
			t.Errorf("%s attaches something other than the trail", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// namedExport is a request's trail as people usually fill it: signers
// and events named from names, an ordinary browser and document name.
func namedExport(signers, events int, names ...string) trail.Export {
	ex := hostileExport(signers, events)
	for i := range ex.Signers {
		ex.Signers[i].Name, ex.Signers[i].Account = names[i%len(names)], names[(i+1)%len(names)]
	}
	for i := range ex.Events {
		ex.Events[i].Actor = names[i%len(names)]
		ex.Events[i].UserAgent = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X)"
	}
	ex.Document.Name = "Contract v2.pdf"
	ex.Texts = map[string]string{ex.Signers[0].Disclosure: "I agree to sign electronically."}
	return ex
}

// BenchmarkRecordTypst is the record's and the statement's time, the
// whole typeset (fonts chosen, job folder, jail, typst, the PDF read
// back): Latin names, Arabic and Chinese names, a long request, and the
// hostile names of every script (docs/performance.md, "Signing records").
func BenchmarkRecordTypst(b *testing.B) {
	s := typstService(b)
	for _, c := range []struct {
		name string
		ex   trail.Export
	}{
		{"latin-2signers-8events", namedExport(2, 8, "Ann Smith", "Bola Adé", "Carl Jones")},
		{"arabic-cjk-2signers-8events", namedExport(2, 8, "أحمد بن علي", "张伟")},
		{"latin-30signers-200events", namedExport(30, 200, "Ann Smith", "Bola Adé", "Carl Jones")},
		{"hostile-2signers-8events", hostileExport(2, 8)},
	} {
		js, _ := json.Marshal(c.ex)
		data := s.recordData(User{DisplayName: "Ann"}, c.ex)
		b.Run(c.name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if _, err := s.typeset(context.Background(), "record.typ", data, jobFiles{"audit-trail.json": js}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	st := statementDoc{Made: "2026-11-25 12:00:00 UTC", Chain: "intact", Head: fakeSum("h"),
		Records: [][2]string{{"Request", `42, "Contract v2", status completed`}, {"Original document SHA-256", fakeSum("o")}},
		System:  []string{"Hearth, a self-hosted document system."}, Steps: []string{"The sender chooses a PDF.", "Each signer signs."}, Checks: "Any PAdES validator checks the signatures."}
	b.Run("statement", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, err := s.typeset(context.Background(), "statement.typ", st, nil); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// typst's quoting in its messages, read back.
func TestTypstUnquote(t *testing.T) {
	for in, want := range map[string]string{`"ሰ"`: "ሰ", `"\u{0}"`: "\x00", `"\u{e31}"`: "ั", `"a\"b\\c\n"`: "a\"b\\c\n", `"x\u{1F600}y"`: "x😀y"} {
		if got, ok := typstUnquote(in); !ok || got != want {
			t.Errorf("%s: %q %v", in, got, ok)
		}
	}
	for _, bad := range []string{``, `"`, `x`, `"\q"`, `"\u{zz}"`, `"\u{12"`, `"\"`} {
		if _, ok := typstUnquote(bad); ok {
			t.Errorf("%s read", bad)
		}
	}
}

// showCodePoints replaces only the texts named, in every string, and
// adds the notice.
func TestShowCodePoints(t *testing.T) {
	js, err := showCodePoints([]byte(`{"a":"ሰላም x","b":["ሰ",{"c":"\u0000"}],"n":3}`), map[string]bool{"ሰ": true, "\x00": true})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	_ = json.Unmarshal(js, &got)
	if got["a"] != "[U+1230]ላም x" || got["b"].([]any)[0] != "[U+1230]" || got["b"].([]any)[1].(map[string]any)["c"] != "[U+0000]" ||
		got["n"] != float64(3) || got["notice"] != codePointNotice {
		t.Errorf("%s", js)
	}
}

// The JSON's escapes are undone before fonts are chosen, so a character
// Go writes escaped (U+2028, a control character) still chooses one.
func TestJSONText(t *testing.T) {
	js, _ := json.Marshal(map[string]string{"a": "x\u2028y\tz<\U0001F642\x01"})
	if got, want := jsonText(js), "{\"a\":\"x\u2028y\tz<\U0001F642\x01\"}"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got := jsonText([]byte(`"\ud83d\ude42 \"q\" \\ \/"`)); got != `"🙂 "q" \ /"` {
		t.Errorf("surrogates and quotes: %q", got)
	}
}

// A record set with the fonts chosen for it is the PDF it is with every
// font, byte for byte but for its times and the identifiers made from them, for names in every script the
// fonts have; for names no font has, every font is used.
func TestRecordChosenFontsSameAsAll(t *testing.T) {
	s := typstService(t)
	for _, names := range [][]string{{"Ann Smith", "Bola Adé"}, {"Adébáyọ̀ Ọláolúwa", "Ọlọ́rúnṣẹ́gun"}, {"أحمد بن علي", "张伟"},
		{"محمد 2026 علي 42", "김민준"}, {"שלום עליכם", "देवनागरी नाम"}, {"Emoji 🙂👩🏽‍⚖️", "Ελένη Сергей"}} {
		ex := namedExport(2, 8, names...)
		js, _ := json.Marshal(ex)
		data, _ := json.Marshal(s.recordData(User{DisplayName: names[0]}, ex))
		fonts := s.fontsFor(data)
		if fonts == nil {
			t.Fatalf("%q: every font chosen", names)
		}
		files := jobFiles{"audit-trail.json": js, "record.json": data}
		var pdfs [2][]byte
		for i, f := range [][]string{fonts, nil} {
			res, err := s.d.Typst.CompileWith(context.Background(), files, "record.typ", typst.Options{Standards: pdfStandard, Fonts: f})
			if err != nil {
				t.Fatalf("%q fonts %q: %v", names, f, err)
			}
			pdfs[i] = typst.Timeless(res.PDF)
		}
		if !bytes.Equal(pdfs[0], pdfs[1]) {
			t.Errorf("%q: the record with fonts %q differs from the one with every font", names, fonts)
		}
	}
	ex := hostileExport(30, 30)
	data, _ := json.Marshal(s.recordData(User{DisplayName: "Ann"}, ex))
	if f := s.fontsFor(data); f != nil {
		t.Errorf("Ethiopic and Thai, which no font has, chose %q, not every font", f)
	}
}
