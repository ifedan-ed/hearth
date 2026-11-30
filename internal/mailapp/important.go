package mailapp

import (
	"context"
	"sort"
	"sync"
	"time"

	"hearth/internal/jmap"
)

// Important is the dashboard's Important mail: the newest conversations
// in each mailbox's inbox that are unread or starred, every mailbox
// together, newest first. A mailbox that is signed out or cannot be
// reached is left out; the others still show.
func (s *Service) Important(ctx context.Context, u User, limit int) ([]FoundMail, error) {
	accts, err := s.Accounts(ctx, u)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	found := make([][]FoundMail, len(accts))
	var wg sync.WaitGroup
	for i, a := range accts {
		if a.NeedsSignIn {
			continue
		}
		wg.Add(1)
		go func(i int, a MailAccount) {
			defer wg.Done()
			list, err := s.importantIn(ctx, a, limit)
			if err != nil {
				s.log.DebugContext(ctx, "important mail: account failed", "account", a.ID, "err", err)
			}
			found[i] = list
		}(i, a)
	}
	wg.Wait()
	out := []FoundMail{}
	for _, l := range found {
		out = append(out, l...)
	}
	// receivedAt is RFC 3339 in UTC from every server, so text order is
	// time order.
	sort.SliceStable(out, func(i, j int) bool { return out[i].ReceivedAt > out[j].ReceivedAt })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// importantIn is one mailbox's unread or starred inbox conversations.
func (s *Service) importantIn(ctx context.Context, a MailAccount, limit int) ([]FoundMail, error) {
	r, _, err := s.run(ctx, a, jmap.Call("Mailbox/get", map[string]any{"properties": []string{"id", "role"}}, "m"))
	if err != nil {
		return nil, err
	}
	var boxes struct{ List []jmap.Mailbox }
	if err := r.Get("m", &boxes); err != nil {
		return nil, err
	}
	inbox := ""
	for _, m := range boxes.List {
		if m.Role == "inbox" {
			inbox = m.ID
		}
	}
	if inbox == "" {
		return nil, nil
	}
	filter := map[string]any{"operator": "AND", "conditions": []any{
		map[string]any{"inMailbox": inbox},
		map[string]any{"operator": "OR", "conditions": []any{
			map[string]any{"notKeyword": "$seen"}, map[string]any{"hasKeyword": "$flagged"},
		}},
	}}
	r, _, err = s.run(ctx, a,
		jmap.Call("Email/query", map[string]any{"filter": filter, "sort": []map[string]any{{"property": "receivedAt", "isAscending": false}},
			"collapseThreads": true, "limit": limit}, "q"),
		jmap.Call("Email/get", map[string]any{"#ids": jmap.Ref{ResultOf: "q", Name: "Email/query", Path: "/ids"}, "properties": rowProps}, "g"))
	if err != nil {
		return nil, err
	}
	var g struct{ List []jmap.Email }
	if err := r.Get("g", &g); err != nil {
		return nil, err
	}
	out := make([]FoundMail, 0, len(g.List))
	for _, e := range g.List {
		f := FoundMail{Account: a.ID, EmailID: e.ID, ThreadID: e.ThreadID, Subject: e.Subject, ReceivedAt: e.ReceivedAt, Preview: e.Preview}
		if len(e.From) > 0 {
			from := e.From[0]
			f.From = &from
		}
		out = append(out, f)
	}
	return out, nil
}
