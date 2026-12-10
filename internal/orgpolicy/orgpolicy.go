// Package orgpolicy is an organisation's security policies
// (docs/plans/organisations.md, O2 and O3): set for everyone or for a
// group, off unless an admin saves one. A person's policy is the
// strictest of the ones that cover them, made by one function (Combine)
// that sign-in and sessions both use, from one statement (For).
//
// One Hearth is one organisation: "everyone" is the whole instance, and
// groups are its parts. Guests are not covered (they sign in only with a
// mailed code); callers leave them out.
package orgpolicy

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// The ways a two-factor policy may count (the instance's one setting).
const (
	MethodTOTP      = "totp"
	MethodPasskey   = "passkey"
	MethodEmailCode = "email_code"
)

// AllMethods are the ways in the order the screens offer them.
var AllMethods = []string{MethodTOTP, MethodPasskey, MethodEmailCode}

// DefaultMethods are the ways that count until an admin chooses: the two
// that prove more than a mailbox.
var DefaultMethods = []string{MethodTOTP, MethodPasskey}

// methodsOf is the stored choice, or DefaultMethods when there is none.
func methodsOf(stored []string) []string {
	if len(stored) == 0 {
		return DefaultMethods
	}
	return stored
}

// Rules are one policy's fields, for everyone or a group.
type Rules struct {
	TwoFactor bool `json:"twoFactor"`
	// GraceSignins and GraceDays: how long a covered person without a way
	// set up may still sign in; whichever ends first. 0 and 0: none.
	GraceSignins int `json:"graceSignins" minimum:"0" maximum:"100"`
	GraceDays    int `json:"graceDays" minimum:"0" maximum:"365"`
	// IdleMinutes: a browser signs out after this long unused (the apps
	// lock instead); 0 is off, else 5 to 1440 (O3).
	IdleMinutes int `json:"idleMinutes,omitempty" minimum:"0" maximum:"1440"`
	// MaxHours: a browser's session ends this long after sign-in at the
	// latest (never the apps'); 0 is off (SESSION_MAX_DAYS alone).
	MaxHours int `json:"maxHours,omitempty" minimum:"0" maximum:"8760"`
	// SSOOnly: the people covered sign in only through the
	// organisation's identity provider (O10a, internal/sso), while it is
	// switched on. Hearth's admins keep their own sign-in.
	SSOOnly bool `json:"ssoOnly,omitempty"`
	// MailMode: which mailboxes the people covered may use besides their
	// own Hearth Mail one (internal/mailapp enforces it): "" any,
	// "domains" only addresses on MailDomains, "organisation" none.
	MailMode    string   `json:"mailMode,omitempty" enum:",domains,organisation"`
	MailDomains []string `json:"mailDomains,omitempty" maxItems:"50"`
	// E2EE: the folders the people covered make at the top of their own
	// files (O4): "" as they choose, "default" end to end unless they
	// turn it off, "required" end to end only (internal/files refuses a
	// plain one). Never encryption at rest for the whole server.
	E2EE string `json:"e2ee,omitempty" enum:",default,required"`
	Sharing
	// AuditReads: what the people covered open and download is recorded
	// for the admins (O6, internal/readaudit). Off by default: it is
	// personal data about staff.
	AuditReads bool `json:"auditReads,omitempty"`
	// KeepDays: the people's deleted files and old versions are kept at
	// least this many days (O7, internal/files retention.go); 0 as Hearth
	// keeps them anyway.
	KeepDays int `json:"keepDays,omitempty" minimum:"0" maximum:"36500"`
	AI
}

// Encryption policies (O4), from the least strict.
const (
	E2EENone     = ""
	E2EEDefault  = "default"
	E2EERequired = "required"
)

// e2eeRank orders the encryption policies by strictness.
func e2eeRank(mode string) int {
	switch mode {
	case E2EERequired:
		return 2
	case E2EEDefault:
		return 1
	}
	return 0
}

// Mail modes, from the least strict.
const (
	MailAny          = ""
	MailDomains      = "domains"
	MailOrganisation = "organisation"
)

