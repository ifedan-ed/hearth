package digest

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/mail/mailtest"
)

func sample(items ...Item) *Report {
	until := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	ch := int64(-3)
	f := Figures{People: People{Accounts: 1234, AccountsChange: &ch, SignIns: 5, PeopleSignedIn: 1},
		System: System{Instances: []Instance{{Release: "dev", Started: until.Add(-30 * time.Minute)}}, DatabaseBytes: 5 << 20}}
	return &Report{Instance: "Home <Cloud>", Origin: "https://hearth.example.org", Since: until.AddDate(0, 0, -7), Until: until,
		Zone: time.UTC, Attention: items, Sections: sections(f, []string{"The certificate of x was not checked: timeout"}, until), Figures: f}
}

// The mail is Hearth's one mail design (its golden parts and rules in
// mailtest): every section with its link, values escaped, and the
// subject saying how many things need attention.
func TestRender(t *testing.T) {
	m, err := Render(sample(Item{Title: "Job <x> failed", Detail: `said "<script>alert(1)</script>"`, Link: "/admin/jobs"}))
	if err != nil {
		t.Fatal(err)
	}
	mailtest.Golden(t, "digest", m)
	if m.Subject != "Home <Cloud> weekly summary: 1 thing needs your attention" {
		t.Fatalf("subject %q", m.Subject)
	}
	for _, w := range []string{"Weekly summary", "23 to 30 November 2026", "- Job <x> failed", "https://hearth.example.org/admin/jobs",
		"Accounts: 1,234 (−3 on the week)", "Sign-ins: 5 by 1 person", "Version: dev, up 30 minutes", "Database: 5.0 MB",
		"Slowest requests: Too few requests to tell", "Not checked: The certificate of x was not checked: timeout",
		"Open Spaces: https://hearth.example.org/spaces", "Change or switch off: https://hearth.example.org/admin/digest"} {
		if !strings.Contains(m.Text, w) {
			t.Errorf("text lacks %q", w)
		}
	}
	h := m.HTML
	if strings.Contains(h, "<script>") || !strings.Contains(h, "&lt;script&gt;") || !strings.Contains(h, "Home &lt;Cloud&gt;") {
		t.Fatal("values not escaped in HTML")
	}
	for _, w := range []string{"Needs your attention", ">People</h2>", ">System</h2>", ">Copilot</h2>", ">Calendar</h2>", ">Notes</h2>",
		">Files</h2>", ">Sharing and Spaces</h2>"} {
		if !strings.Contains(h, w) {
			t.Errorf("HTML lacks %q", w)
		}
	}

	// No items: the calm line, and the subject says so.
	m, _ = Render(sample())
	if !strings.HasSuffix(m.Subject, ": nothing needs your attention") || !strings.Contains(m.HTML, "Nothing needs your attention.") {
		t.Fatalf("no items: %q", m.Subject)
	}
	// Several, and a preview.
	r := sample(Item{Title: "a"}, Item{Title: "b"})
	r.Preview = true
	m, _ = Render(r)
	if m.Subject != "Preview: Home <Cloud> weekly summary: 2 things need your attention" || !strings.Contains(m.HTML, "A preview: the seven days up to now.") {
		t.Fatalf("preview: %q", m.Subject)
	}
}

func TestWords(t *testing.T) {
	for in, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1536: "1.5 KB", 5 << 30: "5.0 GB", 150 << 30: "150 GB", -(1 << 20): "-1.0 MB"} {
		if got := Bytes(in); got != want {
			t.Errorf("Bytes(%d) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[int64]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", -4500: "-4,500"} {
		if got := Num(in); got != want {
			t.Errorf("Num(%d) = %q, want %q", in, got, want)
		}
	}
	berlin, _ := time.LoadLocation("Europe/Berlin")
	a, b := time.Date(2026, 12, 28, 8, 0, 0, 0, berlin), time.Date(2027, 1, 4, 8, 0, 0, 0, berlin)
	if p := period(a, b, berlin); p != "28 December 2026 to 4 January 2027" {
		t.Errorf("period %q", p)
	}
	if p := period(b.AddDate(0, 0, 24), b.AddDate(0, 0, 31), berlin); p != "28 January to 4 February 2027" {
		t.Errorf("period %q", p)
	}
}
