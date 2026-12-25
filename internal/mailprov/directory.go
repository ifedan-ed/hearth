package mailprov

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

// The mail server's directory as the reconcile and the admin pages read
// it: every account of a domain, in pages of the server's own size, each
// page one request (the ids and their objects together). A domain of 500
// mailboxes costs one request, never one per mailbox.

// Alias is another address of an account (EmailAlias) as the server
// keeps it; written back whole, so the server's own switch and
// description stay.
type Alias struct {
	Enabled     bool    `json:"enabled"`
	Name        string  `json:"name"`
	DomainID    string  `json:"domainId"`
	Description *string `json:"description"`
}

// DirAccount is x:Account (a User or a Group) as the directory lists it.
type DirAccount struct {
	ID          string           `json:"id"`
	Type        string           `json:"@type"`
	Name        string           `json:"name"`
	DomainID    string           `json:"domainId"`
	Address     string           `json:"emailAddress"`
	Description *string          `json:"description"`
	Quotas      map[string]int64 `json:"quotas"`
	Used        int64            `json:"usedDiskQuota"`
	Aliases     map[string]Alias `json:"aliases"`
	// ExternalID is the account's mark (MarkOf, or an older or another
	// Hearth's: readMark); nil for one no Hearth made or linked.
	ExternalID *string `json:"externalId"`
}

// QuotaMB is the account's disk quota in MB (0: the server's own).
func (a DirAccount) QuotaMB() int64 { return a.Quotas["maxDiskQuota"] >> 20 }

// dirProps are the properties a listing reads.
var dirProps = []string{"@type", "name", "domainId", "emailAddress", "description", "quotas", "usedDiskQuota", "aliases", "externalId"}

// ErrIncomplete: the server's listing did not hold together (fewer
// accounts than the total it named, an id it listed and then did not
// return). Nothing may be decided from such a listing: a mailbox that
// merely was not listed must never be taken for one that is gone.
var ErrIncomplete = errors.New("mailprov: the mail server's listing is incomplete")

// Directory is every account of the domain. It is read page by page and
// checked against the server's own count: each page's objects must be
// the ids that page listed, and the pages together must be the total the
// server named at the start and still names at the end. Anything else is
// ErrIncomplete.
func (c *Client) Directory(ctx context.Context, domainID string) ([]DirAccount, error) {
	out, err := c.listing(ctx, map[string]any{"domainId": domainID})
	if err != nil {
		return nil, err
	}
	for _, a := range out {
		if a.DomainID != domainID {
			return nil, fmt.Errorf("%w: an account of another domain", ErrIncomplete)
		}
	}
	return out, nil
}

// GroupMembers is every account that belongs to a group mailbox, read as
// Directory reads a domain: a group may have more members than the server
// gives at once.
func (c *Client) GroupMembers(ctx context.Context, groupID string) ([]DirAccount, error) {
	return c.listing(ctx, map[string]any{"memberGroupIds": groupID})
}

// listing is every account a filter finds, in pages, checked as Directory
// says.
func (c *Client) listing(ctx context.Context, filter map[string]any) ([]DirAccount, error) {
	if _, err := c.capability(ctx); err != nil {
		return nil, err
	}
	c.mu.Lock()
	page := c.maxGet
	c.mu.Unlock()
	var out []DirAccount
	seen := map[string]bool{}
	total := -1
	for pos := 0; total < 0 || pos < total; pos += page {
		r, err := c.Batch(ctx,
			// Sorted by id, oldest first, said outright: pages by position
			// hold together only in one order, and an account made while
			// the listing is read lands at the end instead of moving
			// every later page by one (the server's own default order is
			// newest first).
			Invocation{Method: "x:Account/query", ID: "q", Args: map[string]any{"filter": filter,
				"sort": []map[string]any{{"property": "id", "isAscending": true}}, "position": pos, "limit": page, "calculateTotal": true}},
			Invocation{Method: "x:Account/get", ID: "g", Args: map[string]any{
				"#ids": map[string]any{"resultOf": "q", "name": "x:Account/query", "path": "/ids"}, "properties": dirProps}})
		if err != nil {
			return nil, err
		}
		var q struct {
			IDs   []string `json:"ids"`
			Total *int     `json:"total"`
		}
		var g struct {
			List     []DirAccount `json:"list"`
			NotFound []string     `json:"notFound"`
		}
		if err := json.Unmarshal(r["q"], &q); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrIncomplete, err)
		}
		if err := json.Unmarshal(r["g"], &g); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrIncomplete, err)
		}
		if q.Total == nil {
			return nil, fmt.Errorf("%w: no total", ErrIncomplete)
		}
		if total >= 0 && *q.Total != total {
			return nil, fmt.Errorf("%w: the total moved from %d to %d while it was read", ErrIncomplete, total, *q.Total)
		}
		total = *q.Total
		if len(g.NotFound) > 0 || len(g.List) != len(q.IDs) || (len(q.IDs) == 0 && pos < total) {
			return nil, fmt.Errorf("%w: %d ids, %d accounts at %d of %d", ErrIncomplete, len(q.IDs), len(g.List), pos, total)
		}
		listed := make(map[string]bool, len(q.IDs))
		for _, id := range q.IDs {
			listed[id] = true
		}
		for _, a := range g.List {
			if !listed[a.ID] || seen[a.ID] {
				return nil, fmt.Errorf("%w: an account that was not asked for at %d of %d", ErrIncomplete, pos, total)
			}
			seen[a.ID] = true
			out = append(out, a)
		}
	}
	if len(out) != total {
		return nil, fmt.Errorf("%w: %d of %d accounts", ErrIncomplete, len(out), total)
	}
	return out, nil
}

