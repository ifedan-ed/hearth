package readaudit

import (
	"slices"
	"testing"
)

// TestOpenedMessages: only Email/get calls that fetch bodies open
// messages; a list's previews and other methods do not.
func TestOpenedMessages(t *testing.T) {
	raw := []byte(`{"using":["urn:ietf:params:jmap:mail"],"methodCalls":[
		["Email/query",{"filter":{}},"0"],
		["Email/get",{"ids":["m1"],"properties":["subject","preview"]},"1"],
		["Email/get",{"accountId":"a","ids":["m2","m3"],"fetchHTMLBodyValues":true},"2"],
		["Email/get",{"accountId":"g","ids":["m4"],"properties":["bodyValues","htmlBody"]},"3"],
		["Email/get",{"#ids":{"resultOf":"0"}},"4"]]}`)
	if got := OpenedMessages(raw); !slices.Equal(got, []OpenedMessage{{"a", "m2"}, {"a", "m3"}, {"g", "m4"}}) {
		t.Fatalf("opened %v", got)
	}
	if OpenedMessages([]byte("not json")) != nil {
		t.Fatal("garbage opened something")
	}
	// Arguments by their exact names, as the mail server reads them: an
	// "IDS" beside "ids" is not the list.
	if got := OpenedMessages([]byte(`{"methodCalls":[["Email/get",{"accountId":"a","ids":["m1"],"IDS":[],"fetchTextBodyValues":true},"g"]]}`)); !slices.Equal(got, []OpenedMessage{{"a", "m1"}}) {
		t.Fatalf("opened %v", got)
	}
	// What the server and encoding/json could read differently is
	// Ambiguous (refused before it is passed on), and not ambiguous
	// otherwise.
	for _, raw := range []string{
		`{"methodCalls":[["Email/get",{"ids":["m1"],"fetchTextBodyValues":true},"g"]],"methodcalls":[]}`,
		`{"MethodCalls":[]}`,
		`{"methodCalls":[["Email/get",{"ids":["m1"],"ids":[]},"g"]]}`,
		`{"methodCalls":[["Email/get",{"ids":["m1"],"\u0069ds":[]},"g"]]}`,
	} {
		if !Ambiguous([]byte(raw)) {
			t.Errorf("not taken for ambiguous: %s", raw)
		}
	}
	if Ambiguous(raw) || Ambiguous([]byte(`{"methodCalls":[["Email/get",{"ids":["a","a"]},"g"]],"using":[]}`)) {
		t.Error("an ordinary request taken for ambiguous")
	}
}
