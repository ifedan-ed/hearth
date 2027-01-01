package mailsrc

// The JMAP calls the index makes. It only reads: the index never changes
// mail, whatever server is behind the Conn.

import (
	"context"
	"errors"

	"hearth/internal/jmap"
)

// errAnchorGone: the email a backfill page started after was deleted.
var errAnchorGone = errors.New("the backfill anchor is gone")

// pageSize is one Email/query and Email/get page.
const pageSize = 100

// one runs a single method call and decodes its answer.
func one(ctx context.Context, c jmap.Conn, name string, args map[string]any, out any) error {
	r, err := jmap.Run(ctx, c, []string{jmap.CapCore, jmap.CapMail}, jmap.Call(name, args, "0"))
	if err != nil {
		return err
	}
	return r.Get("0", out)
}

// emailState is the account's current Email state.
func emailState(ctx context.Context, c jmap.Conn, acct string) (string, error) {
	var out struct {
		State string `json:"state"`
	}
	err := one(ctx, c, "Email/get", map[string]any{"accountId": acct, "ids": []string{}}, &out)
	return out.State, err
}

// queryPage lists email ids newest first. With an anchor the page starts
// right after that email, which stays right when new mail arrives at the
// top during a long backfill (a position would shift under it).
func queryPage(ctx context.Context, c jmap.Conn, acct, anchor string) (ids []string, total int, err error) {
	args := map[string]any{
		"accountId":       acct,
		"sort":            []map[string]any{{"property": "receivedAt", "isAscending": false}},
		"limit":           pageSize,
		"calculateTotal":  true,
		"collapseThreads": false,
	}
	if anchor != "" {
		args["anchor"] = anchor
		args["anchorOffset"] = 1
	}
	var out struct {
		IDs   []string `json:"ids"`
		Total int      `json:"total"`
	}
	err = one(ctx, c, "Email/query", args, &out)
	var me *jmap.MethodError
	if errors.As(err, &me) && me.Type == "anchorNotFound" {
		return nil, 0, errAnchorGone
	}
	return out.IDs, out.Total, err
}

// getEmails fetches emails with what is indexed: headers, text body and
// what files they carry (not the files: files.go).
func getEmails(ctx context.Context, c jmap.Conn, acct string, ids []string) ([]jmap.Email, error) {
	var out struct {
		List []jmap.Email `json:"list"`
	}
	err := one(ctx, c, "Email/get", map[string]any{
		"accountId":           acct,
		"ids":                 ids,
		"properties":          []string{"id", "subject", "from", "to", "cc", "receivedAt", "preview", "textBody", "htmlBody", "attachments", "bodyValues"},
		"fetchTextBodyValues": true,
		// About six chunks' worth; the rest of a long mail is not embedded.
		"maxBodyValueBytes": 20000,
	}, &out)
	return out.List, err
}

// emailChanges lists what changed since a state.
func emailChanges(ctx context.Context, c jmap.Conn, acct, since string) (jmap.Changes, error) {
	var out jmap.Changes
	err := one(ctx, c, "Email/changes", map[string]any{"accountId": acct, "sinceState": since, "maxChanges": 500}, &out)
	return out, err
}
