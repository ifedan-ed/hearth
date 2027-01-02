package imapjmap

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"

	"hearth/internal/jmap"
)

// Email/query. Conditions on headers and flags are answered from the
// cache; words in the body and arbitrary headers are the server's SEARCH,
// one per folder and condition. Folders a condition rules out (inMailbox,
// inMailboxOtherThan) are never touched.

// filterNode is a FilterOperator or a FilterCondition.
type filterNode struct {
	op    string // AND, OR, NOT; "" for a condition
	nodes []filterNode
	cond  map[string]json.RawMessage
}

// conditionKeys are the FilterCondition properties understood here.
var conditionKeys = map[string]bool{
	"inMailbox": true, "inMailboxOtherThan": true, "before": true, "after": true, "minSize": true, "maxSize": true,
	"hasKeyword": true, "notKeyword": true, "hasAttachment": true, "text": true, "body": true, "from": true, "to": true,
	"cc": true, "bcc": true, "subject": true, "header": true, "inThread": true,
	"someInThreadHaveKeyword": true, "noneInThreadHaveKeyword": true, "allInThreadHaveKeyword": true,
}

func parseFilter(raw json.RawMessage) (filterNode, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return filterNode{op: "AND"}, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return filterNode{}, methodErr("invalidArguments", "filter")
	}
	if op, ok := m["operator"]; ok {
		var n filterNode
		_ = json.Unmarshal(op, &n.op)
		if n.op != "AND" && n.op != "OR" && n.op != "NOT" {
			return filterNode{}, methodErr("unsupportedFilter", "operator "+n.op)
		}
		var conds []json.RawMessage
		_ = json.Unmarshal(m["conditions"], &conds)
		for _, c := range conds {
			child, err := parseFilter(c)
			if err != nil {
				return filterNode{}, err
			}
			n.nodes = append(n.nodes, child)
		}
		return n, nil
	}
	for k := range m {
		if !conditionKeys[k] {
			return filterNode{}, methodErr("unsupportedFilter", k)
		}
	}
	return filterNode{cond: m}, nil
}

// folderVerdict says whether a folder can hold matches: 1 yes, -1 no, 0
// depends on the messages.
func (n filterNode) folderVerdict(f *folder) int {
	if n.cond != nil {
		v := 0
		if raw, ok := n.cond["inMailbox"]; ok {
			var id string
			_ = json.Unmarshal(raw, &id)
			if id != f.id {
				return -1
			}
			v = 1
		}
		if raw, ok := n.cond["inMailboxOtherThan"]; ok {
			var ids []string
			_ = json.Unmarshal(raw, &ids)
			for _, id := range ids {
				if id == f.id {
					return -1
				}
			}
		}
		if len(n.cond) == 1 && v == 1 {
			return 1
		}
		return 0
	}
	switch n.op {
	case "AND":
		out := 1
		for _, c := range n.nodes {
			switch c.folderVerdict(f) {
			case -1:
				return -1
			case 0:
				out = 0
			}
		}
		return out
	case "OR":
		out := -1
		for _, c := range n.nodes {
			switch c.folderVerdict(f) {
			case 1:
				return 1
			case 0:
				out = 0
			}
		}
		return out
	default: // NOT: none of the conditions
		out := 1
		for _, c := range n.nodes {
			switch c.folderVerdict(f) {
			case 1:
				return -1
			case 0:
				out = 0
			}
		}
		return out
	}
}

// names says whether the filter names a folder at all (else Gmail's All
// Mail, a second copy of everything, is left out).
func (n filterNode) names(id string) bool {
	if n.cond != nil {
		var v string
		_ = json.Unmarshal(n.cond["inMailbox"], &v)
		return v == id
	}
	for _, c := range n.nodes {
		if c.names(id) {
			return true
		}
	}
	return false
}

