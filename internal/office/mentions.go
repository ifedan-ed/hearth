package office

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/notifications"
	"hearth/internal/shares"
	"hearth/internal/users"
)

// Mentions in a document's comments. The comment is the engine's own, in
// the document: when someone types @ in it, the engine's page asks
// Hearth's page for people and, when the comment is posted, hands over
// whom it names and the comment's id (UserMentionPostMessage in
// CheckFileInfo). The page passes both on here with the person's own
// session, and nothing it says is believed: who the person is, whether
// they may comment on this file and whether each one named can open it are
// all looked up again.
//
// The engine takes a mention only in the form name@server (it finds them
// in the comment's text again), so everyone is offered under such an
// address, their Hearth one (mentionAddress), which is not their mail
// address: Hearth's people search gives nobody's mail address away.

// The most people one search looks at, and offers of each sort: those who
// can open the file, and others.
const (
	mentionLook  = 40
	mentionOffer = 10
)

// OfficeMentionable is someone the editor offers after an @.
type OfficeMentionable struct {
	Name string `json:"name"`
	// Address stands for them in the comment's text.
	Address string `json:"address"`
	// HasAccess: they can open the file already.
	HasAccess bool `json:"hasAccess"`
}

// Mentions is what the editor says about a posted comment.
type Mentions struct {
	// Addresses are the people named, as the comment's text has them.
	Addresses []string `json:"addresses" minItems:"1" maxItems:"50"`
	// Comment is the engine's id of the comment.
	Comment string `json:"comment" maxLength:"64"`
}

// Mentioned is what came of it.
type Mentioned struct {
	// NoAccess names the people who cannot open the file; they were told
	// nothing.
	NoAccess []string `json:"noAccess"`
	// CanShare: the person may share the file with them.
	CanShare bool `json:"canShare"`
}

// People is the directory as people see it when they share (users.Service).
type People interface {
	SearchPeople(ctx context.Context, query string, limit int32) ([]users.Person, error)
}

// SetMentions gives the Service the people search and the notifications
// that mentions use. Called at start-up only; without it nobody is found
// and nobody is told.
func (s *Service) SetMentions(p People, n *notifications.Service) { s.people, s.notes = p, n }

var (
	errComment = fault.Invalid("office_comment", "Not a comment of a document")
	// commentID is an id as the engine makes them: a GUID in braces, or a
	// document's eight hexadecimal digits.
	commentID = regexp.MustCompile(`^\{?[0-9A-Fa-f-]{1,40}\}?$`)
	// mentionHost is a server's name the engine takes in a mention.
	mentionHost = regexp.MustCompile(`^[A-Za-z0-9._-]+\.[A-Za-z]+$`)
	// mentionWhole is an address the engine takes as it is.
	mentionWhole = regexp.MustCompile(`^[A-Za-z0-9._%+-]+@[A-Za-z0-9._-]+\.[A-Za-z]+$`)
)

// commentable is the file as person sees it, when they may comment on it:
// the engine keeps comments in the file, so that is whoever may change it
// now (as open decides).
func (s *Service) commentable(ctx context.Context, person store.User, fileID int64) (files.User, files.Node, error) {
	u := userOf(person)
	set, err := s.current(ctx)
	if err != nil {
		return u, files.Node{}, err
	}
	if err := set.ready(); err != nil {
		return u, files.Node{}, err
	}
	if ok, err := s.mayUse(ctx, set, person.ID); err != nil {
		return u, files.Node{}, err
	} else if !ok {
		return u, files.Node{}, ErrNotAllowed
	}
	nodes, err := s.files.ByIDs(ctx, u, []int64{fileID})
	if err != nil {
		return u, files.Node{}, err
	}
	if len(nodes) == 0 || nodes[0].IsDir {
		return u, files.Node{}, files.ErrNotFound
	}
	return u, nodes[0], s.files.Changeable(ctx, u, nodes[0])
}

