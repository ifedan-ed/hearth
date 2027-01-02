package readaudit

import (
	"slices"
	"testing"
)

// TestOpenedMessages: the messages whose bodies an answer carries are
// opened, however they were asked for; a list's previews, a message not
// found and other methods open none.
func TestOpenedMessages(t *testing.T) {
	got := OpenedMessages([]byte(`{"methodResponses":[
		["Email/query",{"accountId":"a","ids":["m1","m2"]},"q"],
		["Email/get",{"accountId":"a","list":[{"id":"m1","subject":"x","preview":"y"}],"notFound":[]},"1"],
		["Email/get",{"accountId":"a","list":[{"id":"m2","bodyValues":{"1":{"value":"Hi"}}},{"id":"m3","bodyValues":{}}],"notFound":["made-up"]},"2"],
		["Email/get",{"accountId":"g","list":[{"id":"m4","bodyValues":null},{"id":"m5","bodyValues":{"1":{"value":""}}}]},"3"],
		["Email/parse",{"accountId":"a","parsed":{"b1":{"id":null,"bodyValues":{"1":{"value":"Hi"}}}},"notFound":["b2"]},"4"],
		["Blob/get",{"accountId":"a","list":[{"id":"b3","data:asText":"From: x","size":7},{"id":"b4","size":7}]},"5"],
		["error",{"type":"requestTooLarge"},"6"]],"sessionState":"s"}`))
	if want := []OpenedMessage{{"a", "m2"}, {"a", "m3"}, {"g", "m5"}, {"a", "b1"}, {"a", "b3"}}; !slices.Equal(got, want) {
		t.Fatalf("opened %v, want %v", got, want)
	}
	if OpenedMessages([]byte("not json")) != nil {
		t.Fatal("garbage opened something")
	}
}
