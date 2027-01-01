package mailsrc

import (
	"context"
	"errors"
	"slices"
	"time"

	"hearth/internal/index"
)

// What the Mail screen asks of the index: its own search fuses each mail
// server's word search with hits by meaning, and "similar messages"
// starts from one message. Both are the content index's meaning finder
// narrowed to mail and to the chosen mailboxes, as the person.

// Hit is one message found by meaning.
type Hit struct {
	AccountID int64   `json:"account"`
	EmailID   string  `json:"emailId"`
	Score     float64 `json:"score"`
}

// ErrNotOn: none of the named mailboxes is indexed for this person.
var ErrNotOn = errors.New("mail search is not on for these mailboxes")

// query is the index query for the person's mail in these mailboxes
// (those of them that are theirs and indexed; ErrNotOn when none is).
func (s *Source) query(ctx context.Context, userID int64, accountIDs []int64, limit int) (index.Query, error) {
	rows, err := s.q.MailIndexableOfUser(ctx, userID)
	if err != nil {
		return index.Query{}, err
	}
	q := index.Query{Kinds: []string{Kind}, Limit: limit}
	for _, r := range rows {
		if slices.Contains(accountIDs, r.ID) {
			q.Scopes = append(q.Scopes, Scope(r.ID))
		}
	}
	if len(q.Scopes) == 0 {
		return q, ErrNotOn
	}
	return q, nil
}

// Search returns the person's messages in the named mailboxes nearest in
// meaning to the query, themselves or in a file they carry, best first,
// one entry a message.
func (s *Source) Search(ctx context.Context, userID int64, text string, accountIDs []int64, limit int) ([]Hit, error) {
	q, err := s.query(ctx, userID, accountIDs, 2*limit)
	if err != nil {
		return nil, err
	}
	q.Text = text
	found, err := s.x.Meaning(ctx, index.Viewer{ID: userID}, q)
	return hits(found, "", limit), err
}

// Similar returns the person's messages in the named mailboxes nearest
// in meaning to one of their messages, that message left out.
func (s *Source) Similar(ctx context.Context, userID, accountID int64, emailID string, accountIDs []int64, limit int) ([]Hit, error) {
	q, err := s.query(ctx, userID, accountIDs, 2*limit)
	if err != nil {
		return nil, err
	}
	found, err := s.x.Similar(ctx, index.Viewer{ID: userID}, Kind, Ref(accountID, emailID), q)
	return hits(found, Ref(accountID, emailID), limit), err
}

// hits are the messages of what was found, at most limit: a message and
// its files are one entry, at the place of the best of them; except, a
// message's ref, is left out with its files.
func hits(found []index.Scored, except string, limit int) []Hit {
	out := make([]Hit, 0, len(found))
	seen := map[string]bool{except: true}
	for _, f := range found {
		acct, email, _, ok := parseRef(f.Ref)
		if msg := Ref(acct, email); ok && !seen[msg] && len(out) < limit {
			seen[msg] = true
			out = append(out, Hit{AccountID: acct, EmailID: email, Score: f.Score})
		}
	}
	return out
}

// AccountStatus is one mailbox's progress.
type AccountStatus struct {
	AccountID int64 `json:"account"`
	// State is idle, backfilling, syncing or error.
	State      string     `json:"state"`
	Indexed    int        `json:"indexed"`
	Total      *int       `json:"total"`
	LastSyncAt *time.Time `json:"lastSyncAt"`
	Error      *string    `json:"error"`
}

// Status is a person's progress per mailbox, and whether search by
// meaning works on this server (the admin's model and the vector store,
// shared by everyone).
type Status struct {
	Accounts []AccountStatus `json:"accounts"`
	Model    struct {
		Name string `json:"name"`
		OK   bool   `json:"ok"`
	} `json:"model"`
	Qdrant struct {
		OK bool `json:"ok"`
	} `json:"qdrant"`
	// Error says why indexing cannot work now (the model or Qdrant).
	Error *string `json:"error"`
}

// Status is the person's progress per indexed mailbox.
func (s *Source) Status(ctx context.Context, userID int64) (Status, error) {
	st := Status{Accounts: []AccountStatus{}}
	m := s.x.MeaningHealth(ctx)
	st.Model.Name, st.Model.OK, st.Qdrant.OK = m.Model, m.ModelOK, m.VectorsOK
	if m.Problem != "" {
		st.Error = &m.Problem
	}
	rows, err := s.q.MailIndexAccountsOfUser(ctx, userID)
	if err != nil {
		return st, err
	}
	scopes := make([]string, len(rows))
	for i, r := range rows {
		scopes[i] = Scope(r.AccountID)
	}
	counts, err := s.q.IndexScopeCounts(ctx, scopes)
	if err != nil {
		return st, err
	}
	ready := map[string]int{}
	for _, c := range counts {
		ready[c.Scope] = int(c.Ready)
	}
	for _, r := range rows {
		a := AccountStatus{AccountID: r.AccountID, State: r.State, Indexed: ready[Scope(r.AccountID)], LastSyncAt: r.LastSyncAt}
		// Without a total the first pass has not counted the mailbox yet.
		if r.Total > 0 || r.BackfillDone {
			t := int(r.Total)
			a.Total = &t
		}
		if r.LastError != "" {
			e := r.LastError
			a.Error = &e
		}
		st.Accounts = append(st.Accounts, a)
	}
	return st, nil
}

// Meaning says whether mail is also found by meaning on this server (an
// embedding model is chosen and the vector store is there); mail is
// found by its words either way.
func (s *Source) Meaning(ctx context.Context) bool { return s.x.MeaningHealth(ctx).Model != "" }
