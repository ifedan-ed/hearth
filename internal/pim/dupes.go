package pim

// Finding contacts that are the same person, and merging them.

import (
	"context"
	"sort"
	"strings"
	"time"
)

var timeNow = time.Now

// DuplicateSet is cards that look like one person, and why.
type DuplicateSet struct {
	Contacts []ContactSummary `json:"contacts"`
	// Reasons: "email", "phone", "name".
	Reasons []string `json:"reasons"`
}

// phoneKey is the last nine digits of a number: "+49 151 234567" and
// "0151 234567" are one number, without knowing the country.
func phoneKey(v string) string {
	d := digits(v)
	if len(d) < 6 {
		return ""
	}
	if len(d) > 9 {
		d = d[len(d)-9:]
	}
	return d
}

// nameKey is a name with its words sorted: "Hopper Grace" is "Grace Hopper".
func nameKey(fn string) string {
	w := strings.Fields(foldKey(fn))
	sort.Strings(w)
	return strings.Join(w, " ")
}

// levenshtein is the edit distance, stopping early past max.
func levenshtein(a, b string, max int) int {
	ra, rb := []rune(a), []rune(b)
	if d := len(ra) - len(rb); d > max || -d > max {
		return max + 1
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		best := cur[0]
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			best = min(best, cur[j])
		}
		if best > max {
			return max + 1
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

// similarNames: the same words in any order, or a typo or two apart in a
// long enough name (one edit from 5 letters, two from 10). a and b are
// foldKey'd names.
func similarNames(a, b string) bool {
	if a != "" && nameKey(a) == nameKey(b) {
		return len(a) >= 3
	}
	return closeNames(a, b)
}

// maxCloseName is the longest name, in letters, looked at for typos; longer
// ones are the same only when they are equal.
const maxCloseName = 200

func closeNames(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return len(a) >= 3
	}
	n := min(len([]rune(a)), len([]rune(b)))
	switch {
	case n > maxCloseName:
		// Every letter of one is compared with every letter of the other:
		// two names of a million letters took hours.
		return false
	case n >= 10:
		return levenshtein(a, b, 2) <= 2
	case n >= 5:
		return levenshtein(a, b, 1) <= 1
	}
	return false
}

// Duplicates groups the cards of the address books that share an email
// address or a phone number, or have very similar names. Names are only
// compared within a block of the same first letter, so a large address
// book stays fast.
func (s *Service) Duplicates(ctx context.Context, u User, books []Collection) ([]DuplicateSet, error) {
	list, err := s.ContactSummaries(ctx, u, books)
	if err != nil {
		return nil, err
	}
	// Full cards for every email and phone (the summary holds the first).
	type info struct {
		emails, phones []string
		name           string
		// rich is how much the card holds: the fullest comes first in its
		// set, the one to keep unless the person picks another.
		rich int
	}
	infos := make([]info, len(list))
	byBook := map[int64]Collection{}
	for _, b := range books {
		byBook[b.ID] = b
	}
	for i, c := range list {
		m, err := s.Contact(ctx, u, byBook[c.Book], c.URI)
		if err != nil {
			continue
		}
		for _, e := range m.Emails {
			infos[i].emails = append(infos[i].emails, strings.ToLower(strings.TrimSpace(e.Value)))
		}
		for _, p := range m.Phones {
			if k := phoneKey(p.Value); k != "" {
				infos[i].phones = append(infos[i].phones, k)
			}
		}
		infos[i].name = foldKey(m.FN)
		infos[i].rich = len(m.Phones) + len(m.Emails) + len(m.Addresses) + len(m.URLs) + len(m.Groups) + len(nonEmpty([]string{m.Org, m.Title, m.Birthday, m.Note, m.Name.Given, m.Name.Family}))
		if m.HasPhoto {
			infos[i].rich += 2
		}
	}
	// Union-find over the cards.
	parent := make([]int, len(list))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	reasons := map[int]map[string]bool{}
	join := func(a, b int, why string) {
		ra, rb := find(a), find(b)
		if ra != rb {
			parent[rb] = ra
			for w := range reasons[rb] {
				if reasons[ra] == nil {
					reasons[ra] = map[string]bool{}
				}
				reasons[ra][w] = true
			}
		}
		r := find(a)
		if reasons[r] == nil {
			reasons[r] = map[string]bool{}
		}
		reasons[r][why] = true
	}
	first := map[string]int{}
	link := func(key, why string, i int) {
		if key == "" {
			return
		}
		if j, ok := first[why+"\x00"+key]; ok {
			join(j, i, why)
		} else {
			first[why+"\x00"+key] = i
		}
	}
	blocks := map[string][]int{}
	for i, in := range infos {
		for _, e := range in.emails {
			link(e, "email", i)
		}
		for _, p := range in.phones {
			link(p, "phone", i)
		}
		if in.name != "" {
			// In the block of its first letter and of its sorted words'
			// first letter, so "Hopper Grace" meets "Grace Hopper".
			b1, b2 := string([]rune(in.name)[0]), string([]rune(nameKey(in.name))[0])
			blocks[b1] = append(blocks[b1], i)
			if b2 != b1 {
				blocks[b2] = append(blocks[b2], i)
			}
		}
	}
	for _, idx := range blocks {
		for x := 0; x < len(idx); x++ {
			for y := x + 1; y < len(idx); y++ {
				if similarNames(infos[idx[x]].name, infos[idx[y]].name) {
					join(idx[x], idx[y], "name")
				}
			}
		}
	}
	sets := map[int]*DuplicateSet{}
	members := map[int][]int{}
	var order []int
	for i := range list {
		r := find(i)
		if sets[r] == nil {
			sets[r] = &DuplicateSet{}
			order = append(order, r)
		}
		sets[r].Contacts = append(sets[r].Contacts, list[i])
		members[r] = append(members[r], i)
	}
	for r, idx := range members {
		sort.SliceStable(idx, func(a, b int) bool { return infos[idx[a]].rich > infos[idx[b]].rich })
		for j, i := range idx {
			sets[r].Contacts[j] = list[i]
		}
	}
	out := []DuplicateSet{}
	for _, r := range order {
		set := sets[r]
		if len(set.Contacts) < 2 {
			continue
		}
		for _, w := range []string{"email", "phone", "name"} {
			if reasons[r][w] {
				set.Reasons = append(set.Reasons, w)
			}
		}
		out = append(out, *set)
	}
	return out, nil
}

// MergeContacts makes one card of several: the first is kept and gets
// every distinct phone, email, address, web address, group and note of
// the others, and what it lacks (photo, birthday, organisation...); the
// others are deleted. Lines Hearth does not know are carried over unless
// the first card has the same one.
func (s *Service) MergeContacts(ctx context.Context, u User, colls map[int64]Collection, refs []ContactRef) (Contact, error) {
	if len(refs) < 2 {
		return Contact{}, ErrBadMerge
	}
	keep := colls[refs[0].Book]
	ko, target, err := s.cardAt(ctx, u, keep, refs[0].URI)
	if err != nil {
		return Contact{}, err
	}
	if keep.Access < AccessWrite {
		return Contact{}, ErrForbidden
	}
	type src struct {
		coll Collection
		obj  Object
	}
	var others []src
	for _, r := range refs[1:] {
		c, ok := colls[r.Book]
		if !ok {
			return Contact{}, ErrNotFound
		}
		if r == refs[0] {
			continue
		}
		o, card, err := s.cardAt(ctx, u, c, r.URI)
		if err != nil {
			return Contact{}, err
		}
		if c.Access < AccessWrite {
			return Contact{}, ErrForbidden
		}
		mergeInto(target, card)
		others = append(others, src{c, o})
	}
	target.set("REV", []vLine{{Name: "REV", Value: nowStamp()}})
	merged, err := s.storeCard(ctx, u, keep, ko.URI, target, Put{IfMatch: ko.ETag, Origin: "web"})
	if err != nil {
		return Contact{}, err
	}
	for _, o := range others {
		if err := s.DeleteObject(ctx, u, o.coll, o.obj.URI, Put{IfMatch: o.obj.ETag, Origin: "web"}); err != nil {
			return merged, err
		}
	}
	return merged, nil
}

// single properties: taken from another card only when the target has
// none.
var singleProps = map[string]bool{"PHOTO": true, "BDAY": true, "ANNIVERSARY": true, "GENDER": true, "ORG": true, "TITLE": true,
	"ROLE": true, "NICKNAME": true, "KIND": true, "TZ": true, "GEO": true, "LOGO": true}

// groupNotes say something of another line of their group: Apple's label
// of a number, and the country an address is written for.
var groupNotes = map[string]bool{"X-ABLABEL": true, "X-ABADR": true}

// skipProps are never copied: identity and bookkeeping.
var skipProps = map[string]bool{"VERSION": true, "UID": true, "REV": true, "PRODID": true, "FN": true, "N": true, "CLIENTPIDMAP": true}

// mergeInto adds what other has and target lacks to target.
func mergeInto(target, other *vCardLines) {
	tm := contactOf(target)
	if tm.Name == (ContactName{}) {
		if l := other.first("N"); l != nil {
			target.set("N", []vLine{{Name: "N", Value: l.Value}})
		}
	}
	// Apple's item groups (item1.TEL + item1.X-ABLabel) must not collide.
	groups := map[string]bool{}
	for _, l := range target.Lines {
		if l.Group != "" {
			groups[l.Group] = true
		}
	}
	rename := map[string]string{}
	fresh := func(g string) string {
		if g == "" {
			return ""
		}
		if n, ok := rename[g]; ok {
			return n
		}
		n := g
		for i := 1; groups[n]; i++ {
			n = "item" + itoa(100+i)
		}
		groups[n] = true
		rename[g] = n
		return n
	}
	has := func(name, norm string, f func(string) string) bool {
		for _, l := range target.get(name) {
			if f(l.Value) == norm {
				return true
			}
		}
		return false
	}
	targetGroups := categoriesOf(target)
	var notes []string
	if n := target.value("NOTE"); n != "" {
		notes = append(notes, n)
	}
	for _, l := range other.Lines {
		switch {
		case skipProps[l.Name]:
		case l.Group != "" && groupNotes[l.Name]:
			// With the line they are about, below.
		case l.Name == "CATEGORIES":
			for _, g := range splitEsc(l.Value, ',') {
				targetGroups = append(targetGroups, g)
			}
		case l.Name == "NOTE":
			n := unescText(l.Value)
			dup := false
			for _, x := range notes {
				dup = dup || strings.TrimSpace(x) == strings.TrimSpace(n)
			}
			if !dup && strings.TrimSpace(n) != "" {
				notes = append(notes, n)
			}
		case l.Name == "PHOTO":
			if target.first("PHOTO") == nil {
				if b := photoBytes(other); len(b) > 0 {
					setPhoto(target, b) // in the target's own version's form
				}
			}
		case singleProps[l.Name]:
			if target.first(l.Name) == nil {
				nl := l
				nl.regroup(fresh(l.Group))
				target.Lines = append(target.Lines, nl)
			}
		case l.Name == "TEL":
			k := phoneKey(unescText(l.Value))
			if k == "" || !has("TEL", k, func(v string) string { return phoneKey(unescText(v)) }) {
				nl := l
				nl.regroup(fresh(l.Group))
				target.Lines = append(target.Lines, nl)
			}
		case l.Name == "EMAIL":
			k := strings.ToLower(strings.TrimSpace(unescText(l.Value)))
			if !has("EMAIL", k, func(v string) string { return strings.ToLower(strings.TrimSpace(unescText(v))) }) {
				nl := l
				nl.regroup(fresh(l.Group))
				target.Lines = append(target.Lines, nl)
			}
		default:
			if !has(l.Name, l.Value, func(v string) string { return v }) {
				nl := l
				nl.regroup(fresh(l.Group))
				target.Lines = append(target.Lines, nl)
			}
		}
	}
	for _, l := range other.Lines {
		if _, copied := rename[l.Group]; copied && groupNotes[l.Name] {
			l.regroup(fresh(l.Group))
			target.Lines = append(target.Lines, l)
		}
	}
	setCategories(target, targetGroups)
	if len(notes) > 0 {
		target.setText("NOTE", strings.Join(notes, "\n\n"))
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

// regroup puts a line in another item group (its head is rebuilt).
func (l *vLine) regroup(g string) {
	if g != l.Group {
		l.Group, l.head = g, ""
	}
}
