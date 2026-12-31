package pim

// What the contacts screens do: list, read, write, photos, groups, import,
// export, duplicates and merging, moving between address books. All of it
// goes through PutObject and DeleteObject, so the checks, sync tokens and
// live updates are the same as for a DAV client.

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"hearth/internal/fault"
)

// ContactRef names one card.
type ContactRef struct {
	Book int64  `json:"book"`
	URI  string `json:"uri"`
}

var (
	ErrNotBook  = fault.Invalid("not_address_book", "This is not an address book")
	ErrNoPhoto  = fault.New(404, "no_photo", "This contact has no photo")
	ErrBadMerge = fault.Invalid("merge", "Choose two or more contacts to merge")
)

// NewUID is a random UUID (version 4), as clients make them.
func NewUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// safeURI turns a UID into a resource name, or makes one.
var uriSafe = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,200}$`)

func uriFor(uid, ext string) string {
	if uriSafe.MatchString(uid) && !strings.HasPrefix(uid, ".") {
		return uid + ext
	}
	return NewUID() + ext
}

func (s *Service) book(coll Collection) error {
	if coll.Kind != KindAddressBook {
		return ErrNotBook
	}
	return nil
}

// cardAt reads one card's lines.
func (s *Service) cardAt(ctx context.Context, u User, coll Collection, uri string) (Object, *vCardLines, error) {
	if err := s.book(coll); err != nil {
		return Object{}, nil, err
	}
	o, err := s.Object(ctx, u, coll, uri)
	if err != nil {
		return Object{}, nil, err
	}
	cards, err := parseVRaw([]byte(o.Data))
	if err != nil {
		return Object{}, nil, &Invalid{Reason: err.Error()}
	}
	return o, cards[0], nil
}

// ContactSummaries lists every card in the address books given.
func (s *Service) ContactSummaries(ctx context.Context, u User, books []Collection) ([]ContactSummary, error) {
	out := []ContactSummary{}
	for _, b := range books {
		if b.Kind != KindAddressBook {
			continue
		}
		objs, err := s.Objects(ctx, u, b)
		if err != nil {
			return nil, err
		}
		for _, o := range objs {
			cards, err := parseVRaw([]byte(o.Data))
			if err != nil {
				continue
			}
			sm := summaryOf(cards[0])
			sm.Book, sm.URI, sm.ETag = b.ID, o.URI, o.ETag
			out = append(out, sm)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SortKey < out[j].SortKey })
	return out, nil
}

// Contact reads one card in full.
func (s *Service) Contact(ctx context.Context, u User, coll Collection, uri string) (Contact, error) {
	o, c, err := s.cardAt(ctx, u, coll, uri)
	if err != nil {
		return Contact{}, err
	}
	m := contactOf(c)
	m.Book, m.URI, m.ETag = coll.ID, o.URI, o.ETag
	return m, nil
}

// storeCard writes a card's lines and reads the result back as a model.
func (s *Service) storeCard(ctx context.Context, u User, coll Collection, uri string, c *vCardLines, p Put) (Contact, error) {
	o, _, err := s.PutObject(ctx, u, coll, uri, c.encode(), p)
	if err != nil {
		return Contact{}, err
	}
	m := contactOf(c)
	m.Book, m.URI, m.ETag = coll.ID, o.URI, o.ETag
	return m, nil
}

// CreateContact adds a card made from the model (vCard 4.0).
func (s *Service) CreateContact(ctx context.Context, u User, coll Collection, m Contact) (Contact, error) {
	if err := s.book(coll); err != nil {
		return Contact{}, err
	}
	uid := NewUID()
	c := newCardLines(uid)
	applyContact(c, m)
	return s.storeCard(ctx, u, coll, uid+".vcf", c, Put{IfNoneMatch: true, Origin: "web"})
}

// UpdateContact writes the model onto the stored card. etag is the
// version the person edited ("" to overwrite whatever is there).
func (s *Service) UpdateContact(ctx context.Context, u User, coll Collection, uri, etag string, m Contact) (Contact, error) {
	o, c, err := s.cardAt(ctx, u, coll, uri)
	if err != nil {
		return Contact{}, err
	}
	if etag == "" {
		etag = o.ETag
	}
	applyContact(c, m)
	return s.storeCard(ctx, u, coll, uri, c, Put{IfMatch: etag, Origin: "web"})
}

// DeleteContact removes a card.
func (s *Service) DeleteContact(ctx context.Context, u User, coll Collection, uri, etag string) error {
	if err := s.book(coll); err != nil {
		return err
	}
	return s.DeleteObject(ctx, u, coll, uri, Put{IfMatch: etag, Origin: "web"})
}

// ContactPhoto is a card's photo bytes and the card's etag.
func (s *Service) ContactPhoto(ctx context.Context, u User, coll Collection, uri string) ([]byte, string, error) {
	o, c, err := s.cardAt(ctx, u, coll, uri)
	if err != nil {
		return nil, "", err
	}
	b := photoBytes(c)
	if len(b) == 0 {
		return nil, "", ErrNoPhoto
	}
	return b, o.ETag, nil
}

// SetContactPhoto puts a JPEG (already cropped and sized by the caller) on
// a card, or removes the photo (nil).
func (s *Service) SetContactPhoto(ctx context.Context, u User, coll Collection, uri string, jpeg []byte) (Contact, error) {
	o, c, err := s.cardAt(ctx, u, coll, uri)
	if err != nil {
		return Contact{}, err
	}
	setPhoto(c, jpeg)
	return s.storeCard(ctx, u, coll, uri, c, Put{IfMatch: o.ETag, Origin: "web"})
}

// GroupCount is a group and how many cards are in it.
type GroupCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// Groups lists the groups (CATEGORIES) used in the address books, by name.
func (s *Service) Groups(ctx context.Context, u User, books []Collection) ([]GroupCount, error) {
	list, err := s.ContactSummaries(ctx, u, books)
	if err != nil {
		return nil, err
	}
	counts := map[string]*GroupCount{}
	for _, c := range list {
		for _, g := range c.Groups {
			k := strings.ToLower(g)
			if counts[k] == nil {
				counts[k] = &GroupCount{Name: g}
			}
			counts[k].Count++
		}
	}
	out := []GroupCount{}
	for _, g := range counts {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

// editGroups changes the groups of one card with f, and stores it if they
// changed. It reports whether it did.
func (s *Service) editGroups(ctx context.Context, u User, coll Collection, uri string, f func([]string) []string) (bool, error) {
	o, c, err := s.cardAt(ctx, u, coll, uri)
	if err != nil {
		return false, err
	}
	old := categoriesOf(c)
	now := f(append([]string(nil), old...))
	if strings.Join(old, "\x00") == strings.Join(now, "\x00") {
		return false, nil
	}
	setCategories(c, now)
	c.set("REV", []vLine{{Name: "REV", Value: nowStamp()}})
	_, _, err = s.PutObject(ctx, u, coll, uri, c.encode(), Put{IfMatch: o.ETag, Origin: "web"})
	return err == nil, err
}

// SetGroupMembers adds cards to a group, or takes them out (where the
// person can write; a card of a book they only read stays as it is).
func (s *Service) SetGroupMembers(ctx context.Context, u User, colls map[int64]Collection, refs []ContactRef, group string, add bool) (int, error) {
	group = strings.TrimSpace(group)
	if group == "" || len(group) > 200 {
		return 0, fault.Invalid("group", "Give the group a name")
	}
	n := 0
	for _, r := range refs {
		coll, ok := colls[r.Book]
		if !ok {
			return n, ErrNotFound
		}
		if !add && coll.Access < AccessWrite {
			continue
		}
		changed, err := s.editGroups(ctx, u, coll, r.URI, func(gs []string) []string {
			var out []string
			found := false
			for _, g := range gs {
				if strings.EqualFold(g, group) {
					found = true
					if !add {
						continue
					}
				}
				out = append(out, g)
			}
			if add && !found {
				out = append(out, group)
			}
			return out
		})
		if err != nil {
			return n, err
		}
		if changed {
			n++
		}
	}
	return n, nil
}

// RenameGroup renames a group on every card in the address books (to an
// existing name: the two groups become one). It returns how many cards
// changed.
func (s *Service) RenameGroup(ctx context.Context, u User, books []Collection, from, to string) (int, error) {
	to = strings.TrimSpace(to)
	if to == "" || len(to) > 200 {
		return 0, fault.Invalid("group", "Give the group a name")
	}
	list, err := s.ContactSummaries(ctx, u, books)
	if err != nil {
		return 0, err
	}
	byID := map[int64]Collection{}
	for _, b := range books {
		byID[b.ID] = b
	}
	n := 0
	for _, c := range list {
		in := false
		for _, g := range c.Groups {
			in = in || strings.EqualFold(g, from)
		}
		if !in || byID[c.Book].Access < AccessWrite {
			continue
		}
		changed, err := s.editGroups(ctx, u, byID[c.Book], c.URI, func(gs []string) []string {
			var out []string
			seen := map[string]bool{}
			for _, g := range gs {
				if strings.EqualFold(g, from) {
					g = to
				}
				if !seen[strings.ToLower(g)] {
					seen[strings.ToLower(g)] = true
					out = append(out, g)
				}
			}
			return out
		})
		if err != nil {
			return n, err
		}
		if changed {
			n++
		}
	}
	return n, nil
}

// ImportResult says how an import went, card by card for the failures.
type ImportResult struct {
	Created int           `json:"created"`
	Updated int           `json:"updated"`
	Failed  []ImportError `json:"failed"`
}

// ImportError is one card that could not be imported.
type ImportError struct {
	Index  int    `json:"index"` // 1-based, in the file
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// MaxImportCards bounds one import.
const MaxImportCards = 20000

// ImportVCards adds every card in a text to an address book: vCard 2.1
// (as old phones export) is turned into 3.0, a card without a UID gets
// one, without a name gets one from its other fields. A card whose UID is
// already in the book replaces it (importing an export again updates).
func (s *Service) ImportVCards(ctx context.Context, u User, coll Collection, data []byte) (ImportResult, error) {
	res := ImportResult{Failed: []ImportError{}}
	if err := s.book(coll); err != nil {
		return res, err
	}
	if coll.Access < AccessWrite {
		return res, ErrForbidden
	}
	cards, err := parseVRaw(data)
	if err != nil {
		return res, fault.Invalid("vcard", "Not a vCard file: "+err.Error())
	}
	if len(cards) > MaxImportCards {
		return res, fault.Invalid("too_many", fmt.Sprintf("At most %d contacts in one file", MaxImportCards))
	}
	for i, c := range cards {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		c.upgrade21()
		if v := c.version(); v != "3.0" && v != "4.0" {
			c.set("VERSION", []vLine{{Name: "VERSION", Value: "3.0"}})
		}
		uid := strings.TrimSpace(c.value("UID"))
		if uid == "" {
			uid = NewUID()
			c.set("UID", []vLine{{Name: "UID", Value: uid}})
		}
		m := contactOf(c)
		if c.value("FN") == "" {
			c.setText("FN", m.FN)
		}
		if c.version() == "3.0" && c.first("N") == nil {
			c.set("N", []vLine{{Name: "N", Value: ";;;;"}})
		}
		uri := uriFor(uid, ".vcf")
		put := Put{IfNoneMatch: true, Origin: OriginImport}
		if old, err := s.ObjectByUID(ctx, u, coll, uid); err == nil {
			uri, put = old.URI, Put{IfMatch: old.ETag, Origin: OriginImport}
		}
		_, created, err := s.PutObject(ctx, u, coll, uri, c.encode(), put)
		if err != nil {
			reason := err.Error()
			if inv, ok := AsInvalid(err); ok {
				reason = inv.Reason
			} else if f, ok := fault.As(err); ok {
				reason = f.Message
			}
			res.Failed = append(res.Failed, ImportError{Index: i + 1, Name: m.FN, Reason: reason})
			continue
		}
		if created {
			res.Created++
		} else {
			res.Updated++
		}
	}
	return res, nil
}

// ExportVCards is the cards of an address book (or only those named) as
// one .vcf text, each as stored.
func (s *Service) ExportVCards(ctx context.Context, u User, coll Collection, uris []string) ([]byte, error) {
	if err := s.book(coll); err != nil {
		return nil, err
	}
	var objs []Object
	var err error
	if len(uris) > 0 {
		objs, err = s.ObjectsAt(ctx, u, coll, uris)
	} else {
		objs, err = s.Objects(ctx, u, coll)
	}
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	for _, o := range objs {
		d := strings.TrimRight(o.Data, "\r\n")
		b.WriteString(d)
		b.WriteString("\r\n")
	}
	return b.Bytes(), nil
}

// CopyContact copies (or moves) a card to another address book. A copy
// into a book that already holds the UID gets a new one.
func (s *Service) CopyContact(ctx context.Context, u User, from Collection, uri string, to Collection, move bool) (Contact, error) {
	if err := s.book(to); err != nil {
		return Contact{}, err
	}
	o, c, err := s.cardAt(ctx, u, from, uri)
	if err != nil {
		return Contact{}, err
	}
	if from.ID == to.ID {
		return s.Contact(ctx, u, to, uri)
	}
	if move {
		n, err := s.MoveObject(ctx, u, from, uri, to, uri)
		if err != nil {
			return Contact{}, err
		}
		return s.Contact(ctx, u, to, n.URI)
	}
	uid := strings.TrimSpace(c.value("UID"))
	if _, err := s.ObjectByUID(ctx, u, to, uid); err == nil {
		uid = NewUID()
		c.set("UID", []vLine{{Name: "UID", Value: uid}})
	}
	_ = o
	return s.storeCard(ctx, u, to, uriFor(uid, ".vcf"), c, Put{IfNoneMatch: true, Origin: "web"})
}

func nowStamp() string { return timeNow().UTC().Format("20060102T150405Z") }
