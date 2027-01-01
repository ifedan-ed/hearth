package mailapp

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"hearth/internal/index/mailsrc"
	"hearth/internal/jmap"
)

// Hearth's search box finds mail: each mailbox's own full-text search,
// its subject matches and (for people who switched it on) search by
// meaning, fused into one ranking by reciprocal rank fusion, the same
// rule the mail screen uses (web/src/screens/mail/search.ts). Trash and
// Junk are left out. One row per conversation.

// FoundMail is one conversation found.
type FoundMail struct {
	Account    int64         `json:"account"`
	EmailID    string        `json:"emailId"`
	ThreadID   string        `json:"threadId"`
	Subject    string        `json:"subject"`
	From       *jmap.Address `json:"from,omitempty"`
	ReceivedAt string        `json:"receivedAt"`
	Preview    string        `json:"preview"`
	// Meaning: found by meaning only.
	Meaning bool `json:"meaning"`
	// Files are the names of the files the message found carries.
	Files []string `json:"files,omitempty"`
}

// rrfK is the reciprocal rank fusion constant (Cormack et al., 2009).
const rrfK = 60

// pagedDepth is how deep each mailbox's lists are read for a search paged
// through (the search's Mail group): every page reads the same lists
// again, so the fused order its offsets point into stays the same, and a
// conversation is never listed twice or skipped. A few hundred is as far
// as a ranked list of mail is worth reading.
const pagedDepth = 150

// SearchMail searches every connected mailbox of the person: the first
// page of SearchMailPage, as the Copilot's mail tool reads it.
func (s *Service) SearchMail(ctx context.Context, u User, q string, limit int) ([]FoundMail, error) {
	out, _, _, err := s.SearchMailPage(ctx, u, q, limit, 0, false)
	return out, err
}

// SearchMailPage is one page of the fused order from place at: the
// conversations found, where the next page starts and whether there is
// one. Unpaged (the header's few), each list is read one deeper than the
// page, which is all it takes to know whether more follow; paged, each is
// read pagedDepth deep for every page alike. A mail server's search has no
// cursor that survives fusion with the others, so paging is by place in
// the fused order, and only to that depth.
func (s *Service) SearchMailPage(ctx context.Context, u User, q string, limit, at int, paged bool) ([]FoundMail, int, bool, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return []FoundMail{}, 0, false, nil
	}
	accts, err := s.Accounts(ctx, u)
	if err != nil {
		return nil, 0, false, err
	}
	depth := limit + 1
	if paged {
		depth = max(pagedDepth, at+limit+1)
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	type part struct {
		acct          MailAccount
		text, subject []string
		emails        map[string]jmap.Email
		bins          []string
	}
	parts := make([]part, len(accts))
	var wg sync.WaitGroup
	for i, a := range accts {
		if a.NeedsSignIn {
			continue
		}
		wg.Add(1)
		go func(i int, a MailAccount) {
			defer wg.Done()
			p := part{acct: a, emails: map[string]jmap.Email{}}
			if err := s.searchOne(ctx, a, q, depth, &p.text, &p.subject, p.emails, &p.bins); err != nil {
				s.log.DebugContext(ctx, "mail search: account failed", "account", a.ID, "err", err)
			}
			parts[i] = p
		}(i, a)
	}
	var meaning, inFiles []mailsrc.Hit
	if s.index != nil {
		if prefs, _ := s.Prefs(ctx, u); prefs.Semantic {
			ids := make([]int64, 0, len(accts))
			for _, a := range accts {
				ids = append(ids, a.ID)
			}
			// Beside the mail servers' searches, which read messages only:
			// the words in the files they carry, and the meaning of both.
			var both sync.WaitGroup
			both.Go(func() { inFiles, _ = s.index.Words(ctx, u.ID, q, ids, depth) })
			meaning, _ = s.index.Search(ctx, u.ID, q, ids, depth)
			both.Wait()
		}
	}
	wg.Wait()

	key := func(acct int64, id string) string { return strconv.FormatInt(acct, 10) + ":" + id }
	score := map[string]float64{}
	via := map[string][2]bool{}
	byKey := map[string]jmap.Email{}
	add := func(acct int64, ids []string, w float64, isMeaning bool) {
		for rank, id := range ids {
			k := key(acct, id)
			score[k] += w / float64(rrfK+rank+1)
			v := via[k]
			if isMeaning {
				v[1] = true
			} else {
				v[0] = true
			}
			via[k] = v
		}
	}
	for _, p := range parts {
		if p.acct.ID == 0 {
			continue
		}
		add(p.acct.ID, p.text, 1, false)
		add(p.acct.ID, p.subject, 1, false)
		for id, e := range p.emails {
			byKey[key(p.acct.ID, id)] = e
		}
	}
	// What the mail servers did not find: fetch their rows.
	missing := map[int64][]string{}
	asked := map[string]bool{}
	for _, h := range slices.Concat(inFiles, meaning) {
		if k := key(h.AccountID, h.EmailID); !asked[k] && byKey[k].ID == "" {
			asked[k] = true
			missing[h.AccountID] = append(missing[h.AccountID], h.EmailID)
		}
	}
	for acct, ids := range missing {
		for _, a := range accts {
			if a.ID == acct {
				s.fetchRows(ctx, a, ids, byKey, key)
			}
		}
	}
	for i, list := range [][]mailsrc.Hit{inFiles, meaning} {
		byAcct := map[int64][]string{}
		for _, h := range list {
			byAcct[h.AccountID] = append(byAcct[h.AccountID], h.EmailID)
		}
		for acct, ids := range byAcct {
			add(acct, ids, 1, i == 1)
		}
	}

	keys := make([]string, 0, len(score))
	for k := range score {
		if _, ok := byKey[k]; ok {
			keys = append(keys, k)
		}
	}
	// Equal scores keep the key's order, so every page sorts alike.
	sort.Slice(keys, func(i, j int) bool {
		if score[keys[i]] != score[keys[j]] {
			return score[keys[i]] > score[keys[j]]
		}
		return keys[i] < keys[j]
	})
	bins := map[string]bool{}
	for _, p := range parts {
		for _, id := range p.bins {
			bins[key(p.acct.ID, id)] = true
		}
	}
	out := []FoundMail{}
	threads := map[string]bool{}
	skip := at
	for _, k := range keys {
		e := byKey[k]
		acct, _, _ := strings.Cut(k, ":")
		// Trash and Junk are left out of the words' own search; mail found
		// by its meaning alone is judged here.
		binned := false
		for id, in := range e.MailboxIDs {
			binned = binned || (in && bins[acct+":"+id])
		}
		if binned {
			continue
		}
		tk := acct + ":" + e.ThreadID
		if threads[tk] {
			continue
		}
		threads[tk] = true
		if skip > 0 {
			skip--
			continue
		}
		if len(out) == limit {
			// One more conversation after the page: there is a next one.
			return out, at + limit, true, nil
		}
		id, _ := strconv.ParseInt(acct, 10, 64)
		f := FoundMail{Account: id, EmailID: e.ID, ThreadID: e.ThreadID, Subject: e.Subject, ReceivedAt: e.ReceivedAt, Preview: e.Preview,
			Meaning: via[k][1] && !via[k][0], Files: fileNames(e)}
		if len(e.From) > 0 {
			from := e.From[0]
			f.From = &from
		}
		out = append(out, f)
	}
	return out, at + len(out), false, nil
}

