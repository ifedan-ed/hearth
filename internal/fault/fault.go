// Package fault is the one error type services return when the caller did
// something that cannot be done (a name taken, the last admin, a wrong
// code), as opposed to the server failing. It carries the HTTP status, a
// stable code the web app can act on, and a short message for people.
// internal/httpapi turns it into the response; any other error is a 500.
package fault

import (
	"errors"
	"fmt"
	"time"
)

// Error is a refusal with a reason.
type Error struct {
	Status  int
	Code    string
	Message string
	// RetryAfter, when set, is sent as the Retry-After header (429s).
	RetryAfter time.Duration
	// Details, when set, are machine-readable facts sent as the body's
	// "details" (the sync API fixes their shape per code,
	// docs/sync-api.md section 14). Set on a copy, never on a shared
	// refusal.
	Details any
}

func (e *Error) Error() string { return fmt.Sprintf("%d %s: %s", e.Status, e.Code, e.Message) }

// New makes a refusal.
func New(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

// As finds a refusal in err's chain.
func As(err error) (*Error, bool) {
	var f *Error
	ok := errors.As(err, &f)
	return f, ok
}

// Is makes a copy of a refusal (With) equal to the refusal it was copied
// from under errors.Is: callers test for "the precondition failed" without
// caring whether details came along.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Status == e.Status && t.Code == e.Code
}

// With is a copy of e carrying details (e itself is often a shared
// variable, which must not be changed).
func (e *Error) With(details any) *Error {
	c := *e
	c.Details = details
	return &c
}

// The refusals several packages share.
var (
	NotFound     = New(404, "not_found", "Not found")
	Forbidden    = New(403, "forbidden", "Not allowed")
	Unauthorized = New(401, "unauthorized", "Sign in first")
)

// Invalid is a 422 for a value that is not acceptable.
func Invalid(code, message string) *Error { return New(422, code, message) }

// Conflict is a 409 for a state that does not allow the change.
func Conflict(code, message string) *Error { return New(409, code, message) }

// TooMany is a 429 telling the caller when to try again.
func TooMany(wait time.Duration) *Error {
	mins := int(wait.Minutes() + 0.999)
	if mins < 1 {
		mins = 1
	}
	return &Error{Status: 429, Code: "throttled", Message: fmt.Sprintf("Too many attempts. Try again in %d min", mins), RetryAfter: wait}
}
