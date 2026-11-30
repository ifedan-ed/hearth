package sso

import (
	"fmt"
	"testing"

	"hearth/internal/oidc"
)

// TestEntraClaims: Entra's own signals vouch for an address only with the
// entra kind; an overage is seen by its _claim_names; only Entra's codes
// for a removed account count as removal there, while a standard
// provider's invalid_grant always does.
func TestEntraClaims(t *testing.T) {
	email := "ada@hospital.org"
	for _, c := range []struct {
		kind   string
		claims oidc.Claims
		want   bool
	}{
		{ProviderOIDC, oidc.Claims{"email_verified": true}, true},
		{ProviderOIDC, oidc.Claims{"xms_edov": true}, false},
		{ProviderEntra, oidc.Claims{"xms_edov": true}, true},
		{ProviderEntra, oidc.Claims{"xms_edov": false}, false},
		{ProviderEntra, oidc.Claims{"verified_primary_email": []any{"Ada@Hospital.org"}}, true},
		{ProviderEntra, oidc.Claims{"verified_secondary_email": []any{"other@x.org", "ada@hospital.org"}}, true},
		{ProviderEntra, oidc.Claims{"verified_primary_email": []any{"other@hospital.org"}}, false},
		{ProviderEntra, oidc.Claims{}, false},
	} {
		if got := emailVerified(c.kind, c.claims, email); got != c.want {
			t.Errorf("%s %v: %v", c.kind, c.claims, got)
		}
	}
	if emailVerified(ProviderEntra, oidc.Claims{"xms_edov": true}, "") {
		t.Error("no address")
	}
	over := oidc.Claims{"_claim_names": map[string]any{"groups": "src1"}}
	if !groupsOverflowed(over, "groups") || groupsOverflowed(over, "roles") || groupsOverflowed(oidc.Claims{"groups": []any{"a"}}, "groups") {
		t.Error("overage")
	}
	gone := &oidc.GrantError{Codes: []int{50057}}
	spent := &oidc.GrantError{Codes: []int{700082}}
	plain := &oidc.GrantError{}
	if !refusedFor(ProviderEntra, gone) || refusedFor(ProviderEntra, spent) || refusedFor(ProviderEntra, plain) {
		t.Error("entra refusals")
	}
	if !refusedFor(ProviderOIDC, spent) || !refusedFor(ProviderOIDC, plain) || refusedFor(ProviderOIDC, fmt.Errorf("down: %w", oidc.ErrUnavailable)) {
		t.Error("standard refusals")
	}
}