// opens is the file as someone else sees it, false when they cannot open
// it. A library's readers open its approved version.
func (s *Service) opens(ctx context.Context, person store.User, fileID int64) (files.Node, bool, error) {
	if person.DisabledAt != nil {
		return files.Node{}, false, nil
	}
	u := userOf(person)
	nodes, err := s.files.ByIDs(ctx, u, []int64{fileID})
	if err != nil {
		return files.Node{}, false, err
	}
	if len(nodes) > 0 {
		return nodes[0], nodes[0].Perm.Has(files.PermRead), nil
	}
	n, err := s.approvedNode(ctx, u, fileID)
	return n, err == nil, nil
}

// MentionPeople are the people to offer for what is typed after the @:
// first those who can open the file, then, for a member, whom Hearth's
// people search finds beside them. A guest searches for nobody, as
// everywhere, and is offered those who can open the file.
func (s *Service) MentionPeople(ctx context.Context, person store.User, fileID int64, query string) ([]OfficeMentionable, error) {
	u, n, err := s.commentable(ctx, person, fileID)
	if err != nil {
		return nil, err
	}
	query = strings.TrimSpace(query)
	ids, err := s.withAccess(ctx, u, n, query)
	if err != nil {
		return nil, err
	}
	if s.people != nil {
		found, err := s.people.SearchPeople(ctx, query, mentionLook)
		if err != nil {
			return nil, err
		}
		for _, p := range found {
			ids = append(ids, p.ID)
		}
	}
	with, others := []OfficeMentionable{}, []OfficeMentionable{}
	seen := map[int64]bool{person.ID: true}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		if len(seen) > mentionLook || len(with) == mentionOffer {
			break
		}
		seen[id] = true
		p, err := s.q.GetUser(ctx, id)
		if db.NotFound(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		_, ok, err := s.opens(ctx, p, fileID)
		if err != nil {
			return nil, err
		}
		m := OfficeMentionable{Name: nameOf(p), Address: s.mentionAddress(p.Username), HasAccess: ok}
		switch {
		case ok:
			with = append(with, m)
		case person.Kind != users.KindGuest && len(others) < mentionOffer:
			others = append(others, m)
		}
	}
	return append(with, others...), nil
}

// withAccess are the people the file's Sharing section names to this
// person, one by one or through a group or team, whose names have query.
// Who is in it only for everyone's sake is left to the people search.
func (s *Service) withAccess(ctx context.Context, u files.User, n files.Node, query string) ([]int64, error) {
	list, err := s.shares.AccessList(ctx, u, n.Path)
	if err != nil {
		return nil, err
	}
	query = strings.ToLower(query)
	var out []int64
	add := func(id int64, username, name string) {
		if strings.Contains(strings.ToLower(username+"\n"+name), query) {
			out = append(out, id)
		}
	}
	for _, a := range list {
		switch a.Kind {
		case "owner", shares.TypeUser:
			add(a.ID, a.Sub, a.Name)
		case shares.TypeGroup:
			members, err := s.q.ListGroupMembers(ctx, a.ID)
			if err != nil {
				return nil, err
			}
			for _, m := range members {
				add(m.ID, m.Username, m.DisplayName)
			}
		case shares.TypeTeam, "team_admins":
			members, err := s.q.ListTeamMembers(ctx, a.ID)
			if err != nil {
				return nil, err
			}
			for _, m := range members {
				add(m.ID, m.Username, m.DisplayName)
			}
		}
	}
	return out, nil
}

