package orgpolicy

import (
	"context"
	"fmt"

	"hearth/internal/audit"
)

// The regulated preset (docs/plans/organisations.md, O11): one button
// that fills everyone's policy with the strict values of O2 to O8 at
// once, and says what it set. It is a button that fills fields, not a
// mode the code checks: each value stays editable afterwards, and
// everything else in everyone's policy (the mail policy, sign-in through
// the provider, retention) is kept as it was.

// RegulatedKeepDays is how long the preset keeps audit entries: six
// years, as HIPAA keeps its documentation.
const RegulatedKeepDays = 6 * 365

// Regulated is r with the preset's strict values; a value in r that is
// stricter already stays.
func Regulated(r Rules) Rules {
	// Stricter values already there stay.
	if r.TwoFactor {
		r.GraceSignins, r.GraceDays = min(r.GraceSignins, 3), min(r.GraceDays, 14)
	} else {
		r.TwoFactor, r.GraceSignins, r.GraceDays = true, 3, 14
	}
	r.IdleMinutes, r.MaxHours = shortest(r.IdleMinutes, 15), shortest(r.MaxHours, 12)
	if r.E2EE == E2EENone {
		r.E2EE = E2EEDefault
	}
	r.LinkPassword = true
	if r.LinkDays == 0 || r.LinkDays > 30 {
		r.LinkDays = 30
	}
	r.NoGuests, r.NoFederation = true, true
	r.AuditReads = true
	r.NoWebSearch = true
	return r
}

// RegulatedLines say what the preset sets, in the admin's words.
func RegulatedLines() []string {
	return []string{
		"Two-factor required: authenticator app or passkey, 3 sign-ins or 14 days to set it up",
		"Sign out after 15 minutes unused; longest session 12 hours",
		"New folders end-to-end by default",
		"Links need a password and end within 30 days",
		"No guests; no sharing with other servers",
		"Reads audited; audit entries kept 6 years",
		"No web search for the Copilot",
	}
}

// ApplyRegulated saves everyone's policy with the preset's values and
// the ways that count (authenticator app, passkey), recorded as one more
// policy change each. The audit's retention is the caller's
// (internal/readaudit).
func (s *Service) ApplyRegulated(ctx context.Context, actor audit.Actor) (Rules, error) {
	// Everyone's policy as it is (none: the zero policy), so what the
	// preset does not set stays.
	var cur Rules
	list, _, err := s.List(ctx)
	if err != nil {
		return Rules{}, err
	}
	for _, p := range list {
		if p.GroupID == 0 {
			cur = p.Rules
		}
	}
	next := Regulated(cur)
	if err := s.Save(ctx, actor, 0, next); err != nil {
		return Rules{}, fmt.Errorf("regulated preset: %w", err)
	}
	if err := s.SetMethods(ctx, actor, []string{MethodTOTP, MethodPasskey}); err != nil {
		return Rules{}, err
	}
	return next, nil
}
