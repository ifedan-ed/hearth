package orgpolicy_test

import (
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/orgpolicy"
)

// TestCombineE2EE: the strictest encryption policy wins whatever the
// order (required over default over none), and no policy is none.
func TestCombineE2EE(t *testing.T) {
	row := func(mode string) store.PoliciesForRow { return store.PoliciesForRow{E2ee: mode} }
	for _, c := range []struct {
		rows []store.PoliciesForRow
		want string
	}{
		{nil, ""},
		{[]store.PoliciesForRow{row("")}, ""},
		{[]store.PoliciesForRow{row(""), row("default")}, "default"},
		{[]store.PoliciesForRow{row("default"), row("")}, "default"},
		{[]store.PoliciesForRow{row("required"), row("default"), row("")}, "required"},
		{[]store.PoliciesForRow{row(""), row("default"), row("required")}, "required"},
	} {
		if got := orgpolicy.Combine(c.rows).E2EE; got != c.want {
			t.Errorf("%v: %q, want %q", c.rows, got, c.want)
		}
	}
}

// TestCombineSharing: any switch on wins and the shorter number of days;
// a link is judged by its password and its end from when it was made.
func TestCombineSharing(t *testing.T) {
	e := orgpolicy.Combine([]store.PoliciesForRow{{LinkDays: 30}, {LinkPassword: true, LinkDays: 7}, {NoGuests: true}, {}})
	want := orgpolicy.Sharing{LinkPassword: true, LinkDays: 7, NoGuests: true}
	if e.Sharing != want {
		t.Fatalf("combined %+v, want %+v", e.Sharing, want)
	}
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	in := func(d int) *time.Time { t := now.Add(time.Duration(d) * 24 * time.Hour); return &t }
	if _, err := want.NewLink(false, nil, now); err != orgpolicy.ErrLinkPassword {
		t.Fatalf("no password: %v", err)
	}
	if end, err := want.NewLink(true, nil, now); err != nil || !end.Equal(*in(7)) {
		t.Fatalf("no end: %v %v", end, err)
	}
	if _, err := want.NewLink(true, in(8), now); err != orgpolicy.ErrLinkEnd {
		t.Fatalf("too late: %v", err)
	}
	if end, err := want.NewLink(true, in(3), now); err != nil || !end.Equal(*in(3)) {
		t.Fatalf("in time: %v %v", end, err)
	}
	if !want.LinkWorks(true, now, in(7)) || want.LinkWorks(true, now, nil) || want.LinkWorks(false, now, in(1)) || want.LinkWorks(true, now, in(8)) {
		t.Fatal("works")
	}
	// A link to the last day allowed works, though the database dates it
	// from the start of its transaction, before its end was reckoned.
	if last, err := want.NewLink(true, nil, now); err != nil || !want.LinkWorks(true, now.Add(-50*time.Millisecond), last) {
		t.Errorf("a link to the last day: %v %v", last, err)
	}
	if (orgpolicy.Sharing{NoLinks: true}).LinkWorks(true, now, in(1)) || !(orgpolicy.Sharing{}).LinkWorks(false, now, nil) {
		t.Fatal("switches")
	}
	// Watermarks: any policy's switch wins; Office's needs one of the two.
	m := orgpolicy.Combine([]store.PoliciesForRow{{WatermarkLinks: true}, {WatermarkOffice: true}, {}}).Sharing
	if !m.WatermarkLinks || m.WatermarkViews || !m.OfficeMarked() || (orgpolicy.Sharing{WatermarkOffice: true}).OfficeMarked() {
		t.Fatalf("watermarks: %+v", m)
	}
	if _, err := (orgpolicy.Sharing{NoLinks: true}).NewLink(true, nil, now); err != orgpolicy.ErrNoLinks {
		t.Fatal(err)
	}
}

// TestCombineAI: off and no web search if any; two model lists allow
// only what both name, and none in common allows nothing; areas add up.
func TestCombineAI(t *testing.T) {
	row := func(off bool, models []string, noWeb bool, areas ...string) store.PoliciesForRow {
		return store.PoliciesForRow{CopilotOff: off, AiModels: models, NoWebSearch: noWeb, AiOffAreas: areas}
	}
	e := orgpolicy.Combine([]store.PoliciesForRow{row(false, nil, false), row(false, []string{"a", "b"}, true, "mail"), row(false, []string{"b", "c"}, false, "files", "mail")})
	if e.AI.CopilotOff || !e.AI.NoWebSearch || !e.AI.Allows("b") || e.AI.Allows("a") || e.AI.Allows("c") || len(e.AI.OffAreas) != 2 {
		t.Fatalf("combined %+v", e.AI)
	}
	none := orgpolicy.Combine([]store.PoliciesForRow{row(false, []string{"a"}, false), row(false, []string{"b"}, false)})
	if none.AI.Allows("a") || none.AI.Allows("b") || len(none.AI.Models) == 0 {
		t.Fatalf("nothing in common: %+v", none.AI)
	}
	if !(orgpolicy.Combine(nil).AI.Allows("anything")) {
		t.Fatal("no policy allows any model")
	}
	if m, err := orgpolicy.ModelsFromJSON([]byte(`[["a","b"],["b"]]`)); err != nil || len(m) != 1 || m[0] != "b" {
		t.Fatalf("from the statement: %v %v", m, err)
	}
	if m, _ := orgpolicy.ModelsFromJSON([]byte(`[]`)); m != nil {
		t.Fatalf("no lists: %v", m)
	}
}

// TestRegulated: the preset sets the strict values and keeps a stricter
// end of links and an encryption policy already required.
func TestRegulated(t *testing.T) {
	r := orgpolicy.Regulated(orgpolicy.Rules{E2EE: orgpolicy.E2EERequired, Sharing: orgpolicy.Sharing{LinkDays: 7}, MailMode: orgpolicy.MailOrganisation})
	if !r.TwoFactor || r.IdleMinutes != 15 || r.MaxHours != 12 || r.E2EE != orgpolicy.E2EERequired || r.LinkDays != 7 || !r.LinkPassword ||
		!r.NoGuests || !r.NoFederation || !r.AuditReads || !r.NoWebSearch || r.MailMode != orgpolicy.MailOrganisation {
		t.Fatalf("preset: %+v", r)
	}
	if r := orgpolicy.Regulated(orgpolicy.Rules{}); r.E2EE != orgpolicy.E2EEDefault || r.LinkDays != 30 {
		t.Fatalf("from nothing: %+v", r)
	}
}