// needsThreads says whether evaluating the filter needs conversations.
func (n filterNode) needsThreads() bool {
	if n.cond != nil {
		for k := range n.cond {
			if k == "inThread" || strings.HasSuffix(k, "InThreadHaveKeyword") {
				return true
			}
		}
		return false
	}
	for _, c := range n.nodes {
		if c.needsThreads() {
			return true
		}
	}
	return false
}

type uidSet map[uint32]bool

// evaluator evaluates a filter over one folder.
type evaluator struct {
	c       *Conn
	ctx     context.Context
	f       *folder
	threads *threadIndex
	all     uidSet
}

func (e *evaluator) eval(n filterNode) (uidSet, error) {
	if n.cond != nil {
		return e.condition(n.cond)
	}
	var out uidSet
	switch n.op {
	case "AND":
		out = copySet(e.all)
		for _, c := range n.nodes {
			s, err := e.eval(c)
			if err != nil {
				return nil, err
			}
			for u := range out {
				if !s[u] {
					delete(out, u)
				}
			}
		}
	case "OR":
		out = uidSet{}
		for _, c := range n.nodes {
			s, err := e.eval(c)
			if err != nil {
				return nil, err
			}
			for u := range s {
				out[u] = true
			}
		}
	default:
		out = copySet(e.all)
		for _, c := range n.nodes {
			s, err := e.eval(c)
			if err != nil {
				return nil, err
			}
			for u := range s {
				delete(out, u)
			}
		}
	}
	return out, nil
}

func copySet(s uidSet) uidSet {
	out := make(uidSet, len(s))
	for k := range s {
		out[k] = true
	}
	return out
}

// condition is one FilterCondition: every property must hold.
func (e *evaluator) condition(cond map[string]json.RawMessage) (uidSet, error) {
	out := copySet(e.all)
	keep := func(pred func(uint32, *message) bool) {
		for u := range out {
			if !pred(u, e.f.msgs[u]) {
				delete(out, u)
			}
		}
	}
	str := func(k string) string {
		var v string
		_ = json.Unmarshal(cond[k], &v)
		return v
	}
	for k, raw := range cond {
		switch k {
		case "inMailbox", "inMailboxOtherThan":
			// Settled per folder by folderVerdict.
			if e.f == nil || (k == "inMailbox" && str(k) != e.f.id) {
				return uidSet{}, nil
			}
		case "before", "after":
			t, err := time.Parse(time.RFC3339, str(k))
			if err != nil {
				return nil, methodErr("invalidArguments", k)
			}
			keep(func(_ uint32, m *message) bool {
				if k == "before" {
					return m.received.Before(t)
				}
				return !m.received.Before(t)
			})
		case "minSize", "maxSize":
			var n int64
			_ = json.Unmarshal(raw, &n)
			keep(func(_ uint32, m *message) bool {
				return (k == "minSize" && m.size >= n) || (k == "maxSize" && m.size < n)
			})
		case "hasKeyword", "notKeyword":
			kw := strings.ToLower(str(k))
			keep(func(_ uint32, m *message) bool { return m.keywords[kw] == (k == "hasKeyword") })
		case "hasAttachment":
			var b bool
			_ = json.Unmarshal(raw, &b)
			keep(func(_ uint32, m *message) bool { return m.hasAttach == b })
		case "from", "to", "cc", "bcc":
			needle := strings.ToLower(str(k))
			keep(func(_ uint32, m *message) bool {
				return addrMatch(map[string][]jmap.Address{"from": m.from, "to": m.to, "cc": m.cc, "bcc": m.bcc}[k], needle)
			})
		case "subject":
			needle := strings.ToLower(str(k))
			keep(func(_ uint32, m *message) bool { return strings.Contains(strings.ToLower(m.subject), needle) })
		case "inThread":
			tid := str(k)
			keep(func(u uint32, _ *message) bool { return e.threads.of[e.id(u)] == tid })
		case "someInThreadHaveKeyword", "noneInThreadHaveKeyword", "allInThreadHaveKeyword":
			kw := strings.ToLower(str(k))
			keep(func(u uint32, _ *message) bool { return e.threadKeyword(e.threads.of[e.id(u)], kw, k) })
		case "text", "body", "header":
			var h []string
			if k == "header" {
				_ = json.Unmarshal(raw, &h)
			}
			if len(h) == 2 && strings.EqualFold(h[0], "Message-ID") {
				// In the cache, exactly. Some servers' SEARCH does not find
				// it (Hearth Mail's looks in its text index).
				keep(func(_ uint32, m *message) bool { return m.messageID == strings.Trim(h[1], "<> ") })
				continue
			}
			crit := &imap.SearchCriteria{}
			switch k {
			case "text":
				crit.Text = []string{str(k)}
			case "body":
				crit.Body = []string{str(k)}
			default:
				if len(h) == 0 || len(h) > 2 {
					return nil, methodErr("invalidArguments", "header")
				}
				if len(h) == 1 {
					h = append(h, "")
				}
				crit.Header = []imap.SearchCriteriaHeaderField{{Key: h[0], Value: h[1]}}
			}
			found, err := e.c.search(e.ctx, e.f, crit)
			if err != nil {
				return nil, err
			}
			keep(func(u uint32, _ *message) bool { return found.Contains(imap.UID(u)) })
		}
	}
	return out, nil
}