// Exists says which of these account ids the server holds, asked by id
// (never through a listing): how the reconcile makes sure a mailbox it
// did not see listed is really gone.
func (c *Client) Exists(ctx context.Context, ids []string) (map[string]bool, error) {
	out := make(map[string]bool, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	if _, err := c.capability(ctx); err != nil {
		return nil, err
	}
	c.mu.Lock()
	page := c.maxGet
	c.mu.Unlock()
	for i := 0; i < len(ids); i += page {
		part := ids[i:min(i+page, len(ids))]
		var g struct {
			List []struct {
				ID string `json:"id"`
			} `json:"list"`
			NotFound []string `json:"notFound"`
		}
		if err := c.Call(ctx, "x:Account/get", map[string]any{"ids": part, "properties": []string{"name"}}, &g); err != nil {
			return nil, err
		}
		// Each id must be answered one way or the other.
		if len(g.List)+len(g.NotFound) != len(part) {
			return nil, fmt.Errorf("%w: %d ids asked, %d answered", ErrIncomplete, len(part), len(g.List)+len(g.NotFound))
		}
		for _, a := range g.List {
			out[a.ID] = true
		}
	}
	return out, nil
}

// Update changes several accounts (each id's patch) in as few requests
// as the server's limit allows, and returns what it refused, by id: one
// refused account (an address taken) never stops the others.
func (c *Client) Update(ctx context.Context, patches map[string]map[string]any) (map[string]*SetError, error) {
	refused := map[string]*SetError{}
	if len(patches) == 0 {
		return refused, nil
	}
	if _, err := c.capability(ctx); err != nil {
		return nil, err
	}
	c.mu.Lock()
	page := c.maxSet
	c.mu.Unlock()
	ids := make([]string, 0, len(patches))
	for id := range patches {
		ids = append(ids, id)
	}
	for i := 0; i < len(ids); i += page {
		part := map[string]any{}
		for _, id := range ids[i:min(i+page, len(ids))] {
			part[id] = patches[id]
		}
		r, err := c.roundTrip(ctx, []Invocation{{Method: "x:Account/set", ID: "u", Args: map[string]any{"update": part}}})
		if err != nil {
			return nil, err
		}
		var set struct {
			Updated    map[string]json.RawMessage `json:"updated"`
			NotUpdated map[string]setError        `json:"notUpdated"`
		}
		if err := json.Unmarshal(r["u"], &set); err != nil {
			return nil, err
		}
		for id, e := range set.NotUpdated {
			refused[id] = &SetError{Method: "x:Account/set", Type: e.Type, Description: e.Description, Properties: e.Properties}
		}
		// An id neither updated nor refused was not answered: not done.
		for id := range part {
			if _, ok := set.Updated[id]; !ok && refused[id] == nil {
				return nil, fmt.Errorf("mailprov: x:Account/set did not answer for %s", id)
			}
		}
	}
	return refused, nil
}

// AliasList is the server's alias list ({"0": ..., "1": ...}) for these
// aliases in order.
func AliasList(list []Alias) map[string]any {
	out := make(map[string]any, len(list))
	for i, a := range list {
		out[strconv.Itoa(i)] = a
	}
	return out
}
