package mailapp

import (
	"encoding/json"
	"errors"
	"testing"

	"hearth/internal/config"
	"hearth/internal/jmap"
)

// TestGroupSenderRefusal: a message made in a group mailbox through
// Hearth names exactly the member (her address, any letter case, and her
// name in Hearth) as its one Sender and sets no header itself; every
// other form is refused, however it is written. Her own mailbox ("a") is
// not looked into.
func TestGroupSenderRefusal(t *testing.T) {
	create := func(account, email string) []byte {
		return []byte(`{"methodCalls":[["Email/get",{"ids":["x"]},"g"],["Email/set",{"accountId":"` + account + `","create":{"d":{"from":[{"email":"desk@example.org"}],` + email + `"subject":"s"}}},"e"]]}`)
	}
	group := func(email string) []byte { return create("g1", email) }
	for name, c := range map[string]struct {
		request []byte
		refused bool
	}{
		"herself":                 {group(`"sender":[{"name":"Ann Example","email":"ANN@example.org"}],`), false},
		"another member":          {group(`"sender":[{"name":"Ben Example","email":"ben@example.org"}],`), true},
		"another member's name":   {group(`"sender":[{"name":"Ben Example","email":"ann@example.org"}],`), true},
		"no name":                 {group(`"sender":[{"name":null,"email":"ann@example.org"}],`), true},
		"herself and one more":    {group(`"sender":[{"name":"Ann Example","email":"ann@example.org"},{"email":"ben@example.org"}],`), true},
		"no sender":               {group(``), true},
		"a null sender":           {group(`"sender":null,`), true},
		"escaped key":             {group(`"\u0073ender":[{"name":"Ben Example","email":"ben@example.org"}],`), true},
		"header form":             {group(`"sender":[{"name":"Ann Example","email":"ann@example.org"}],"header:Sender":" Ben <ben@example.org>",`), true},
		"header as addresses":     {group(`"sender":[{"name":"Ann Example","email":"ann@example.org"}],"header:sender:asAddresses:all":[[{"email":"ben@example.org"}]],`), true},
		"header in a body part":   {group(`"sender":[{"name":"Ann Example","email":"ann@example.org"}],"bodyStructure":{"type":"text/plain","partId":"t","header:Sender":"ben@example.org"},`), true},
		"a raw header line":       {group(`"sender":[{"name":"Ann Example","email":"ann@example.org"}],"header:X-Note":"a\r\nSender: ben@example.org",`), true},
		"headers list":            {group(`"sender":[{"name":"Ann Example","email":"ann@example.org"}],"headers":[{"name":"Sender","value":"ben@example.org"}],`), true},
		"create by reference":     {[]byte(`{"methodCalls":[["Email/set",{"accountId":"g1","#create":{"resultOf":"x","name":"Email/get","path":"/list"}},"e"]]}`), true},
		"own mailbox, no sender":  {create("a", ``), false},
		"own mailbox, a header":   {create("a", `"header:X-Note":"n",`), false},
		"no account named":        {[]byte(`{"methodCalls":[["Email/set",{"create":{"d":{"subject":"s"}}},"e"]]}`), false},
		"only read":               {[]byte(`{"methodCalls":[["Email/get",{"accountId":"g1","properties":["sender"]},"g"]]}`), false},
		"an update":               {[]byte(`{"methodCalls":[["Email/set",{"accountId":"g1","update":{"m":{"keywords/$seen":true}}},"e"]]}`), false},
		"not a request":           {[]byte(`"sender" and no JSON`), false},
		"a lookalike address":     {group(`"sender":[{"name":"Ann Example","email":"ann@exampl\u212a.org"}],`), true},
		"copied into the group":   {[]byte(`{"methodCalls":[["Email/copy",{"fromAccountId":"a","accountId":"g1","create":{"c":{"id":"m"}}},"c"]]}`), true},
		"imported into the group": {[]byte(`{"methodCalls":[["Email/import",{"accountId":"g1","emails":{"i":{"blobId":"b"}}},"i"]]}`), true},
		"copied into her own":     {[]byte(`{"methodCalls":[["Email/copy",{"fromAccountId":"g1","accountId":"a","create":{"c":{"id":"m"}}},"c"]]}`), false},
		"one create id twice":     {[]byte(`{"methodCalls":[["Email/set",{"accountId":"g1","create":{"d":{"sender":[{"email":"ben@example.org"}]},"d":{"sender":[{"name":"Ann Example","email":"ann@example.org"}]}}},"e"]]}`), true},
		"methodCalls twice-cased": {[]byte(`{"methodCalls":[["Email/set",{"accountId":"g1","create":{"d":{"sender":[{"email":"ben@example.org"}]}}},"e"]],"methodcalls":[]}`), true},
		"an entry not an object":  {[]byte(`{"methodCalls":[["Email/set",{"accountId":"g1","create":{"d":{"sender":[{"email":"ben@example.org"}]},"e":5}},"e"]]}`), true},
		"arguments not an object": {[]byte(`{"methodCalls":[["Email/set",[],"e"]]}`), true},
		"an account by reference": {[]byte(`{"methodCalls":[["Email/set",{"#accountId":{"resultOf":"x","name":"Email/get","path":"/accountId"},"create":{"d":{}}},"e"]]}`), true},
		"a result reference":      {[]byte(`{"methodCalls":[["Email/set",{"accountId":"g1","#accountId":{"resultOf":"x","name":"Email/get","path":"/accountId"}},"e"]]}`), true},
	} {
		err := groupSenderRefusal(c.request, "a", "Ann Example", "ann@example.org")
		if (errors.Is(err, ErrForeignSender) || errors.Is(err, ErrAmbiguousRequest)) != c.refused {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A member without a name in Hearth: her address alone.
	if err := groupSenderRefusal(group(`"sender":[{"email":"ann@example.org"}],`), "a", "", "ann@example.org"); err != nil {
		t.Errorf("no name in Hearth: %v", err)
	}
}

// TestAccountIn: a request on a connection is for the person's own
// account, or for another the session lists with mail, and only with
// group mailboxes switched on.
func TestAccountIn(t *testing.T) {
	mail := map[string]json.RawMessage{jmap.CapMail: json.RawMessage(`{}`)}
	sess := &jmap.Session{PrimaryAccounts: map[string]string{jmap.CapMail: "a"}, Accounts: map[string]jmap.Account{
		"a": {AccountCapabilities: mail}, "g": {AccountCapabilities: mail}, "files": {}}}
	on := &Service{cfg: config.Mailboxes{GroupMailboxes: true}}
	off := &Service{}
	for _, c := range []struct {
		s      *Service
		shared string
		want   string
	}{{on, "", "a"}, {on, "a", "a"}, {on, "g", "g"}, {on, "files", ""}, {on, "nobody", ""}, {off, "", "a"}, {off, "g", ""}} {
		got, err := c.s.accountIn(sess, c.shared)
		if got != c.want || (c.want == "") != errors.Is(err, ErrNoGroupMailbox) {
			t.Errorf("accountIn(%q) = %q, %v; want %q", c.shared, got, err, c.want)
		}
	}
}