func (e *evaluator) id(uid uint32) string { return emailRef{e.f.id, e.f.uidValidity, uid}.id() }

func (e *evaluator) threadKeyword(tid, kw, mode string) bool {
	any, all := false, true
	for _, id := range e.threads.members[tid] {
		m := e.c.lookup(id)
		if m == nil {
			continue
		}
		if m.keywords[kw] {
			any = true
		} else {
			all = false
		}
	}
	switch mode {
	case "someInThreadHaveKeyword":
		return any
	case "noneInThreadHaveKeyword":
		return !any
	}
	return all
}

func addrMatch(list []jmap.Address, needle string) bool {
	for _, a := range list {
		if strings.Contains(strings.ToLower(a.Email), needle) || strings.Contains(strings.ToLower(a.Name), needle) {
			return true
		}
	}
	return false
}

// uidsIn is the set a SEARCH found. It is asked about the messages known,
// never written out as a list: a server may answer a range of thousands of
// millions in one line.
func uidsIn(d *imap.SearchData) imap.UIDSet {
	s, _ := d.All.(imap.UIDSet)
	return s
}

// search runs SEARCH in one folder and returns the UIDs found.
func (c *Conn) search(ctx context.Context, f *folder, crit *imap.SearchCriteria) (imap.UIDSet, error) {
	var out imap.UIDSet
	err := c.withIMAP(ctx, func(l *link) error {
		if l.selected != f.name {
			if _, err := l.selectFolder(f.name); err != nil {
				return err
			}
		}
		d, err := l.c.UIDSearch(crit, nil).Wait()
		if err != nil {
			return err
		}
		out = uidsIn(d)
		return nil
	})
	return out, err
}

// find is lookup after caching the message's folder: for ids that come
// from outside the cache (a request naming a draft in a folder not yet
// read). Callers hold c.mu.
func (c *Conn) find(ctx context.Context, id string) (*message, error) {
	r, ok := parseEmailID(id)
	if !ok {
		return nil, nil
	}
	if err := c.listFolders(ctx, false); err != nil {
		return nil, err
	}
	f := c.acct.folders[r.folder]
	if f == nil {
		return nil, nil
	}
	if err := c.ensure(ctx, f); err != nil {
		return nil, err
	}
	return c.lookup(id), nil
}

// lookup finds a cached message by email id (nil when unknown).
func (c *Conn) lookup(id string) *message {
	r, ok := parseEmailID(id)
	if !ok {
		return nil
	}
	f := c.acct.folders[r.folder]
	if f == nil || f.msgs == nil || f.uidValidity != r.uidValidity {
		return nil
	}
	m := f.msgs[r.uid]
	if m == nil || m.deleted {
		return nil
	}
	return m
}

