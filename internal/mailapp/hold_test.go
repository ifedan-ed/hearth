package mailapp

import "testing"

// TestDestroysMail: which JMAP requests a legal hold refuses.
func TestDestroysMail(t *testing.T) {
	for req, want := range map[string]bool{
		`{"methodCalls":[["Email/set",{"destroy":["m1"]},"0"]]}`:                                               true,
		`{"methodCalls":[["Email/set",{"#destroy":{"resultOf":"0","name":"Email/query","path":"/ids"}},"1"]]}`: true,
		`{"methodCalls":[["Email/set",{"destroy":[]},"0"]]}`:                                                   false,
		`{"methodCalls":[["Email/set",{"destroy":null,"update":{"m1":{}}},"0"]]}`:                              false,
		`{"methodCalls":[["Mailbox/set",{"destroy":["b1"],"onDestroyRemoveEmails":true},"0"]]}`:                true,
		`{"methodCalls":[["Mailbox/set",{"destroy":["b1"]},"0"]]}`:                                             false,
		`{"methodCalls":[["Email/get",{"ids":["destroy"]},"0"]]}`:                                              false,
		`{"methodCalls":[["Email/get",{}, "0"],["Email/set",{"destroy":[ "m2" ]},"1"]]}`:                       true,
		`{"methodCalls":[["EmailSubmission/set",{"create":{},"onSuccessDestroyEmail":["#s"]},"0"]]}`:           true,
		`{"methodCalls":[["Email/copy",{"create":{},"onSuccessDestroyOriginal":true},"0"]]}`:                   true,
		// A key in another letter case, alone or beside the usual one.
		`{"methodCalls":[["Email/set",{"Destroy":["m1"]},"0"]]}`:                         true,
		`{"methodCalls":[["Email/set",{"destroy":["m1"],"Destroy":null},"0"]]}`:          true,
		`{"methodCalls":[["Email/set",{"destroy":["m1"],"destroy":null},"0"]]}`:          true,
		`{"methodCalls":[["Email/set",{"destroy":["m1"]},"0"]],"MethodCalls":[]}`:        true,
		`{"methodCalls":[["Email/set",{"destroy":null,"Destroy":[ ],"update":{}},"0"]]}`: false,
		// Not readable here, so not known to be harmless.
		`not json destroy`: true,
		`{"methodCalls":[["Email/set",{"destroy":["m1"],"onDestroyRemoveEmails":"x"},"0"]]}`:      true,
		`{"methodCalls":[["Mailbox/get",{}, "0"],["Email/set",{"onSuccessDestroyEmail":5},"1"]]}`: true,
	} {
		if got := destroysMail([]byte(req)); got != want {
			t.Errorf("%s: %v", req, got)
		}
	}
}