// Effective is a person's policy: the strictest of everyone's and their
// groups'. The zero value is no policy at all.
type Effective struct {
	TwoFactor    bool
	GraceSignins int
	GraceDays    int
	// Methods are the ways that count (the instance's setting).
	Methods []string
	// IdleMinutes and MaxHours: the shortest of the policies that set
	// one; 0 for none (O3).
	IdleMinutes int
	MaxHours    int
	// SSOOnly: some policy covering the person makes the provider their
	// only way in.
	SSOOnly bool
	// MailMode and MailDomains: the strictest mail policy; under
	// "domains" only domains every such policy allows.
	MailMode    string
	MailDomains []string
	// E2EE: the strictest encryption policy for new top folders (O4).
	E2EE string
	// Sharing: the strictest sharing policy (O5, sharing.go).
	Sharing Sharing
	// AuditReads: some policy covering the person audits reads (O6).
	AuditReads bool
	// KeepDays: the longest retention of the policies covering them (O7).
	KeepDays int
	// AI: the strictest AI policy (O8, ai.go).
	AI AI
}

// MailAllows says whether a mailbox at address may be used besides the
// person's own Hearth Mail one (which every mode allows).
func (e Effective) MailAllows(address string) bool {
	switch e.MailMode {
	case MailOrganisation:
		return false
	case MailDomains:
		_, domain, ok := strings.Cut(strings.ToLower(strings.TrimSpace(address)), "@")
		return ok && slices.Contains(e.MailDomains, domain)
	}
	return true
}

// combineMail is the stricter of two mail policies: organisation beats
// domains beats any; two domain lists allow only what both allow.
func combineMail(mode string, domains []string, rmode string, rdomains []string) (string, []string) {
	switch {
	case mode == MailOrganisation || rmode == MailAny:
		return mode, domains
	case rmode == MailOrganisation || mode == MailAny:
		return rmode, slices.Clone(rdomains)
	}
	both := []string{}
	for _, d := range domains {
		if slices.Contains(rdomains, d) {
			both = append(both, d)
		}
	}
	return MailDomains, both
}

// shortest is the smaller of two limits where 0 means none.
func shortest(a, b int) int {
	switch {
	case a == 0:
		return b
	case b == 0:
		return a
	}
	return min(a, b)
}

// Combine makes a person's policy from the ones covering them: required
// if any requires; the shortest grace of those that require (a grace of
// a policy that does not require two-factor says nothing); the shortest
// idle and session limits of those that set one; the provider as the
// only way in if any says so; the strictest mail and encryption policies.
func Combine(rows []store.PoliciesForRow) Effective {
	var e Effective
	for _, r := range rows {
		e.Methods = methodsOf(r.Methods)
		e.IdleMinutes = shortest(e.IdleMinutes, int(r.IdleMinutes))
		e.MaxHours = shortest(e.MaxHours, int(r.MaxHours))
		e.SSOOnly = e.SSOOnly || r.SsoOnly
		e.MailMode, e.MailDomains = combineMail(e.MailMode, e.MailDomains, r.MailMode, r.MailDomains)
		if e2eeRank(r.E2ee) > e2eeRank(e.E2EE) {
			e.E2EE = r.E2ee
		}
		e.AuditReads = e.AuditReads || r.AuditReads
		e.KeepDays = max(e.KeepDays, int(r.KeepDays))
		e.AI = e.AI.stricter(AI{CopilotOff: r.CopilotOff, Models: r.AiModels, NoWebSearch: r.NoWebSearch, OffAreas: r.AiOffAreas})
		e.Sharing = e.Sharing.stricter(Sharing{NoLinks: r.NoLinks, NoPublish: r.NoPublish, LinkPassword: r.LinkPassword, LinkDays: int(r.LinkDays),
			NoFederation: r.NoFederation, NoGuests: r.NoGuests, WatermarkLinks: r.WatermarkLinks, WatermarkViews: r.WatermarkViews,
			WatermarkOffice: r.WatermarkOffice})
		if !r.TwoFactor {
			continue
		}
		if !e.TwoFactor {
			e.TwoFactor, e.GraceSignins, e.GraceDays = true, int(r.GraceSignins), int(r.GraceDays)
			continue
		}
		e.GraceSignins = min(e.GraceSignins, int(r.GraceSignins))
		e.GraceDays = min(e.GraceDays, int(r.GraceDays))
	}
	return e
}

// For is the policy of the person userID, in one statement.
func For(ctx context.Context, q *store.Queries, userID int64) (Effective, error) {
	rows, err := q.PoliciesFor(ctx, userID)
	if err != nil {
		return Effective{}, err
	}
	return Combine(rows), nil
}

