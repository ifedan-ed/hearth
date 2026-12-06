package mailprov

import "testing"

// The dry run's lines (`hearth mail move`) and the sentence the admins
// are told: what they read before anything is moved.
func TestMovePlanLines(t *testing.T) {
	for _, c := range []struct {
		plan MovePlan
		want string
	}{
		{MovePlan{Address: "sales@example.org", From: "mail-shop", To: "alex", Password: "imported"},
			"sales@example.org: mail-shop -> alex; its imported password moves with it; mail-shop keeps 0 mailboxes"},
		{MovePlan{Address: "shop@example.org", From: "sam", To: "alex", Password: "waiting", FromLeft: 2},
			"shop@example.org: sam -> alex; its own password is imported with the move; sam keeps 2 mailboxes"},
		{MovePlan{Address: "new@example.org", From: "sam", To: "alex"},
			"new@example.org: sam -> alex; no password of its own kept; sam keeps 0 mailboxes"},
		{MovePlan{Address: "old@example.org", To: "alex"},
			"old@example.org: no Hearth account -> alex; its own password is imported with the move"},
		{MovePlan{Address: "hello@example.org", To: "alex", Held: []string{"mail-hello"}},
			"hello@example.org: no Hearth account, connected by hand in mail-hello's Mail -> alex; its own password is imported with the move"},
		{MovePlan{Address: "alex@example.org", To: "alex", Already: true}, "alex@example.org: already alex's"},
		{MovePlan{Address: "x@example.org", To: "alex", Problem: "not on the mail server"}, "x@example.org: cannot move: not on the mail server"},
	} {
		if got := c.plan.String(); got != c.want {
			t.Errorf("%+v:\n got %q\nwant %q", c.plan, got, c.want)
		}
	}
}

func TestNoAccountSentence(t *testing.T) {
	if got := NoAccountSentence(8); got != "8 mailboxes on the mail server have no Hearth account" {
		t.Error(got)
	}
	if got := NoAccountSentence(1); got != "1 mailbox on the mail server has no Hearth account" {
		t.Error(got)
	}
}

func TestImportedName(t *testing.T) {
	if got := importedName("sales@example.org"); got != "Mail (sales@example.org)" {
		t.Error(got)
	}
	long := importedName("a-very-long-local-part-that-goes-on-and-on-and-on@a-long-domain-name.example.org")
	if len([]rune(long)) != 64 {
		t.Errorf("%d characters: %q", len([]rune(long)), long)
	}
}
