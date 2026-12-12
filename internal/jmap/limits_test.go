package jmap

import "testing"

// TestSessionLimits: the three stated limits are read from where RFC 8620
// and 8621 put them (core's capability, the mail account's capabilities),
// and Cap is the lowest of the per-message limit and the wire SIZE less
// base64's growth; a server that states nothing has no cap.
func TestSessionLimits(t *testing.T) {
	raw := []byte(`{"capabilities":{"urn:ietf:params:jmap:core":{"maxSizeUpload":50000000},"urn:ietf:params:jmap:mail":{}},
		"accounts":{"A":{"name":"a","accountCapabilities":{"urn:ietf:params:jmap:mail":{"maxSizeAttachmentsPerEmail":30000000},
		"urn:ietf:params:jmap:submission":{"submissionExtensions":{"SIZE":["20000000"]}}}}},
		"primaryAccounts":{"urn:ietf:params:jmap:mail":"A"}}`)
	s, err := ParseSession(raw)
	if err != nil {
		t.Fatal(err)
	}
	l := s.Limits()
	if l.Upload != 50000000 || l.PerMessage != 30000000 || l.Wire != 20000000 {
		t.Fatalf("limits %+v", l)
	}
	// 20 MB on the wire is about 14.6 MB of attachments.
	if c := l.Cap(); c != 14598540 {
		t.Fatalf("cap %d", c)
	}
	if c := (AttachLimits{PerMessage: 10}).Cap(); c != 10 {
		t.Fatalf("per message only: %d", c)
	}
	bare, _ := ParseSession([]byte(`{"capabilities":{},"accounts":{"A":{}},"primaryAccounts":{"urn:ietf:params:jmap:mail":"A"}}`))
	if l := bare.Limits(); l != (AttachLimits{}) || l.Cap() != 0 {
		t.Fatalf("a server stating nothing: %+v", l)
	}
}
