package signinways

import "testing"

// The defaults keep strangers out and let members use mailed codes.
func TestDefaults(t *testing.T) {
	d := Defaults()
	if !d.EmailCodes || d.Signup != SignupOff || d.SignupOn() {
		t.Fatalf("defaults: %+v", d)
	}
}

// Domains are matched exactly, in any case; none named allows every
// address.
func TestDomainAllowed(t *testing.T) {
	any := Ways{}
	if !any.DomainAllowed("a@anywhere.org") {
		t.Fatal("no domains named, but an address was refused")
	}
	s := Ways{SignupDomains: []string{"hospital.org"}}
	for addr, want := range map[string]bool{
		"ada@hospital.org": true, "Ada@Hospital.ORG": true, " ada@hospital.org ": true,
		"ada@ward.hospital.org": false, "ada@nothospital.org": false, "ada": false, "ada@hospital.org.evil.net": false,
	} {
		if got := s.DomainAllowed(addr); got != want {
			t.Errorf("%q: allowed %v, want %v", addr, got, want)
		}
	}
}

// What an admin types is tidied; what is no domain or no mode is refused.
func TestClean(t *testing.T) {
	got, err := clean(Ways{Signup: SignupApproval, SignupDomains: []string{" @Hospital.org", "uni.example.ac.uk", "hospital.org", ""}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.SignupDomains) != 2 || got.SignupDomains[0] != "hospital.org" || got.SignupDomains[1] != "uni.example.ac.uk" {
		t.Fatalf("domains: %v", got.SignupDomains)
	}
	for _, bad := range []Ways{
		{Signup: "everyone"},
		{Signup: SignupOpen, SignupDomains: []string{"localhost"}},
		{Signup: SignupOpen, SignupDomains: []string{"a b.org"}},
		{Signup: SignupOpen, SignupDomains: []string{"ada@hospital.org"}},
	} {
		if _, err := clean(bad); err == nil {
			t.Errorf("accepted: %+v", bad)
		}
	}
}