// Allows says whether a way counts under the policy.
func (e Effective) Allows(method string) bool { return slices.Contains(e.Methods, method) }

// GraceOver says whether a grace period that began at first and has had
// signins sign-ins (this one included) has ended at now.
func (e Effective) GraceOver(first time.Time, signins int, now time.Time) bool {
	return signins > e.GraceSignins || !now.Before(first.Add(time.Duration(e.GraceDays)*24*time.Hour))
}

// Policy is one saved policy as Administration, Security lists it.
type Policy struct {
	// GroupID is 0 for everyone.
	GroupID   int64  `json:"groupId"`
	GroupName string `json:"groupName"`
	Rules
	UpdatedAt time.Time `json:"updatedAt"`
	// PlainFolders: under an encryption policy, the folders at the top of
	// the covered people's files that are not end to end (made before;
	// moved by their owners, never encrypted by Hearth).
	PlainFolders int64 `json:"plainFolders,omitempty"`
	// LinksStopped: under a sharing policy, the links of the covered
	// people that no longer work under it (O5).
	LinksStopped int64 `json:"linksStopped,omitempty"`
}

// Service reads and saves the policies (Administration, Security).
type Service struct {
	pool *pgxpool.Pool
	// changed hears of every saved change (sessions' limits follow it,
	// O3); called after the commit.
	changed []func(ctx context.Context)
	// held hears of people's holds put on and released (OnHold).
	held []func(ctx context.Context, c HoldChange)
}

