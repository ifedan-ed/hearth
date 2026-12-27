// Package signinways holds what the admins decide about getting in
// without them (Administration, Sign-in; docs/decisions.md, 2026-12-06,
// "Self-service sign-in"): whether members may sign in with a code
// mailed to their address, and whether anyone may create an account
// from the sign-in page, at once or after an admin's approval, from any
// address or only from the organisation's domains, and which groups such
// an account joins; and whether a guest may turn their account into a
// member's.
//
// The settings are one row (signin_settings), absent until an admin
// saves; the defaults are here and nowhere else. Every process keeps its
// copy for a few seconds, so the signed-out page and each code asked for
// cost no statement, and a save on another instance is seen within that
// time.
package signinways

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// How accounts are created from the sign-in page.
const (
	// SignupOff: nobody creates an account; admins make or invite them.
	SignupOff = "off"
	// SignupOpen: the account works once its address is confirmed.
	SignupOpen = "open"
	// SignupApproval: after the address is confirmed, an admin approves
	// or declines each account.
	SignupApproval = "approval"
)

// Ways are the admins' choices.
type Ways struct {
	// EmailCodes: members may sign in with a code mailed to their
	// address (guests always do).
	EmailCodes bool `json:"emailCodes"`
	// Signup is SignupOff, SignupOpen or SignupApproval.
	Signup string `json:"signup" enum:"off,open,approval"`
	// SignupDomains: only addresses in these domains may create an
	// account (lower case, no @); empty: any address.
	SignupDomains []string `json:"signupDomains" maxItems:"50"`
	// SignupGroupIDs: the groups an account made from the sign-in page
	// joins; empty: none. A group deleted since is skipped
	// (internal/users signup.go).
	SignupGroupIDs []int64 `json:"signupGroupIds" maxItems:"100" required:"false"`
	// GuestsJoin: a guest may turn their account into a member's from
	// their own Settings (internal/users member.go), whatever Signup is,
	// when their address is in SignupDomains; they join SignupGroupIDs.
	GuestsJoin bool `json:"guestsJoin" required:"false"`
}

// Defaults are the settings of a server whose admins never saved any:
// emailed codes on, creating accounts and guests' joining off.
func Defaults() Ways {
	return Ways{EmailCodes: true, Signup: SignupOff, SignupDomains: []string{}, SignupGroupIDs: []int64{}}
}

// SignupOn says whether accounts can be created from the sign-in page.
func (s Ways) SignupOn() bool { return s.Signup == SignupOpen || s.Signup == SignupApproval }

// DomainAllowed says whether an address may create an account: any
// address when no domains are named, else one in a named domain exactly
// (a subdomain is another domain).
func (s Ways) DomainAllowed(email string) bool {
	if len(s.SignupDomains) == 0 {
		return true
	}
	_, domain, ok := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@")
	return ok && slices.Contains(s.SignupDomains, domain)
}

// keep is how long a process trusts its copy.
const keep = 5 * time.Second

// Service reads and saves the settings.
type Service struct {
	pool *pgxpool.Pool
	mu   sync.Mutex
	cur  Ways
	at   time.Time
}

// New makes the Service.
func New(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// Get is the settings now, from this process's copy when it is fresh.
func (s *Service) Get(ctx context.Context) (Ways, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.at.IsZero() && time.Since(s.at) < keep {
		return s.cur, nil
	}
	rows, err := store.New(s.pool).SigninSettings(ctx)
	if err != nil {
		return Ways{}, err
	}
	cur := Defaults()
	if len(rows) > 0 {
		cur = fromRow(rows[0])
	}
	s.cur, s.at = cur, time.Now()
	return cur, nil
}

func fromRow(r store.SigninSetting) Ways {
	return Ways{EmailCodes: r.EmailCodes, Signup: r.Signup, SignupDomains: append([]string{}, r.SignupDomains...),
		SignupGroupIDs: append([]int64{}, r.SignupGroupIds...), GuestsJoin: r.GuestsJoin}
}

// domainRule is a host name with at least one dot, as mail domains are.
var domainRule = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

// clean checks what an admin sent: the domains trimmed, lower-cased,
// without a leading @, sorted and each once.
func clean(in Ways) (Ways, error) {
	if !slices.Contains([]string{SignupOff, SignupOpen, SignupApproval}, in.Signup) {
		return in, fault.Invalid("signup", "Choose Off, Open or Needs approval")
	}
	domains := []string{}
	for _, d := range in.SignupDomains {
		d = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(d)), "@")
		if d == "" {
			continue
		}
		if len(d) > 253 || !domainRule.MatchString(d) {
			return in, fault.Invalid("signup_domain", "Not a domain: "+d)
		}
		domains = append(domains, d)
	}
	slices.Sort(domains)
	in.SignupDomains = slices.Compact(domains)
	if len(in.SignupDomains) > 50 {
		return in, fault.Invalid("signup_domains", "Use at most 50 domains")
	}
	groups := append([]int64{}, in.SignupGroupIDs...)
	slices.Sort(groups)
	in.SignupGroupIDs = slices.Compact(groups)
	if len(in.SignupGroupIDs) > 100 {
		return in, fault.Invalid("signup_groups", "Use at most 100 groups")
	}
	return in, nil
}

// Save writes the admins' choices, with its audit entry.
func (s *Service) Save(ctx context.Context, actor audit.Actor, in Ways) (Ways, error) {
	in, err := clean(in)
	if err != nil {
		return Ways{}, err
	}
	var out Ways
	err = db.InTx(ctx, s.pool, func(q *store.Queries) error {
		// Every group named must exist now; one deleted later is
		// skipped when an account is made.
		found, err := q.ExistingGroups(ctx, in.SignupGroupIDs)
		if err != nil {
			return err
		}
		if len(found) != len(in.SignupGroupIDs) {
			return fault.Invalid("group_unknown", "Unknown group")
		}
		row, err := q.SaveSigninSettings(ctx, store.SaveSigninSettingsParams{EmailCodes: in.EmailCodes, Signup: in.Signup,
			SignupDomains: in.SignupDomains, SignupGroupIds: in.SignupGroupIDs, GuestsJoin: in.GuestsJoin})
		if err != nil {
			return err
		}
		out = fromRow(row)
		return audit.Record(ctx, q, actor, audit.SigninSettingsChanged, audit.Target{Type: "signin_settings", Name: "Sign-in"},
			map[string]any{"emailCodes": out.EmailCodes, "signup": out.Signup, "signupDomains": out.SignupDomains, "signupGroupIds": out.SignupGroupIDs, "guestsJoin": out.GuestsJoin})
	})
	if err != nil {
		return Ways{}, err
	}
	// This process sees its own save at once.
	s.mu.Lock()
	s.cur, s.at = out, time.Now()
	s.mu.Unlock()
	return out, nil
}
