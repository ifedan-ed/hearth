package audit_test

import (
	"context"
	"strings"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/db/store"
	"hearth/internal/testenv"
)

// TestRecordKeepsOddText: what a client calls itself and a name somebody
// typed are theirs to choose; neither bytes that are no text nor a cut in
// the middle of a letter loses the entry.
func TestRecordKeepsOddText(t *testing.T) {
	q := store.New(testenv.Postgres(t))
	for _, c := range []struct{ agent, name, wantAgent, wantName string }{
		{"Mail\xff/1", "a\xffda\x00", "Mail/1", "ada"},
		{strings.Repeat("x", 255) + "é and more", strings.Repeat("y", 63) + "\xc3", strings.Repeat("x", 255), strings.Repeat("y", 63)},
		{"Hearth für iOS", "Zoë", "Hearth für iOS", "Zoë"},
	} {
		ctx := audit.WithOrigin(context.Background(), audit.Origin{IP: "203.0.113.9", UserAgent: c.agent})
		if err := audit.Record(ctx, q, audit.Actor{}, audit.SigninFailed, audit.Target{Type: "user", Name: c.name}, nil); err != nil {
			t.Fatalf("%q: %v", c.agent, err)
		}
		list, _, err := audit.List(ctx, q, audit.Query{Limit: 1})
		if err != nil || len(list) != 1 || list[0].UserAgent != c.wantAgent || list[0].TargetName != c.wantName {
			t.Fatalf("%q: %+v %v", c.agent, list, err)
		}
	}
}
