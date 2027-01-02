package bibfmt

import (
	"strings"
	"testing"

	"hearth/internal/csl"
)

func TestDecodeLaTeX(t *testing.T) {
	for in, out := range map[string]string{
		`{\"{o}}`: "ö", `\"{o}`: "ö", `{\'e}cole`: "école", `\&`: "&", `a--b`: "a–b", `a---b`: "a—b", `{\o}`: "ø",
		`\ss{}`: "ß", `Stra\ss e`: "Straße", `{\c{C}}etinkaya`: "Çetinkaya", `Aks{\i}n`: "Aksın", `Ji{\v{r}}{\'{\i}}`: "Jiří",
		`{T}he {DNA} of \emph{Homo}`: "The DNA of Homo", "``quoted''": "“quoted”", `50\% \$ \# \_`: "50% $ # _",
		`NF-$\kappa$B`: "NF-κB", `H$_2$O`: "H₂O", `$\Sigma^{0}$`: "Σ⁰", `\LaTeX`: "LaTeX", `\v c`: "č", `\~n`: "ñ",
		`Angew.~Chem.`: "Angew. Chem.", `\href{http://x}{text}`: "text", `\enquote{hi}`: "“hi”",
	} {
		if got := decodeLaTeX(in); got != out {
			t.Errorf("decodeLaTeX(%q) = %q, want %q", in, got, out)
		}
	}
	// Unbounded nesting does not recurse without end.
	deep := strings.Repeat(`\'{`, 10000) + "e" + strings.Repeat("}", 10000)
	if got := decodeLaTeX(deep); !strings.Contains(got, "e") {
		t.Errorf("deep accents lost the letter: %q", got[:min(40, len(got))])
	}
}

func TestEncodeLaTeX(t *testing.T) {
	for _, s := range []string{"50% & $5 #1 a_b {x} ~ ^ \\ <a>|", "C--H bonds", "plain Ünïcode – dash"} {
		if got := decodeLaTeX(encodeLaTeX(s)); got != s {
			t.Errorf("decode(encode(%q)) = %q", s, got)
		}
	}
	want(t, "protectCaps", protectCaps("The DNA of Parkinson's disease in iPhone users"), "The {DNA} of {Parkinson}'s disease in {iPhone} users")
	want(t, "first word", protectCaps("MRI findings"), "{MRI} findings")
}

func TestNames(t *testing.T) {
	for in, out := range map[string]csl.Name{
		"van der Berg, Jan":         {NonDroppingParticle: "van der", Family: "Berg", Given: "Jan"},
		"Smith, John, Jr.":          {Family: "Smith", Given: "John", Suffix: "Jr."},
		"World Health Organization": {Literal: "World Health Organization"},
		"de la Cruz, María":         {NonDroppingParticle: "de la", Family: "Cruz", Given: "María"},
	} {
		if got := parseNameComma(in); got != out {
			t.Errorf("parseNameComma(%q) = %+v", in, got)
		}
	}
	for in, out := range map[string]csl.Name{
		"{World Health Organization}": {Literal: "World Health Organization"},
		"Ludwig van Beethoven":        {Given: "Ludwig", NonDroppingParticle: "van", Family: "Beethoven"},
		"von Hicks, III, Michael":     {NonDroppingParticle: "von", Family: "Hicks", Suffix: "III", Given: "Michael"},
		`P\"{a}ckert, M.`:             {Family: "Päckert", Given: "M."},
		"Milton {Abramowitz}":         {Given: "Milton", Family: "Abramowitz"},
		`{\'E}mile Zola`:              {Given: "Émile", Family: "Zola"},
		"~":                           {},
		"}":                           {},
	} {
		if got := parseNameBibTeX(in); got != out {
			t.Errorf("parseNameBibTeX(%q) = %+v", in, got)
		}
	}
	if got := splitBibNames("A and {Barnes and Noble} AND C"); len(got) != 3 || got[1] != "{Barnes and Noble}" {
		t.Errorf("splitBibNames: %q", got)
	}
}

