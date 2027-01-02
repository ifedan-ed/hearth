package caldav

// Finding people: principal-property-search (RFC 3744 9.4), Apple's
// calendarserver-principal-search, and the list of what may be searched.
// Clients use these to complete attendee and sharee names. The directory
// rules are the people picker's (users.SearchPeople): names find members,
// an exact address finds anyone; no listing of addresses.

import (
	"strings"

	"hearth/internal/db/store"
)

// searchPeople finds accounts for one search term: by name, and by exact
// email (a "mailto:" prefix is dropped).
func (h *Handler) searchPeople(req *request, term string, limit int32) ([]store.User, error) {
	term = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(term), "mailto:"))
	if term == "" {
		return nil, nil
	}
	if i := strings.Index(term, Base+"/principals/users/"); i >= 0 {
		term = strings.Trim(term[i+len(Base+"/principals/users/"):], "/")
	}
	rows, err := h.q.SearchPeople(req.ctx, store.SearchPeopleParams{Q: term, Lim: limit})
	if err != nil {
		return nil, err
	}
	var out []store.User
	for _, r := range rows {
		u, err := h.q.GetUser(req.ctx, r.ID)
		if err == nil {
			out = append(out, u)
		}
	}
	return out, nil
}

func (h *Handler) principalSearch(req *request, body *node) error {
	allOf := body.attr("test") == "allof"
	var sets []map[int64]store.User
	asked := map[string]bool{}
	searches := body.all(nsDAV, "property-search")
	if err := boundTests(len(searches)); err != nil {
		return err
	}
	for _, ps := range searches {
		match := strings.TrimSpace(ps.child(nsDAV, "match").textOr())
		if asked[match] {
			continue // the same words in another property find the same people
		}
		asked[match] = true
		found, err := h.searchPeople(req, match, 50)
		if err != nil {
			return err
		}
		m := map[int64]store.User{}
		for _, u := range found {
			m[u.ID] = u
		}
		sets = append(sets, m)
	}
	result := map[int64]store.User{}
	for i, s := range sets {
		for id, u := range s {
			if !allOf || i == 0 {
				result[id] = u
			}
		}
		if allOf && i > 0 {
			for id := range result {
				if _, ok := s[id]; !ok {
					delete(result, id)
				}
			}
		}
	}
	return h.writePrincipals(req, result, body)
}

func (h *Handler) csPrincipalSearch(req *request, body *node) error {
	result := map[int64]store.User{}
	tokens := body.all(nsCS, "search-token")
	if err := boundTests(len(tokens)); err != nil {
		return err
	}
	for _, t := range tokens {
		found, err := h.searchPeople(req, t.text, 50)
		if err != nil {
			return err
		}
		for _, u := range found {
			result[u.ID] = u
		}
	}
	return h.writePrincipals(req, result, body)
}

func (h *Handler) writePrincipals(req *request, users map[int64]store.User, body *node) error {
	pr, err := readProps(body)
	if err != nil {
		return err
	}
	ms := newMultistatus()
	for _, u := range users {
		t := target{res: res{kind: kPrincipal, href: principalHref(u.Username), user: u}}
		ms.add(h.describe(req, t, pr))
	}
	return writeMulti(req.w, ms)
}

func (h *Handler) principalSearchSet(req *request) error {
	req.w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	_, err := req.w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>` + "\n<d:principal-search-property-set " + rootNS + ">" +
		`<d:principal-search-property><d:prop><d:displayname/></d:prop><d:description xml:lang="en">Name</d:description></d:principal-search-property>` +
		`<d:principal-search-property><d:prop><cal:calendar-user-address-set/></d:prop><d:description xml:lang="en">Email address</d:description></d:principal-search-property>` +
		`<d:principal-search-property><d:prop><cs:email-address-set/></d:prop><d:description xml:lang="en">Email address</d:description></d:principal-search-property>` +
		"</d:principal-search-property-set>"))
	return err
}