// New makes the Service.
func New(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// OnChanged adds a listener of saved changes. Called at start-up only.
func (s *Service) OnChanged(f func(ctx context.Context)) { s.changed = append(s.changed, f) }

func (s *Service) tell(ctx context.Context) {
	for _, f := range s.changed {
		f(context.WithoutCancel(ctx))
	}
}

// List is every saved policy, everyone's first, and the allowed ways.
func (s *Service) List(ctx context.Context) ([]Policy, []string, error) {
	q := store.New(s.pool)
	rows, err := q.ListPolicies(ctx)
	if err != nil {
		return nil, nil, err
	}
	stored, err := q.SecurityMethods(ctx)
	if err != nil {
		return nil, nil, err
	}
	methods := DefaultMethods
	if len(stored) > 0 {
		methods = methodsOf(stored[0])
	}
	out := make([]Policy, len(rows))
	for i, r := range rows {
		out[i] = Policy{GroupName: r.GroupName, UpdatedAt: r.UpdatedAt,
			Rules: Rules{TwoFactor: r.TwoFactor, GraceSignins: int(r.GraceSignins), GraceDays: int(r.GraceDays),
				IdleMinutes: int(r.IdleMinutes), MaxHours: int(r.MaxHours), SSOOnly: r.SsoOnly,
				MailMode: r.MailMode, MailDomains: r.MailDomains, E2EE: r.E2ee,
				Sharing: Sharing{NoLinks: r.NoLinks, NoPublish: r.NoPublish, LinkPassword: r.LinkPassword, LinkDays: int(r.LinkDays), NoFederation: r.NoFederation, NoGuests: r.NoGuests,
					WatermarkLinks: r.WatermarkLinks, WatermarkViews: r.WatermarkViews, WatermarkOffice: r.WatermarkOffice}, AuditReads: r.AuditReads, KeepDays: int(r.KeepDays),
				AI: AI{CopilotOff: r.CopilotOff, Models: r.AiModels, NoWebSearch: r.NoWebSearch, OffAreas: r.AiOffAreas}}}
		if r.GroupID != nil {
			out[i].GroupID = *r.GroupID
		}
		if r.E2ee != E2EENone {
			if out[i].PlainFolders, err = q.PlainTopFolders(ctx, r.GroupID); err != nil {
				return nil, nil, err
			}
		}
		if sh := out[i].Sharing; sh.limitsLinks() {
			if out[i].LinksStopped, err = q.LinksStopped(ctx, store.LinksStoppedParams{GroupID: r.GroupID, NoLinks: sh.NoLinks, NoPublish: sh.NoPublish,
				NeedPassword: sh.LinkPassword, Days: int32(sh.LinkDays)}); err != nil {
				return nil, nil, err
			}
		}
	}
	return out, methods, nil
}

func scopeOf(groupID int64) *int64 {
	if groupID == 0 {
		return nil
	}
	return &groupID
}

// scopeWatched is who a policy's change can move: everyone for
// everyone's policy (groupID 0), else the group's members.
func scopeWatched(groupID int64) Scope {
	return Scope{Everyone: groupID == 0, Group: groupID}
}

func targetOf(groupID int64, name string) audit.Target {
	if groupID == 0 {
		return audit.Target{Type: "policy", Name: "Everyone"}
	}
	return audit.Target{Type: "group", ID: groupID, Name: name}
}

func rulesOf(p store.SecurityPolicy) map[string]any {
	return map[string]any{"twoFactor": p.TwoFactor, "graceSignins": p.GraceSignins, "graceDays": p.GraceDays,
		"idleMinutes": p.IdleMinutes, "maxHours": p.MaxHours, "ssoOnly": p.SsoOnly, "mailMode": p.MailMode, "mailDomains": p.MailDomains, "e2ee": p.E2ee,
		"noLinks": p.NoLinks, "linkPassword": p.LinkPassword, "linkDays": p.LinkDays, "noFederation": p.NoFederation, "noGuests": p.NoGuests, "auditReads": p.AuditReads, "keepDays": p.KeepDays,
		"copilotOff": p.CopilotOff, "aiModels": p.AiModels, "noWebSearch": p.NoWebSearch, "aiOffAreas": p.AiOffAreas,
		"watermarkLinks": p.WatermarkLinks, "watermarkViews": p.WatermarkViews, "watermarkOffice": p.WatermarkOffice, "noPublish": p.NoPublish}
}

// Save sets the policy for everyone (groupID 0) or a group, recording
// the fields before and after in the audit log.
func (s *Service) Save(ctx context.Context, actor audit.Actor, groupID int64, r Rules) error {
	if r.GraceSignins < 0 || r.GraceSignins > 100 || r.GraceDays < 0 || r.GraceDays > 365 {
		return fault.Invalid("grace", "Out of range")
	}
	if r.IdleMinutes != 0 && (r.IdleMinutes < 5 || r.IdleMinutes > 1440) {
		return fault.Invalid("idle_minutes", "Use 5 to 1440 minutes, or 0 for off")
	}
	if r.MaxHours < 0 || r.MaxHours > 8760 {
		return fault.Invalid("max_hours", "Out of range")
	}
	models, areas, aiErr := cleanAI(r.AI)
	if aiErr != nil {
		return aiErr
	}
	r.AI.Models, r.AI.OffAreas = models, areas
	if r.KeepDays < 0 || r.KeepDays > 36500 {
		return fault.Invalid("keep_days", "Use 1 to 36500 days, or 0")
	}
	if r.LinkDays < 0 || r.LinkDays > 365 {
		return fault.Invalid("link_days", "Use 1 to 365 days, or 0 for no limit")
	}
	if e2eeRank(r.E2EE) == 0 && r.E2EE != E2EENone {
		return fault.Invalid("e2ee", "Not an encryption policy")
	}
	var err error
	if r.MailMode, r.MailDomains, err = cleanMail(r.MailMode, r.MailDomains); err != nil {
		return err
	}
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		watch, err := WatchE2EE(ctx, q, scopeWatched(groupID))
		if err != nil {
			return err
		}
		name := ""
		if groupID != 0 {
			g, err := q.GetGroup(ctx, groupID)
			if db.NotFound(err) {
				return fault.NotFound
			}
			if err != nil {
				return err
			}
			name = g.Name
		}
		before := map[string]any{}
		old, err := q.GetPolicyByGroup(ctx, scopeOf(groupID))
		var saved store.SecurityPolicy
		switch {
		case db.NotFound(err):
			saved, err = q.InsertPolicy(ctx, store.InsertPolicyParams{GroupID: scopeOf(groupID), TwoFactor: r.TwoFactor,
				GraceSignins: int32(r.GraceSignins), GraceDays: int32(r.GraceDays), IdleMinutes: int32(r.IdleMinutes), MaxHours: int32(r.MaxHours), SsoOnly: r.SSOOnly,
				MailMode: r.MailMode, MailDomains: r.MailDomains, E2ee: r.E2EE,
				NoLinks: r.NoLinks, LinkPassword: r.LinkPassword, LinkDays: int32(r.LinkDays), NoFederation: r.NoFederation, NoGuests: r.NoGuests, AuditReads: r.AuditReads, KeepDays: int32(r.KeepDays),
				CopilotOff: r.CopilotOff, AiModels: r.AI.Models, NoWebSearch: r.NoWebSearch, AiOffAreas: r.AI.OffAreas,
				WatermarkLinks: r.WatermarkLinks, WatermarkViews: r.WatermarkViews, WatermarkOffice: r.WatermarkOffice, NoPublish: r.NoPublish})
		case err == nil:
			before = rulesOf(old)
			saved, err = q.UpdatePolicy(ctx, store.UpdatePolicyParams{ID: old.ID, TwoFactor: r.TwoFactor,
				GraceSignins: int32(r.GraceSignins), GraceDays: int32(r.GraceDays), IdleMinutes: int32(r.IdleMinutes), MaxHours: int32(r.MaxHours), SsoOnly: r.SSOOnly,
				MailMode: r.MailMode, MailDomains: r.MailDomains, E2ee: r.E2EE,
				NoLinks: r.NoLinks, LinkPassword: r.LinkPassword, LinkDays: int32(r.LinkDays), NoFederation: r.NoFederation, NoGuests: r.NoGuests, AuditReads: r.AuditReads, KeepDays: int32(r.KeepDays),
				CopilotOff: r.CopilotOff, AiModels: r.AI.Models, NoWebSearch: r.NoWebSearch, AiOffAreas: r.AI.OffAreas,
				WatermarkLinks: r.WatermarkLinks, WatermarkViews: r.WatermarkViews, WatermarkOffice: r.WatermarkOffice, NoPublish: r.NoPublish})
		}
		if err != nil {
			return err
		}
		if err := audit.Record(ctx, q, actor, audit.PolicyChanged, targetOf(groupID, name), map[string]any{"before": before, "after": rulesOf(saved)}); err != nil {
			return err
		}
		return watch.Tell(ctx, q)
	})
	if err == nil {
		s.tell(ctx)
	}
	return err
}