func TestDates(t *testing.T) {
	for in, out := range map[string]string{
		"2019-06-10": "2019-06-10", "2019-06": "2019-06", "2019": "2019", "2019 Jun 10": "2019-06-10", "June 10, 2019": "2019-06-10",
		"10 June 2019": "2019-06-10", "October 2006": "2006-10", "2019 Jan-Feb": "2019-01", "06/10/2019": "2019-06-10",
		"10.06.2019": "2019-06-10", "2019-06-10/2019-06-12": "2019-06-10/2019-06-12", "1998-1999": "1998/1999",
		"2016-03-22 04:55:27": "2016-03-22", "Spring 2019": "2019", "in press": "in press",
	} {
		if got := formatEDTF(parseDate(in)); got != out {
			t.Errorf("parseDate(%q) = %q, want %q", in, got, out)
		}
	}
	for _, c := range []struct{ da, py, want string }{
		{"2019/06/10/", "", "2019-06-10"}, {"", "2019///", "2019"}, {"Mar 3", "2015", "2015-03-03"}, {"/06/10/", "2019", "2019-06-10"},
		{"1950/01/01", "", "1950-01-01"},
	} {
		if got := formatEDTF(risIssued(c.da, c.py, "")); got != c.want {
			t.Errorf("risIssued(%q, %q) = %q, want %q", c.da, c.py, got, c.want)
		}
	}
}

func TestDetect(t *testing.T) {
	for _, c := range []struct {
		name, head string
		want       Format
	}{
		{"x.txt", "TY  - JOUR\nTI  - x\n", RIS},
		{"x.nbib", "\nPMID- 123\nOWN - NLM\n", MEDLINE},
		{"x.txt", "PMID- 123\nTI  - x", MEDLINE},
		{"x.bib", "% comment\n@article{k, title={x}}", BibTeX},
		{"x.bib", "@article{k, journaltitle={x}}", BibLaTeX},
		{"x.json", `[{"id": "a", "type": "book"}]`, CSLJSON},
		{"x.xml", `<?xml version="1.0"?><xml><records><record>`, EndNoteXML},
		{"x.xml", `<?xml version="1.0"?><!DOCTYPE PubmedArticleSet><PubmedArticleSet>`, PubMedXML},
		{"x.xml", `<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">`, ZoteroRDF},
		{"export.ris", "\xef\xbb\xbfgarbage", RIS},
		// The three read-only formats, each beside the ones it could be
		// taken for.
		{"citation.txt", "%0 Journal Article\n%T x\n%A Smith, J\n", Refer},
		{"x.txt", "\n  %T Corn\n%A Newman, W. H.\n", Refer},
		{"x.enw", "garbage", Refer},
		{"x.bib", "% comment\n%A not refer, one tag line only\n@article{k, title={x}}", BibTeX},
		{"savedrecs.txt", "\xef\xbb\xbfFN Clarivate Analytics Web of Science\nVR 1.0\nPT J\n", WoS},
		{"x.txt", "PT J\nAU Smith, J\nTI x\nER\n", WoS},
		{"x.ciw", "garbage", WoS},
		{"x.txt", "TY  - JOUR\nTI  - x\nAU  - Smith, J\nER  - \n", RIS},
		{"x.txt", "PMID- 123\nTI  - x\nAU  - Smith J\n", MEDLINE},
		{"x.csv", "\xef\xbb\xbf\"Key\",\"Item Type\",\"Publication Year\",\"Author\",\"Title\"\n", CSV},
		{"x.txt", "Authors;Title;Year;DOI\n", CSV},
		{"x.csv", "garbage", CSV},
		{"x.json", `[{"title": "x", "author": [{"family": "Smith"}]}]`, CSLJSON},
		{"x.xml", `<?xml version="1.0"?><xml><records><record><titles><title>%0 x</title>`, EndNoteXML},
	} {
		if got, ok := Detect(c.name, []byte(c.head)); !ok || got != c.want {
			t.Errorf("Detect(%q, %q) = %q %v, want %q", c.name, c.head, got, ok, c.want)
		}
	}
	if f, ok := Detect("photo.jpg", []byte("\xff\xd8\xff\xe0garbage")); ok {
		t.Errorf("a JPEG detected as %q", f)
	}
	// Not references: a PDF (whose first line starts with %), a price
	// list with a Title column but nothing else a reference has, a
	// RIS-like line, a Web of Science header without a record.
	for _, head := range []string{"%PDF-1.7\n%\xe2\xe3\xcf\xd3\n", "Title,Price\nTea,3\n", "FN x\n", "PT J\nnot a tag\n"} {
		if f, ok := Detect("x.txt", []byte(head)); ok {
			t.Errorf("%q detected as %q", head, f)
		}
	}
}