var rowProps = []string{"id", "threadId", "mailboxIds", "subject", "from", "receivedAt", "preview", "textBody", "htmlBody", "attachments"}

// fileNames are the names of the files a message carries.
func fileNames(e jmap.Email) []string {
	var out []string
	for _, p := range e.Files() {
		if p.Name != "" {
			out = append(out, p.Name)
		}
	}
	return out
}

// searchOne is one account's words-anywhere and words-in-subject results.
func (s *Service) searchOne(ctx context.Context, a MailAccount, q string, limit int, text, subject *[]string, rows map[string]jmap.Email, bins *[]string) error {
	r, _, err := s.run(ctx, a, jmap.Call("Mailbox/get", map[string]any{"properties": []string{"id", "role"}}, "m"))
	if err != nil {
		return err
	}
	var boxes struct{ List []jmap.Mailbox }
	if err := r.Get("m", &boxes); err != nil {
		return err
	}
	var skip []string
	for _, m := range boxes.List {
		if m.Role == "trash" || m.Role == "junk" {
			skip = append(skip, m.ID)
		}
	}
	*bins = skip
	filter := func(cond map[string]any) any {
		if len(skip) == 0 {
			return cond
		}
		return map[string]any{"operator": "AND", "conditions": []any{cond, map[string]any{"inMailboxOtherThan": skip}}}
	}
	sortBy := []map[string]any{{"property": "receivedAt", "isAscending": false}}
	r, _, err = s.run(ctx, a,
		jmap.Call("Email/query", map[string]any{"filter": filter(map[string]any{"text": q}), "sort": sortBy, "collapseThreads": true, "limit": limit}, "q"),
		jmap.Call("Email/query", map[string]any{"filter": filter(map[string]any{"subject": q}), "sort": sortBy, "collapseThreads": true, "limit": limit}, "s"),
		jmap.Call("Email/get", map[string]any{"#ids": jmap.Ref{ResultOf: "q", Name: "Email/query", Path: "/ids"}, "properties": rowProps}, "g"),
		jmap.Call("Email/get", map[string]any{"#ids": jmap.Ref{ResultOf: "s", Name: "Email/query", Path: "/ids"}, "properties": rowProps}, "h"))
	if err != nil {
		return err
	}
	var qa, sa struct {
		IDs []string `json:"ids"`
	}
	_ = r.Get("q", &qa)
	_ = r.Get("s", &sa)
	*text, *subject = qa.IDs, sa.IDs
	for _, id := range []string{"g", "h"} {
		var g struct{ List []jmap.Email }
		_ = r.Get(id, &g)
		for _, e := range g.List {
			rows[e.ID] = e
		}
	}
	return nil
}

func (s *Service) fetchRows(ctx context.Context, a MailAccount, ids []string, into map[string]jmap.Email, key func(int64, string) string) {
	r, _, err := s.run(ctx, a, jmap.Call("Email/get", map[string]any{"ids": ids, "properties": rowProps}, "g"))
	if err != nil {
		return
	}
	var g struct{ List []jmap.Email }
	_ = r.Get("g", &g)
	for _, e := range g.List {
		into[key(a.ID, e.ID)] = e
	}
}

// IndexAccounts is what the indexer reads: the accounts of people with
// search by meaning on, opened through the same connections.
type IndexAccounts struct{ S *Service }

// Indexed lists them.
func (p IndexAccounts) Indexed(ctx context.Context) ([]mailsrc.Account, error) {
	list, err := p.S.SemanticAccounts(ctx)
	out := make([]mailsrc.Account, len(list))
	for i, a := range list {
		out[i] = mailsrc.Account{UserID: a.UserID, AccountID: a.AccountID}
	}
	return out, err
}

// Open is the account's connection.
func (p IndexAccounts) Open(ctx context.Context, id int64) (jmap.Conn, error) {
	a, err := p.S.accountByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return p.S.connFor(ctx, a)
}
