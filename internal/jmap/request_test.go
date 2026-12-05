package jmap

import (
	"errors"
	"testing"
)

// TestMethodCalls: a request is read from exactly "methodCalls"; one that
// encoding/json and a JMAP server could read differently (a key repeated
// in any object, escaped or not, or "methodCalls" in another letter case)
// is refused, and an ordinary one is not.
func TestMethodCalls(t *testing.T) {
	calls, err := MethodCalls([]byte(`{"using":[],"methodCalls":[["Email/get",{"ids":["a","a"]},"g"],["Mailbox/get",{},"m"]]}`))
	if err != nil || len(calls) != 2 {
		t.Fatalf("an ordinary request: %v %v", calls, err)
	}
	for _, raw := range []string{
		`{"methodCalls":[],"methodcalls":[["Email/set",{},"e"]]}`,
		`{"MethodCalls":[["Email/set",{},"e"]]}`,
		`{"methodCalls":[],"methodCalls":[]}`,
		`{"methodCalls":[["Email/set",{"create":{"d":{},"d":{}}},"e"]]}`,
		`{"methodCalls":[["Email/set",{"create":{"d":{"sender":1,"sender":2}}},"e"]]}`,
		`{"methodCalls":[["Email/set",{"a":[{"x":1},{"y":{"z":1,"z":2}}]},"e"]]}`,
	} {
		if _, err := MethodCalls([]byte(raw)); !errors.Is(err, ErrAmbiguousRequest) {
			t.Errorf("%s: %v", raw, err)
		}
	}
	// The same key in sibling objects is no repetition.
	if _, err := MethodCalls([]byte(`{"methodCalls":[["Email/set",{"create":{"d":{"a":1},"e":{"a":1}}},"e"]]}`)); err != nil {
		t.Errorf("siblings: %v", err)
	}
	if _, err := MethodCalls([]byte(`not json`)); !errors.Is(err, ErrNotRequest) {
		t.Errorf("not JSON: %v", err)
	}
}
