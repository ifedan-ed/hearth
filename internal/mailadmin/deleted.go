package mailadmin

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/fault"
	"hearth/internal/mailprov"
)

// Deleted mail (Administration, Mailboxes): the mail server can keep what
// is deleted for good for some days (its x:DataRetention
// archiveDeletedItemsFor; off by default), and put it back. The switch
// and the days are the server's for every mailbox; what can come back is
// listed per mailbox. An administrator sees who a message was from, when
// it came and when it was deleted; the subject only in their own mailbox.

// DeletedMailKept is whether deleted mail is kept, and how many days
// (0: not kept).
type DeletedMailKept struct {
	Days int `json:"days" minimum:"0" maximum:"365"`
}

const dayMillis = 24 * 60 * 60 * 1000

// DeletedKept reads how long deleted mail is kept.
func (s *Service) DeletedKept(ctx context.Context) (DeletedMailKept, error) {
	c, err := s.client()
	if err != nil {
		return DeletedMailKept{}, err
	}
	var r struct {
		List []struct {
			For *int64 `json:"archiveDeletedItemsFor"`
		}
	}
	if err := c.Call(ctx, "x:DataRetention/get", map[string]any{"ids": []string{"singleton"}, "properties": []string{"archiveDeletedItemsFor"}}, &r); err != nil {
		return DeletedMailKept{}, s.refusal(ctx, err)
	}
	if len(r.List) != 1 || r.List[0].For == nil {
		return DeletedMailKept{}, nil
	}
	return DeletedMailKept{Days: int(math.Ceil(float64(*r.List[0].For) / dayMillis))}, nil
}

// SetDeletedKept keeps deleted mail for so many days from now on, or not
// at all (0). What is already kept stays until its own time.
func (s *Service) SetDeletedKept(ctx context.Context, actor audit.Actor, in DeletedMailKept) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	var keep any
	if in.Days > 0 {
		keep = int64(in.Days) * dayMillis
	}
	r, err := c.Batch(ctx, mailprov.Invocation{Method: "x:DataRetention/set", ID: "r", Args: map[string]any{
		"update": map[string]any{"singleton": map[string]any{"archiveDeletedItemsFor": keep}}}})
	if err != nil {
		return s.refusal(ctx, err)
	}
	if err := s.record(ctx, actor, "deleted.keep", "deleted mail", map[string]any{"days": in.Days}); err != nil {
		return err
	}
	if why := notApplied(r); why != "" {
		return fault.New(502, "mail_not_applied", why)
	}
	return nil
}

// DeletedMail is a mailbox's deleted mail that can come back, the last
// deleted first; Total how much there is.
type DeletedMail struct {
	Address  string           `json:"address"`
	Total    int              `json:"total"`
	Messages []DeletedMessage `json:"messages"`
}

// DeletedMessage is one of them.
type DeletedMessage struct {
	ID   string `json:"id"`
	From string `json:"from"`
	// Subject only in the administrator's own mailbox.
	Subject  string    `json:"subject,omitempty"`
	Received time.Time `json:"received"`
	Deleted  time.Time `json:"deleted"`
	// Until is when it is gone for good.
	Until time.Time `json:"until"`
	Size  int64     `json:"size"`
	// Returning: asked back, the server is at it.
	Returning bool `json:"returning,omitempty"`
}

// deletedShown is how many the page lists.
const deletedShown = 200

type archivedJSON struct {
	ID       string    `json:"id"`
	From     string    `json:"from"`
	Subject  string    `json:"subject"`
	Received time.Time `json:"receivedAt"`
	Archived time.Time `json:"archivedAt"`
	Until    time.Time `json:"archivedUntil"`
	Size     int64     `json:"size"`
	Status   string    `json:"status"`
}

