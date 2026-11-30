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
		["Email/get",{"ids":["m2","m3"],"fetchHTMLBodyValues":true},"2"],
		["Email/get",{"ids":["m4"],"properties":["bodyValues","htmlBody"]},"3"],
		["Email/get",{"#ids":{"resultOf":"0"}},"4"]]}`)
	if got := OpenedMessages(raw); !slices.Equal(got, []string{"m2", "m3", "m4"}) {
		t.Fatalf("opened %v", got)
	}
	if OpenedMessages([]byte("not json")) != nil {
		t.Fatal("garbage opened something")
	}
}
