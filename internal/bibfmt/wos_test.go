package bibfmt

import (
	"strings"
	"testing"
)

func TestWoSRead(t *testing.T) {
	// No file header; the second record starts without the ER of the
	// first; a MEDLINE record's UT is its PMID; an article number stands
	// in for missing pages; Web of Science's own C1 (an address) and DA
	// (the export date) are kept, never read as RIS's; EF ends the file.
	in := "PT J\nAU Zelle, RM\n   van Maris, AJA\nAF Zelle, Rintze M.\n   van Maris, Antonius J. A.\n" +
		"TI Anaplerotic Role for Cytosolic Malic Enzyme in Engineered\n   Saccharomyces cerevisiae Strains\n" +
		"SO APPLIED AND ENVIRONMENTAL MICROBIOLOGY\nC1 [Zelle, RM] Delft Univ Technol, Delft, Netherlands.\n" +
		"   Kluyver Ctr Genom Ind Fermentat, Delft, Netherlands.\nDE malic enzyme; anaplerosis;\n   yeast\n" +
		"PD FEB\nPY 2011\nVL 77\nAR 732\nDI 10.1128/AEM.02132-10\nDA 2021-07-21\nUT WOS:000286597100004\n" +
		"PT J\nAU Smith J\nTI A MEDLINE record\nUT MEDLINE:21148700\nER\nEF\nPT J\nTI After the end\nER\n"
	res, err := Read(WoS, strings.NewReader(in), Limits{})
	if err != nil || len(res.Entries) != 2 {
		t.Fatalf("%v, %d entries, %v", err, len(res.Entries), res.Problems)
	}
	e := &res.Entries[0]
	it := &e.Item
	want(t, "title", it.Title, "Anaplerotic Role for Cytosolic Malic Enzyme in Engineered Saccharomyces cerevisiae Strains")
	want(t, "authors", formatNameComma(it.Author[0])+"; "+formatNameComma(it.Author[1]), "Zelle, Rintze M.; van Maris, Antonius J. A.")
	want(t, "page", it.Page, "732")
	want(t, "date", formatEDTF(it.Issued), "2011-02")
	want(t, "archive", getText(it, "archive_location"), "WOS:000286597100004")
	want(t, "tags", strings.Join(e.Tags, "|"), "malic enzyme|anaplerosis|yeast")
	want(t, "C1", e.Extra["wos:C1"], "[Zelle, RM] Delft Univ Technol, Delft, Netherlands.\nKluyver Ctr Genom Ind Fermentat, Delft, Netherlands.")
	want(t, "DA", e.Extra["wos:DA"], "2021-07-21")
	want(t, "short names kept", e.Extra["wos:AU"], "Zelle, RM\nvan Maris, AJA")
	if it.PublisherPlace != "" || getText(it, "event-place") != "" {
		t.Errorf("C1 read as a place: %+v", it)
	}
	m := &res.Entries[1].Item
	want(t, "PMID", m.PMID, "21148700")
	want(t, "initials", formatNameComma(m.Author[0]), "Smith, J")
}

func TestWoSNoRecords(t *testing.T) {
	res, err := Read(WoS, strings.NewReader("FN Clarivate Analytics Web of Science\nVR 1.0\nEF\n"), Limits{})
	if err != nil || len(res.Entries) != 0 || len(res.Problems) != 0 {
		t.Errorf("%v %+v", err, res)
	}
}