// archived asks for a mailbox's kept messages: up to limit of them.
func archived(ctx context.Context, c *mailprov.Client, account string, limit int) ([]archivedJSON, int, error) {
	r, err := c.Batch(ctx,
		mailprov.Invocation{Method: "x:ArchivedItem/query", ID: "q", Args: map[string]any{"accountId": account, "filter": map[string]any{"@type": "Email"}, "limit": limit, "calculateTotal": true}},
		mailprov.Invocation{Method: "x:ArchivedItem/get", ID: "g", Args: map[string]any{"accountId": account,
			"#ids": map[string]any{"resultOf": "q", "name": "x:ArchivedItem/query", "path": "/ids"}}},
	)
	if err != nil {
		return nil, 0, err
	}
	var q struct {
		Total int `json:"total"`
	}
	var g struct{ List []archivedJSON }
	if err := json.Unmarshal(r["q"], &q); err != nil {
		return nil, 0, err
	}
	if err := json.Unmarshal(r["g"], &g); err != nil {
		return nil, 0, err
	}
	return g.List, max(q.Total, len(g.List)), nil
}

// Deleted lists a mailbox's deleted mail that can come back, for viewer
// (their Hearth id). The look is in the audit log.
func (s *Service) Deleted(ctx context.Context, actor audit.Actor, viewer int64, id string) (DeletedMail, error) {
	c, err := s.client()
	if err != nil {
		return DeletedMail{}, err
	}
	a, err := s.account(ctx, c, id, "User")
	if err != nil {
		return DeletedMail{}, err
	}
	h, err := s.hearthOf(ctx, c, a)
	if err != nil {
		return DeletedMail{}, err
	}
	own := h != nil && h.UserID == viewer && viewer != 0
	list, total, err := archived(ctx, c, id, deletedShown)
	if err != nil {
		return DeletedMail{}, s.refusal(ctx, err)
	}
	out := DeletedMail{Address: strings.ToLower(a.Address), Total: total, Messages: []DeletedMessage{}}
	for _, m := range list {
		d := DeletedMessage{ID: m.ID, From: m.From, Received: m.Received, Deleted: m.Archived, Until: m.Until, Size: m.Size, Returning: m.Status == "requestRestore"}
		if own {
			d.Subject = m.Subject
		}
		out.Messages = append(out.Messages, d)
	}
	return out, s.record(ctx, actor, "deleted.list", a.Address, map[string]any{"found": total})
}

// PutBack asks the server to put deleted messages back where they were:
// the ones named, or all of the mailbox's (none named). It says how many
// it asked for.
func (s *Service) PutBack(ctx context.Context, actor audit.Actor, id string, messages []string) (int, error) {
	c, err := s.client()
	if err != nil {
		return 0, err
	}
	a, err := s.account(ctx, c, id, "User")
	if err != nil {
		return 0, err
	}
	asked := 0
	ask := func(ids []string) error {
		update := map[string]any{}
		for _, m := range ids {
			update[m] = map[string]any{"status": "requestRestore"}
		}
		if err := c.Call(ctx, "x:ArchivedItem/set", map[string]any{"accountId": id, "update": update}, nil); err != nil {
			return s.refusal(ctx, err)
		}
		asked += len(ids)
		return nil
	}
	if len(messages) > 0 {
		err = ask(messages)
	} else {
		// All of them, in turns of what one request takes. The server names
		// so many at a time, so the list is walked to its end; those asked
		// for stay on it until it has put them back, and then move the rest
		// up past the walk, so it is walked again until nothing on it is new.
		done := map[string]bool{}
		for at, found := 0, false; err == nil; {
			var q struct{ IDs []string }
			if err = c.Call(ctx, "x:ArchivedItem/query", map[string]any{"accountId": id, "filter": map[string]any{"@type": "Email"}, "position": at}, &q); err != nil {
				err = s.refusal(ctx, err)
				break
			}
			if len(q.IDs) == 0 {
				if !found {
					break
				}
				at, found = 0, false
				continue
			}
			at += len(q.IDs)
			fresh := slices.DeleteFunc(q.IDs, func(m string) bool { return done[m] })
			found = found || len(fresh) > 0
			for turn := range slices.Chunk(fresh, deletedShown) {
				if err = ask(turn); err != nil {
					break
				}
				for _, m := range turn {
					done[m] = true
				}
			}
		}
	}
	if asked > 0 {
		if rec := s.record(ctx, actor, "deleted.restore", a.Address, map[string]any{"messages": asked}); err == nil {
			err = rec
		}
	}
	return asked, err
}
