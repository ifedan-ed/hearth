// Package signup is the extension point of the accounts people create
// themselves from the sign-in page (internal/users signup.go; docs/
// decisions.md, 2026-12-12, "Sign-ups: groups, passkeys, plans"). Hearth
// has no billing of its own; a server that charges for accounts plugs a
// Hook in here (Stripe, an invoice system, a seat count) without
// changing the flow itself.
//
// The flow calls a Hook at two moments:
//
//   - BeforeCreate, when somebody asks for an account, after Hearth's
//     own checks (the mode, the allowed domains, the username, the
//     password) and before anything is kept or mailed. It may refuse,
//     and the person reads its message on the Create account page; it
//     may set the account's plan.
//   - AfterApprove, once the account exists and can be signed in to:
//     straight after the mailed link where sign-ups are Open, after an
//     admin's approval where they need approval. Its error is logged;
//     the account stays.
//
// A server's own build registers its Hook from a file of its own in
// package main (cmd/hearth), so the rest of the tree stays as it is:
//
//	func init() { signup.Register(myBilling{}) }
//
// docs/manual/admin/signin.md and docs/signup-hooks.md say
// more. Without a registered Hook, Nop runs: it allows every account and
// sets no plan.
package signup

import (
	"context"
	"sync"
)

// MaxPlan is the longest plan an account keeps (users.plan's CHECK).
const MaxPlan = 64

// Request is an account somebody asked for, as BeforeCreate sees it.
// Plan starts empty; the hook may set it, and the account keeps it.
type Request struct {
	Username    string
	Email       string
	DisplayName string
	// Passkey: the person chose a passkey instead of a password.
	Passkey bool
	// Plan is what the hook puts on the account: free text of at most
	// MaxPlan characters that Hearth shows to admins and gives no meaning.
	Plan string
}

// Account is an account just made from a sign-up, as AfterApprove sees
// it.
type Account struct {
	ID          int64
	Username    string
	Email       string
	DisplayName string
	Plan        string
}

// Hook is what a server plugs into the sign-up flow. Both methods are
// called on the request's goroutine and should answer within a few
// seconds; slow work (a customer made at a payment provider) belongs in
// a goroutine of the hook's own.
type Hook interface {
	// BeforeCreate may refuse the account (its error is shown to the
	// person: a hearth/internal/fault error keeps its status and message,
	// any other reads as a server error) or set r.Plan.
	BeforeCreate(ctx context.Context, r *Request) error
	// AfterApprove hears of an account that now exists and may sign in.
	AfterApprove(ctx context.Context, a Account) error
}

// Nop is the Hook of a server without one: every account allowed, no plan.
type Nop struct{}

// BeforeCreate allows the account.
func (Nop) BeforeCreate(context.Context, *Request) error { return nil }

// AfterApprove does nothing.
func (Nop) AfterApprove(context.Context, Account) error { return nil }

var (
	mu         sync.Mutex
	registered Hook
)

// Register sets the server's Hook. Called from an init function in
// package main, before the server starts; a second Register is a
// programming error and panics, so two hooks never both think they run.
func Register(h Hook) {
	mu.Lock()
	defer mu.Unlock()
	if h == nil {
		panic("signup: Register with a nil Hook")
	}
	if registered != nil {
		panic("signup: Register called twice")
	}
	registered = h
}

// Registered is the Hook Register set, or Nop.
func Registered() Hook {
	mu.Lock()
	defer mu.Unlock()
	if registered == nil {
		return Nop{}
	}
	return registered
}
