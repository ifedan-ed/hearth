package orgpolicy_test

import (
	"slices"
	"testing"

	"hearth/internal/db/store"
	"hearth/internal/orgpolicy"
)

// TestCombineMail: the strictest mail policy wins; two lists of domains
// allow only what both allow; the native mailbox is the caller's.
func TestCombineMail(t *testing.T) {
	row := func(mode string, d ...string) store.PoliciesForRow {
		return store.PoliciesForRow{MailMode: mode, MailDomains: d}
	}
	for _, c := range []struct {
		rows    []store.PoliciesForRow
		mode    string
		domains []string
	}{
		{nil, "", nil},
		{[]store.PoliciesForRow{row(""), row("domains", "a.org", "b.org")}, "domains", []string{"a.org", "b.org"}},
		{[]store.PoliciesForRow{row("domains", "a.org", "b.org"), row("domains", "b.org", "c.org")}, "domains", []string{"b.org"}},
		{[]store.PoliciesForRow{row("domains", "a.org"), row("organisation")}, "organisation", nil},
		{[]store.PoliciesForRow{row("organisation"), row("domains", "a.org"), row("")}, "organisation", nil},
	} {
		e := orgpolicy.Combine(c.rows)
		if e.MailMode != c.mode || (c.mode == "domains" && !slices.Equal(e.MailDomains, c.domains)) {
			t.Errorf("%v: %q %v", c.rows, e.MailMode, e.MailDomains)
		}
	}
	e := orgpolicy.Combine([]store.PoliciesForRow{row("domains", "hospital.org")})
	if !e.MailAllows("Ada@Hospital.org") || e.MailAllows("ada@gmail.com") || e.MailAllows("nodomain") {
		t.Fatal("domains")
	}
	if (orgpolicy.Effective{MailMode: "organisation"}).MailAllows("ada@hospital.org") || !(orgpolicy.Effective{}).MailAllows("x@y.z") {
		t.Fatal("modes")
	}
}