// Mention tells the people a comment names, each once: a notification
// that opens the document at the comment. Someone who cannot open the
// file is told nothing and named in the answer, for the person to share
// it or not. An address nobody has is passed over.
func (s *Service) Mention(ctx context.Context, person store.User, fileID int64, in Mentions) (Mentioned, error) {
	out := Mentioned{NoAccess: []string{}}
	if !commentID.MatchString(in.Comment) {
		return out, errComment
	}
	_, n, err := s.commentable(ctx, person, fileID)
	if err != nil {
		return out, err
	}
	guest := person.Kind == users.KindGuest
	out.CanShare = !guest && n.Perm.Has(files.PermShare)
	link := "/office/" + itoa(fileID) + "?comment=" + url.QueryEscape(in.Comment)
	seen := map[int64]bool{person.ID: true}
	for _, address := range in.Addresses {
		p, ok, err := s.addressed(ctx, address)
		if err != nil {
			return out, err
		}
		if !ok || seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		theirs, ok, err := s.opens(ctx, p, fileID)
		if err != nil {
			return out, err
		}
		if !ok {
			name := nameOf(p)
			if guest {
				// A guest learns nobody's name from an address.
				name = address
			}
			out.NoAccess = append(out.NoAccess, name)
			continue
		}
		if s.notes == nil {
			continue
		}
		// The file's name as they have it.
		tell, err := s.notes.Notify(ctx, nil, p.ID, notifications.KindMention, nameOf(person)+" mentioned you in "+theirs.Name, link)
		if err != nil {
			return out, err
		}
		tell()
	}
	return out, nil
}

// mentionAddress is how a comment names someone: their user name at this
// server, what the engine would not take in it written as %40. A user name
// that is an address elsewhere stays as it is.
func (s *Service) mentionAddress(username string) string {
	if _, host, _ := strings.Cut(username, "@"); mentionWhole.MatchString(username) && !strings.EqualFold(host, s.mentionHost()) {
		return username
	}
	var b strings.Builder
	for _, c := range []byte(username) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("._-", c) >= 0 {
			b.WriteByte(c)
		} else {
			b.WriteString("%" + strings.ToUpper(strconv.FormatInt(int64(c)+0x100, 16)[1:]))
		}
	}
	return b.String() + "@" + s.mentionHost()
}

// mentionHost is this server's name in such an address; one with no name
// of its own (an address of numbers, localhost) has a stand-in.
func (s *Service) mentionHost() string {
	if u, err := url.Parse(s.origin); err == nil && mentionHost.MatchString(u.Hostname()) {
		return u.Hostname()
	}
	return "hearth.local"
}

// addressed is who an address in a comment stands for: a Hearth address
// (mentionAddress), or a mail address typed by hand, which finds its owner
// in the people search too.
func (s *Service) addressed(ctx context.Context, address string) (store.User, bool, error) {
	var p store.User
	var err error
	if user, host, _ := strings.Cut(address, "@"); strings.EqualFold(host, s.mentionHost()) {
		if user, err = url.PathUnescape(user); err != nil {
			return p, false, nil
		}
		p, err = s.q.GetUserByUsername(ctx, user)
	} else {
		p, err = s.q.FindUserByLogin(ctx, address)
	}
	if db.NotFound(err) || err == nil && (p.Kind != users.KindUser && p.Kind != users.KindGuest || p.DisabledAt != nil) {
		return store.User{}, false, nil
	}
	return p, err == nil, err
}

// userOf is a person as Files knows them.
func userOf(p store.User) files.User {
	return files.User{ID: p.ID, Username: p.Username, Guest: p.Kind == users.KindGuest}
}

func nameOf(p store.User) string {
	if p.DisplayName != "" {
		return p.DisplayName
	}
	return p.Username
}

// OfficePlace is a spot in a document to open it at: a comment, a bookmark, or a
// spreadsheet's range or name.
type OfficePlace struct {
	Type string `json:"type" enum:"comment,bookmark,internallink"`
	Data string `json:"data" minLength:"1" maxLength:"300"`
}

// actionLink is the place as the engine's page takes it in its address
// (actionlink).
func (p OfficePlace) actionLink() string {
	b, _ := json.Marshal(map[string]any{"action": p})
	return string(b)
}
