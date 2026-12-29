// Package quota decides how much a person's own files may hold: their
// effective storage quota (roadmap, Phase 12; migration 00201).
//
// Three settings can give a person a quota, and one rule picks among
// them, written only here (Resolve):
//
//  1. their own quota (Administration > Users, the person), which always
//     wins, including an own "No limit";
//  2. else the largest quota of the groups they are in (Administration >
//     Groups): a person in a 10 GB and a 50 GB group gets 50 GB;
//  3. else the default quota (Administration > Users), for everyone
//     without one of the above, existing accounts and new ones alike;
//  4. else no limit.
//
// Every place that limits or shows a person's storage reads it through
// Read: Files' mounts (so uploads, sync, WebDAV, Photos, mail
// attachments saved to files and everything else that writes through
// Files), the shares that count against their owner, the person's
// storage view, the daily digest and the admin Users list. A space's
// libraries have quotas of their own (internal/spaces) and are not
// covered here; neither are mailboxes, whose quota is Hearth Mail's
// (Administration > Mailboxes).
//
// How long a person's meetings may last is set and picked the same way
// (meetings.go).
package quota

import (
	"context"
	"strings"

	"hearth/internal/db/store"
)

// Where an effective quota comes from, as the admin Users list says it.
const (
	// SourceOwn: the person's own quota (a number or their own No limit).
	SourceOwn = "own"
	// SourceGroup: the largest quota of their groups (EffectiveQuota.Group
	// names the group).
	SourceGroup = "group"
	// SourceDefault: the default quota.
	SourceDefault = "default"
	// SourceNone: nothing gives them a quota: no limit.
	SourceNone = "none"
)

// The API's values for a person's own quota besides a number of bytes
// (users.User.Quota and the admin PATCH): none of their own, so a
// group's or the default applies; or their own No limit. In the
// database these are NULL and -1 (DBOwn, APIOwn).
const (
	OwnNone    int64 = -1
	OwnNoLimit int64 = -2
)

// EffectiveQuota is the quota that applies to a person and where it comes
// from. Limit is in bytes (minutes for meetings), -1 for no limit.
type EffectiveQuota struct {
	Limit  int64  `json:"limit"`
	Source string `json:"source" enum:"own,group,default,none"`
	// Group is the group whose quota applies (Source "group").
	Group string `json:"group,omitempty"`
}

// GroupQuota is one group's quota among a person's groups, in bytes or,
// for meetings, minutes.
type GroupQuota struct {
	Name  string
	Limit int64
}

// Inputs is everything that decides one person's quota, as stored: Own
// is NULL for none of their own and -1 for their own No limit; Default
// is NULL for no default.
type Inputs struct {
	Own     *int64
	Groups  []GroupQuota
	Default *int64
}

// Resolve applies the rule: own, else the largest group's, else the
// default, else no limit. Between groups of the same quota the first by
// name is named, so the answer never depends on the order of the rows.
func Resolve(in Inputs) EffectiveQuota {
	if in.Own != nil {
		return EffectiveQuota{Limit: max(*in.Own, -1), Source: SourceOwn}
	}
	if g, ok := largest(in.Groups); ok {
		return EffectiveQuota{Limit: g.Limit, Source: SourceGroup, Group: g.Name}
	}
	if in.Default != nil {
		return EffectiveQuota{Limit: *in.Default, Source: SourceDefault}
	}
	return EffectiveQuota{Limit: -1, Source: SourceNone}
}

// Inherited is what would apply without the person's own quota: what the
// admin's form shows behind an empty field.
func Inherited(in Inputs) EffectiveQuota {
	in.Own = nil
	return Resolve(in)
}

// largest is the group with the largest quota (the first by name among
// equals), if any group has one.
func largest(groups []GroupQuota) (GroupQuota, bool) {
	var best GroupQuota
	found := false
	for _, g := range groups {
		if g.Limit < 0 {
			continue
		}
		if !found || g.Limit > best.Limit || (g.Limit == best.Limit && strings.ToLower(g.Name) < strings.ToLower(best.Name)) {
			best, found = g, true
		}
	}
	return best, found
}

// Read is the inputs of each of these people (ids), in one statement
// whatever their number. A person with no account row (deleted while a
// request ran) is missing from the map; Of gives them no limit.
func Read(ctx context.Context, q *store.Queries, ids ...int64) (map[int64]Inputs, error) {
	if len(ids) == 0 {
		return map[int64]Inputs{}, nil
	}
	rows, err := q.QuotaInputs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]Inputs, len(rows))
	for _, r := range rows {
		out[r.ID] = inputsOf(r)
	}
	return out, nil
}

// inputsOf is one person's row as the rule reads it.
func inputsOf(r store.QuotaInputsRow) Inputs {
	in := Inputs{Own: r.Own, Default: r.DefaultQuota}
	for i, l := range r.GroupQuotas {
		in.Groups = append(in.Groups, GroupQuota{Name: r.GroupNames[i], Limit: l})
	}
	return in
}

// Of is one person's effective quota (no limit when the account is
// gone).
func Of(ctx context.Context, q *store.Queries, id int64) (EffectiveQuota, error) {
	all, err := Read(ctx, q, id)
	if err != nil {
		return EffectiveQuota{}, err
	}
	in, ok := all[id]
	if !ok {
		return EffectiveQuota{Limit: -1, Source: SourceNone}, nil
	}
	return Resolve(in), nil
}

// APIOwn is a stored own quota as the API shows it: bytes, OwnNone or
// OwnNoLimit.
func APIOwn(stored *int64) int64 {
	switch {
	case stored == nil:
		return OwnNone
	case *stored < 0:
		return OwnNoLimit
	}
	return *stored
}

// DBOwn is an own quota from the API as stored: NULL for OwnNone, -1
// for OwnNoLimit, else the bytes. ok is false for any other negative.
func DBOwn(api int64) (stored *int64, ok bool) {
	switch {
	case api == OwnNone:
		return nil, true
	case api == OwnNoLimit:
		v := int64(-1)
		return &v, true
	case api < 0:
		return nil, false
	}
	return &api, true
}