func (c *Conn) emailQuery(ctx context.Context, _ *exchange, raw json.RawMessage) (reply, error) {
	var args struct {
		Filter json.RawMessage `json:"filter"`
		Sort   []struct {
			Property    string `json:"property"`
			IsAscending bool   `json:"isAscending"`
		} `json:"sort"`
		Position        int     `json:"position"`
		Anchor          *string `json:"anchor"`
		AnchorOffset    int     `json:"anchorOffset"`
		Limit           *int    `json:"limit"`
		CalculateTotal  bool    `json:"calculateTotal"`
		CollapseThreads bool    `json:"collapseThreads"`
	}
	if err := decode(raw, &args); err != nil {
		return reply{}, err
	}
	asc := false
	for i, s := range args.Sort {
		if s.Property != "receivedAt" || i > 0 {
			return reply{}, methodErr("unsupportedSort", s.Property)
		}
		asc = s.IsAscending
	}
	tree, err := parseFilter(args.Filter)
	if err != nil {
		return reply{}, err
	}
	if err := c.listFolders(ctx, false); err != nil {
		return reply{}, err
	}
	if args.CollapseThreads || tree.needsThreads() {
		if err := c.loadCore(ctx); err != nil {
			return reply{}, err
		}
	}
	type hit struct {
		id string
		at time.Time
	}
	var hits []hit
	var threads *threadIndex
	for _, f := range c.sortedFolders() {
		if !f.selectable || tree.folderVerdict(f) == -1 || (f.role == "all" && !tree.names(f.id)) {
			continue
		}
		// A folder the request names is what is on screen: always checked.
		trust := recheckAfter
		if tree.names(f.id) {
			trust = 0
		}
		if err := c.ensureWithin(ctx, f, trust); err != nil {
			return reply{}, err
		}
		if threads == nil {
			threads = c.threadsNow()
		}
		all := uidSet{}
		for u, m := range f.msgs {
			if !m.deleted {
				all[u] = true
			}
		}
		ev := &evaluator{c: c, ctx: ctx, f: f, threads: threads, all: all}
		found, err := ev.eval(tree)
		if err != nil {
			return reply{}, err
		}
		for u := range found {
			hits = append(hits, hit{emailRef{f.id, f.uidValidity, u}.id(), f.msgs[u].received})
		}
	}
	// Ensuring later folders may have changed the index.
	threads = c.threadsNow()
	sort.Slice(hits, func(i, j int) bool {
		if !hits[i].at.Equal(hits[j].at) {
			return hits[i].at.After(hits[j].at) != asc
		}
		return hits[i].id > hits[j].id
	})
	ids := make([]string, 0, len(hits))
	seen := map[string]bool{}
	for _, h := range hits {
		if args.CollapseThreads {
			t := threads.of[h.id]
			if seen[t] {
				continue
			}
			seen[t] = true
		}
		ids = append(ids, h.id)
	}
	total := len(ids)
	pos := args.Position
	if args.Anchor != nil {
		at := indexOf(ids, *args.Anchor)
		if at < 0 {
			return reply{}, methodErr("anchorNotFound", "")
		}
		pos = at + args.AnchorOffset
	} else if pos < 0 {
		pos += total
	}
	if pos < 0 {
		pos = 0
	}
	if pos > total {
		pos = total
	}
	limit := 1000
	if args.Limit != nil && *args.Limit >= 0 && *args.Limit < limit {
		limit = *args.Limit
	}
	end := pos + limit
	if end > total {
		end = total
	}
	out := map[string]any{"accountId": c.account, "queryState": stateString(c.tag, c.acct.seq), "canCalculateChanges": false,
		"position": pos, "ids": ids[pos:end], "limit": limit}
	if args.CalculateTotal {
		out["total"] = total
	}
	return reply{name: "Email/query", args: out}, nil
}

func indexOf(ids []string, id string) int {
	for i, x := range ids {
		if x == id {
			return i
		}
	}
	return -1
}