// Remove deletes a group's policy (or everyone's): its people are then
// covered by the others only.
func (s *Service) Remove(ctx context.Context, actor audit.Actor, groupID int64) error {
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		watch, err := WatchE2EE(ctx, q, scopeWatched(groupID))
		if err != nil {
			return err
		}
		old, err := q.DeletePolicy(ctx, scopeOf(groupID))
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		name := ""
		if groupID != 0 {
			if g, err := q.GetGroup(ctx, groupID); err == nil {
				name = g.Name
			}
		}
		if err := audit.Record(ctx, q, actor, audit.PolicyChanged, targetOf(groupID, name), map[string]any{"before": rulesOf(old), "after": nil}); err != nil {
			return err
		}
		return watch.Tell(ctx, q)
	})
	if err == nil {
		s.tell(ctx)
	}
	return err
}

// SetMethods sets the ways that count for a two-factor policy.
func (s *Service) SetMethods(ctx context.Context, actor audit.Actor, methods []string) error {
	clean := []string{}
	for _, m := range AllMethods {
		if slices.Contains(methods, m) {
			clean = append(clean, m)
		}
	}
	if len(clean) == 0 || len(clean) != len(slices.Compact(slices.Sorted(slices.Values(methods)))) {
		return fault.Invalid("methods", "Choose at least one way")
	}
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		stored, err := q.SecurityMethods(ctx)
		if err != nil {
			return err
		}
		before := DefaultMethods
		if len(stored) > 0 {
			before = stored[0]
		}
		if err := q.SetSecurityMethods(ctx, clean); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.PolicyChanged, audit.Target{Type: "policy", Name: "Two-factor ways"},
			map[string]any{"before": before, "after": clean})
	})
}

// cleanMail checks a mail policy: domains lower-cased, each a domain
// name, at least one under "domains" and none otherwise.
func cleanMail(mode string, domains []string) (string, []string, error) {
	out := []string{}
	if mode != MailDomains {
		if mode != MailAny && mode != MailOrganisation {
			return "", nil, fault.Invalid("mail_mode", "Not a mail policy")
		}
		return mode, out, nil
	}
	for _, d := range domains {
		d = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(d), "@")))
		if d == "" {
			continue
		}
		if !strings.Contains(d, ".") || strings.ContainsAny(d, " @/\\:") || len(d) > 253 {
			return "", nil, fault.Invalid("mail_domains", "Not a domain: "+d)
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		return "", nil, fault.Invalid("mail_domains", "Name at least one domain")
	}
	return mode, out, nil
}
