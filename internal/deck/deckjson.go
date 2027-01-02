package deck

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// Deck's JSON export format, as `occ deck:export` writes it (Deck 1.19;
// testdata/deck-export-1.19.json is one, made for the tests). Hearth
// reads it to bring boards in and writes it for "Export board", so a
// board can move to any app that reads the format. PHP writes its arrays with
// non-sequential keys as objects, so boards and stacks arrive as objects
// keyed by id; older exports wrote lists, and both are read.

// formatVersion is the Deck release whose export format Hearth writes.
const formatVersion = "1.19.2"

// Participant types in Deck's format.
const (
	participantUser  = 0
	participantGroup = 1
	participantTeam  = 7 // a circle in the format: a Hearth team
)

// jList is a list in Deck's format: a JSON list, or an object whose
// values are the items (in key order; callers sort by their own order).
type jList[T any] []T

func (l *jList[T]) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	switch {
	case bytes.HasPrefix(b, []byte("null")):
		*l = nil
		return nil
	case bytes.HasPrefix(b, []byte("[")):
		var xs []T
		err := json.Unmarshal(b, &xs)
		*l = xs
		return err
	}
	var m map[string]T
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, ea := strconv.Atoi(keys[i])
		b, eb := strconv.Atoi(keys[j])
		if ea == nil && eb == nil {
			return a < b
		}
		return keys[i] < keys[j]
	})
	out := make([]T, 0, len(m))
	for _, k := range keys {
		out = append(out, m[k])
	}
	*l = out
	return nil
}

// DeckFile is a whole export.
type DeckFile struct {
	Version string        `json:"version"`
	Boards  jList[JBoard] `json:"boards"`
}

// JUser is a person (or group, or circle) in Deck's format. Some exports
// write the owner as a bare user id; that is read too.
type JUser struct {
	PrimaryKey  string `json:"primaryKey"`
	UID         string `json:"uid"`
	DisplayName string `json:"displayname"`
	Type        int    `json:"type"`
}

func (u *JUser) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*u = JUser{PrimaryKey: s, UID: s, DisplayName: s}
		return nil
	}
	type plain JUser
	return json.Unmarshal(b, (*plain)(u))
}

// JBoard is a board.
type JBoard struct {
	ID        int64         `json:"id"`
	Title     string        `json:"title"`
	Owner     JUser         `json:"owner"`
	Color     string        `json:"color"`
	Archived  bool          `json:"archived"`
	Labels    []JLabel      `json:"labels"`
	ACL       []JACL        `json:"acl"`
	Stacks    jList[JStack] `json:"stacks"`
	DeletedAt int64         `json:"deletedAt"`
}

// JLabel is a label.
type JLabel struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	Color   string `json:"color"`
	BoardID int64  `json:"boardId,omitempty"`
}

// JACL is a sharing entry.
type JACL struct {
	Participant      JUser `json:"participant"`
	Type             int   `json:"type"`
	PermissionEdit   bool  `json:"permissionEdit"`
	PermissionShare  bool  `json:"permissionShare"`
	PermissionManage bool  `json:"permissionManage"`
}

// JStack is a stack.
type JStack struct {
	ID        int64   `json:"id"`
	Title     string  `json:"title"`
	BoardID   int64   `json:"boardId"`
	Order     int     `json:"order"`
	DeletedAt int64   `json:"deletedAt"`
	Cards     []JCard `json:"cards"`
}

// JCard is a card.
type JCard struct {
	ID            int64      `json:"id"`
	Title         string     `json:"title"`
	Description   string     `json:"description"`
	StackID       int64      `json:"stackId"`
	Type          string     `json:"type"`
	CreatedAt     int64      `json:"createdAt"`
	LastModified  int64      `json:"lastModified"`
	Labels        []JLabel   `json:"labels"`
	AssignedUsers []JAssign  `json:"assignedUsers"`
	Owner         JUser      `json:"owner"`
	Order         int        `json:"order"`
	Archived      bool       `json:"archived"`
	Done          *string    `json:"done"`
	Duedate       *string    `json:"duedate"`
	DeletedAt     int64      `json:"deletedAt"`
	CommentsCount int        `json:"commentsCount"`
	Comments      []JComment `json:"comments"`
	BoardID       int64      `json:"boardId,omitempty"`
	// Attachments are files in Files ("file"; Deck's older "deck_file"
	// too), found again on import by their path or id in the importer's
	// own Files.
	Attachments     []JAttachment `json:"attachments"`
	AttachmentCount int           `json:"attachmentCount"`
	// Startdate and Cover are Hearth's own (Deck readers pass over them):
	// the start date, and the attachment (by its id in this file) shown as
	// the card's cover.
	Startdate *string `json:"startdate,omitempty"`
	Cover     int64   `json:"cover,omitempty"`
}

// JAttachment is a file on a card.
type JAttachment struct {
	ID           int64     `json:"id"`
	CardID       int64     `json:"cardId"`
	Type         string    `json:"type"`
	Data         string    `json:"data"`
	CreatedBy    string    `json:"createdBy"`
	CreatedAt    int64     `json:"createdAt"`
	LastModified int64     `json:"lastModified"`
	DeletedAt    int64     `json:"deletedAt"`
	ExtendedData JFileInfo `json:"extendedData"`
}

// JFileInfo is where an attachment's file is: its path in the Files of
// whoever exported the board, and its id there.
type JFileInfo struct {
	Path     string `json:"path,omitempty"`
	FileID   int64  `json:"fileid,omitempty"`
	Filesize int64  `json:"filesize,omitempty"`
	Mimetype string `json:"mimetype,omitempty"`
}

// JAssign is an assignee.
type JAssign struct {
	Participant JUser `json:"participant"`
	Type        int   `json:"type"`
}

// JComment is a comment.
type JComment struct {
	Message          string `json:"message"`
	ActorID          string `json:"actorId"`
	ActorDisplayName string `json:"actorDisplayName"`
	CreationDateTime string `json:"creationDateTime"`
}

// Export writes a board in Deck's format: its labels, sharing, live
// stacks and cards (archived ones too, as Deck exports them) with their
// labels, assignees, comments and attachments. People are named by user
// name, groups and teams by name, as Deck's importer matches them. An
// attachment is written with the file's path and id in the exporter's
// own Files, and only when the exporter can open it there: a board
// grant alone tells nothing about anyone else's Files.
func (s *Service) Export(ctx context.Context, a Actor, g Grant) (JBoard, error) {
	b, err := s.q.DeckBoard(ctx, g.Board)
	if err != nil {
		return JBoard{}, err
	}
	names, err := s.namer(ctx, g.Board)
	if err != nil {
		return JBoard{}, err
	}
	out := JBoard{ID: b.ID, Title: b.Title, Owner: names.user(b.OwnerID), Color: b.Color, Archived: b.Archived, Labels: []JLabel{}, ACL: []JACL{}}
	labels, err := s.labels(ctx, g.Board)
	if err != nil {
		return JBoard{}, err
	}
	byID := map[int64]JLabel{}
	for _, l := range labels {
		jl := JLabel{ID: l.ID, Title: l.Title, Color: strings.ToUpper(l.Color), BoardID: l.BoardID}
		byID[l.ID] = jl
		out.Labels = append(out.Labels, jl)
	}
	acl, err := s.acl(ctx, g.Board)
	if err != nil {
		return JBoard{}, err
	}
	for _, e := range acl {
		p := names.subject(e.Subject)
		out.ACL = append(out.ACL, JACL{Participant: p, Type: p.Type, PermissionEdit: e.Edit, PermissionShare: e.Share, PermissionManage: e.Manage})
	}
	stacks, err := s.q.DeckStacks(ctx, store.DeckStacksParams{BoardID: g.Board, Deleted: false})
	if err != nil {
		return JBoard{}, err
	}
	var cards []Card
	for _, arch := range []bool{false, true} {
		rows, err := s.q.DeckCards(ctx, store.DeckCardsParams{BoardID: g.Board, Archived: arch})
		if err != nil {
			return JBoard{}, err
		}
		cs, err := s.cardsOf(ctx, s.q, rows)
		if err != nil {
			return JBoard{}, err
		}
		cards = append(cards, cs...)
	}
	sort.SliceStable(cards, func(i, j int) bool { return cards[i].Position < cards[j].Position })
	atts, err := s.exportFiles(ctx, a, g.Board, names)
	if err != nil {
		return JBoard{}, err
	}
	for i, st := range stacks {
		js := JStack{ID: st.ID, Title: st.Title, BoardID: g.Board, Order: i, Cards: []JCard{}}
		for _, c := range cards {
			if c.StackID != st.ID {
				continue
			}
			jc := JCard{ID: c.ID, Title: c.Title, Description: c.Description, StackID: st.ID, Type: "plain", CreatedAt: c.CreatedAt.Unix(),
				LastModified: c.UpdatedAt.Unix(), Labels: []JLabel{}, AssignedUsers: []JAssign{}, Owner: names.user(c.OwnerID),
				Order: len(js.Cards), Archived: c.Archived, Done: deckTime(c.DoneAt), Duedate: deckTime(c.DueAt), BoardID: g.Board, Comments: []JComment{},
				Startdate: deckTime(c.StartAt), Attachments: []JAttachment{}}
			for _, at := range atts[c.ID] {
				jc.Attachments = append(jc.Attachments, at)
				if at.ID == c.Cover {
					jc.Cover = c.Cover
				}
			}
			jc.AttachmentCount = len(jc.Attachments)
			for _, l := range c.Labels {
				jc.Labels = append(jc.Labels, byID[l])
			}
			for _, sub := range c.Assignees {
				p := names.subject(sub)
				jc.AssignedUsers = append(jc.AssignedUsers, JAssign{Participant: p, Type: p.Type})
			}
			comments, err := s.Comments(ctx, g, c.ID)
			if err != nil {
				return JBoard{}, err
			}
			for _, m := range comments {
				u := names.user(m.Author.ID)
				jc.Comments = append(jc.Comments, JComment{Message: m.Body, ActorID: u.UID, ActorDisplayName: u.DisplayName, CreationDateTime: m.CreatedAt.UTC().Format(time.RFC3339)})
			}
			jc.CommentsCount = len(jc.Comments)
			js.Cards = append(js.Cards, jc)
		}
		out.Stacks = append(out.Stacks, js)
	}
	return out, nil
}

// exportFiles are a board's attachments as Deck's format writes them,
// by card: those whose file the exporter can open in their own Files
// (one lookup for the whole board).
func (s *Service) exportFiles(ctx context.Context, a Actor, boardID int64, names namer) (map[int64][]JAttachment, error) {
	rows, err := s.q.DeckBoardAttachments(ctx, boardID)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.FileID
	}
	nodes, err := s.files.ByIDs(ctx, a.files(), ids)
	if err != nil {
		return nil, err
	}
	mine := make(map[int64]files.Node, len(nodes))
	for _, n := range nodes {
		if !n.IsDir && n.Perm.Has(files.PermRead) {
			mine[n.ID] = n
		}
	}
	out := map[int64][]JAttachment{}
	for _, r := range rows {
		n, ok := mine[r.FileID]
		if !ok {
			continue
		}
		out[r.CardID] = append(out[r.CardID], JAttachment{ID: r.ID, CardID: r.CardID, Type: "file", Data: n.Name, CreatedBy: names.user(r.AddedBy).UID,
			CreatedAt: r.CreatedAt.Unix(), LastModified: r.CreatedAt.Unix(), ExtendedData: JFileInfo{Path: n.Path, FileID: n.ID, Filesize: n.Size, Mimetype: n.Mime}})
	}
	return out, nil
}

// ExportFile is one board as a whole export file.
func (s *Service) ExportFile(ctx context.Context, a Actor, g Grant) ([]byte, string, error) {
	b, err := s.Export(ctx, a, g)
	if err != nil {
		return nil, "", err
	}
	raw, err := json.MarshalIndent(struct {
		Version string            `json:"version"`
		Boards  map[string]JBoard `json:"boards"`
	}{formatVersion, map[string]JBoard{strconv.FormatInt(b.ID, 10): b}}, "", "  ")
	return raw, b.Title, err
}

// deckTime writes a time as Deck does ("2026-12-01T10:00:00+00:00").
func deckTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format("2006-01-02T15:04:05-07:00")
	return &s
}

// namer names the people, groups and teams of one board in Deck's form.
type namer struct {
	users map[int64]JUser
	other map[[2]string]JUser
}

func (n namer) user(id int64) JUser {
	if u, ok := n.users[id]; ok {
		return u
	}
	return JUser{}
}

func (n namer) subject(s Subject) JUser {
	if s.Kind == "user" {
		return n.user(s.ID)
	}
	return n.other[[2]string{s.Kind, strconv.FormatInt(s.ID, 10)}]
}

// namer reads the names a board's export needs: its members and comment
// authors as people, the groups and teams it is shared with or assigned
// to.
func (s *Service) namer(ctx context.Context, boardID int64) (namer, error) {
	n := namer{users: map[int64]JUser{}, other: map[[2]string]JUser{}}
	ids, err := s.q.DeckBoardMembers(ctx, boardID)
	if err != nil {
		return n, err
	}
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT author_id FROM deck_comments m JOIN deck_cards c ON c.id = m.card_id
		WHERE c.board_id = $1 AND author_id IS NOT NULL
		UNION SELECT DISTINCT owner_id FROM deck_cards WHERE board_id = $1 AND owner_id IS NOT NULL`, boardID)
	if err != nil {
		return n, err
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return n, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return n, err
	}
	users, err := s.q.DeckUsersByID(ctx, ids)
	if err != nil {
		return n, err
	}
	for _, u := range users {
		n.users[u.ID] = JUser{PrimaryKey: u.Username, UID: u.Username, DisplayName: u.Name, Type: participantUser}
	}
	var groups, teams []int64
	subs, err := s.pool.Query(ctx, `SELECT kind, subject_id FROM deck_acl WHERE board_id = $1 AND kind <> 'user'
		UNION SELECT a.kind, a.subject_id FROM deck_assignees a JOIN deck_cards c ON c.id = a.card_id WHERE c.board_id = $1 AND a.kind <> 'user'`, boardID)
	if err != nil {
		return n, err
	}
	for subs.Next() {
		var kind string
		var id int64
		if err := subs.Scan(&kind, &id); err != nil {
			subs.Close()
			return n, err
		}
		if kind == "group" {
			groups = append(groups, id)
		} else {
			teams = append(teams, id)
		}
	}
	subs.Close()
	if err := subs.Err(); err != nil {
		return n, err
	}
	named, err := s.q.DeckGroupTeamNames(ctx, store.DeckGroupTeamNamesParams{GroupIds: groups, TeamIds: teams})
	if err != nil {
		return n, err
	}
	for _, r := range named {
		t := participantGroup
		if r.Kind == "team" {
			t = participantTeam
		}
		n.other[[2]string{r.Kind, strconv.FormatInt(r.ID, 10)}] = JUser{PrimaryKey: r.Name, UID: r.Name, DisplayName: r.Name, Type: t}
	}
	return n, nil
}

// Imported is what an import made, and the participants it could not
// match on this server (left out).
type Imported struct {
	Boards    []Board  `json:"boards"`
	Unmatched []string `json:"unmatched"`
	// MissingFiles are attachments whose file is not in the importer's
	// Files (by its path or id there), left off their cards.
	MissingFiles []string `json:"missingFiles"`
}

var errBadFile = fault.Invalid("bad_file", "This is not a Deck export")

// Import reads a Deck export and makes each board in it for the person
// importing, who owns them. Participants are matched to people (by user
// name), groups and teams (by name) on this server; a board's original
// owner, when someone else here, keeps it with every right. Unmatched
// participants are left out and named in the answer. Deleted boards,
// stacks and cards are not brought over. The file is the importer's word
// only: what others made or said in it is not put in their name here, and
// a team the importer is not in is not shared with. Attachments come back when
// their file is in the importer's Files (importFiles); the rest are
// named in the answer.
func (s *Service) Import(ctx context.Context, a Actor, raw []byte) (Imported, error) {
	var f DeckFile
	if err := json.Unmarshal(raw, &f); err != nil || f.Version == "" {
		return Imported{}, errBadFile
	}
	out := Imported{Boards: []Board{}, Unmatched: []string{}, MissingFiles: []string{}}
	missing := map[string]bool{}
	for _, jb := range f.Boards {
		if jb.DeletedAt > 0 {
			continue
		}
		m, err := s.matcher(ctx, jb)
		if err != nil {
			return out, err
		}
		for name, id := range m.teams {
			// As when sharing (Share).
			member, err := s.q.IsTeamMember(ctx, store.IsTeamMemberParams{TeamID: id, UserID: a.ID})
			if err != nil {
				return out, err
			}
			if !member {
				delete(m.teams, name)
			}
		}
		found, lost, err := s.importFiles(ctx, a, jb)
		if err != nil {
			return out, err
		}
		out.MissingFiles = append(out.MissingFiles, lost...)
		id, err := s.importWith(ctx, a, jb, m, found, false)
		if err != nil {
			return out, err
		}
		for k := range m.missing {
			missing[k] = true
		}
		b, err := s.board(ctx, a, id)
		if err != nil {
			return out, err
		}
		out.Boards = append(out.Boards, b)
	}
	for k := range missing {
		out.Unmatched = append(out.Unmatched, k)
	}
	sort.Strings(out.Unmatched)
	return out, nil
}

// importBoard makes one board from Deck's form (Duplicate's path, whose
// participants are this server's own).
func (s *Service) importBoard(ctx context.Context, a Actor, jb JBoard, copyOf bool) (int64, error) {
	m, err := s.matcher(ctx, jb)
	if err != nil {
		return 0, err
	}
	found, _, err := s.importFiles(ctx, a, jb)
	if err != nil {
		return 0, err
	}
	return s.importWith(ctx, a, jb, m, found, copyOf)
}

// fileKey names one attachment of an export: its card's id and its own,
// as the file has them.
type fileKey struct{ card, attachment int64 }

// importFiles finds the files of a board's attachments in the importer's
// own Files: by the id the export gives when that file has the same name
// (an export from this server), else by its path (Files moved over from
// another server keep their paths). Attachments are re-made as the
// importer's, so nobody else's Files are reached. lost names the rest.
func (s *Service) importFiles(ctx context.Context, a Actor, jb JBoard) (map[fileKey]files.Node, []string, error) {
	type want struct {
		key fileKey
		at  JAttachment
	}
	var wants []want
	var ids []int64
	for _, st := range jb.Stacks {
		if st.DeletedAt > 0 {
			continue
		}
		for _, c := range st.Cards {
			if c.DeletedAt > 0 {
				continue
			}
			for _, at := range c.Attachments {
				if at.DeletedAt > 0 || (at.Type != "file" && at.Type != "deck_file") {
					continue
				}
				wants = append(wants, want{fileKey{c.ID, at.ID}, at})
				if at.ExtendedData.FileID > 0 {
					ids = append(ids, at.ExtendedData.FileID)
				}
			}
		}
	}
	found := map[fileKey]files.Node{}
	if len(wants) == 0 {
		return found, nil, nil
	}
	u := a.files()
	byID := map[int64]files.Node{}
	if len(ids) > 0 {
		nodes, err := s.files.ByIDs(ctx, u, ids)
		if err != nil {
			return nil, nil, err
		}
		for _, n := range nodes {
			byID[n.ID] = n
		}
	}
	usable := func(n files.Node) bool { return !n.IsDir && n.Perm.Has(files.PermRead) }
	var lost []string
	for _, w := range wants {
		name := w.at.Data
		if n, ok := byID[w.at.ExtendedData.FileID]; ok && usable(n) && (name == "" || n.Name == path.Base(name)) {
			found[w.key] = n
			continue
		}
		p := w.at.ExtendedData.Path
		if p == "" && strings.HasPrefix(name, "/") {
			p = name
		}
		if p != "" {
			n, err := s.files.Stat(ctx, u, path.Clean("/"+p))
			if err == nil && usable(n) {
				found[w.key] = n
				continue
			}
			if err != nil && !errors.Is(err, files.ErrNotFound) && !errors.Is(err, files.ErrForbidden) {
				return nil, nil, err
			}
		}
		if name == "" {
			name = path.Base(p)
		}
		lost = append(lost, path.Base(name))
	}
	return found, lost, nil
}

// matcher maps a board's participants to this server's people, groups
// and teams.
type matcher struct {
	users, groups, teams map[string]int64
	names                map[int64]string
	missing              map[string]bool
}

func (m matcher) subject(p JUser) (Subject, bool) {
	key := strings.ToLower(p.UID)
	switch p.Type {
	case participantUser:
		id, ok := m.users[key]
		return Subject{Kind: "user", ID: id}, ok
	case participantGroup:
		id, ok := m.groups[key]
		return Subject{Kind: "group", ID: id}, ok
	case participantTeam:
		id, ok := m.teams[key]
		return Subject{Kind: "team", ID: id}, ok
	}
	return Subject{}, false
}

func (m matcher) miss(p JUser) {
	n := p.DisplayName
	if n == "" {
		n = p.UID
	}
	if n != "" {
		m.missing[n] = true
	}
}

func (s *Service) matcher(ctx context.Context, jb JBoard) (matcher, error) {
	m := matcher{users: map[string]int64{}, groups: map[string]int64{}, teams: map[string]int64{}, names: map[int64]string{}, missing: map[string]bool{}}
	var users, groups, teams []string
	add := func(p JUser) {
		k := strings.ToLower(p.UID)
		switch p.Type {
		case participantUser:
			users = append(users, k)
		case participantGroup:
			groups = append(groups, k)
		case participantTeam:
			teams = append(teams, k)
		}
	}
	add(jb.Owner)
	for _, e := range jb.ACL {
		add(e.Participant)
	}
	for _, st := range jb.Stacks {
		for _, c := range st.Cards {
			for _, u := range c.AssignedUsers {
				add(u.Participant)
			}
			for _, cm := range c.Comments {
				users = append(users, strings.ToLower(cm.ActorID))
			}
		}
	}
	ur, err := s.q.DeckUsersByName(ctx, users)
	if err != nil {
		return m, err
	}
	for _, r := range ur {
		m.users[strings.ToLower(r.Username)] = r.ID
		m.names[r.ID] = r.Name
	}
	gr, err := s.q.DeckGroupsByName(ctx, groups)
	if err != nil {
		return m, err
	}
	for _, r := range gr {
		m.groups[strings.ToLower(r.Name)] = r.ID
	}
	tr, err := s.q.DeckTeamsByName(ctx, teams)
	if err != nil {
		return m, err
	}
	// A team's name is not unique: only a name that one team has is
	// matched.
	count := map[string]int{}
	for _, r := range tr {
		count[strings.ToLower(r.Name)]++
	}
	for _, r := range tr {
		if count[strings.ToLower(r.Name)] == 1 {
			m.teams[strings.ToLower(r.Name)] = r.ID
		}
	}
	return m, nil
}

// parseDeckTime reads Deck's times ("2026-12-01T10:00:00+00:00").
func parseDeckTime(s *string) *time.Time {
	if s == nil || *s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, *s)
	if err != nil {
		return nil
	}
	t = t.UTC()
	return &t
}

// importWith makes one board in one transaction, with the attachments
// whose files importFiles found.
func (s *Service) importWith(ctx context.Context, a Actor, jb JBoard, m matcher, found map[fileKey]files.Node, copyOf bool) (int64, error) {
	t, err := title(jb.Title, 100)
	if err != nil {
		t = "Imported board"
	}
	c, err := color(jb.Color)
	if err != nil {
		c = "0082c9"
	}
	var boardID int64
	err = s.tx(ctx, func(q *store.Queries) error {
		var err error
		if boardID, err = q.CreateDeckBoard(ctx, store.CreateDeckBoardParams{OwnerID: a.ID, Title: t, Color: c}); err != nil {
			return err
		}
		if jb.Archived {
			if err := q.UpdateDeckBoard(ctx, store.UpdateDeckBoardParams{ID: boardID, Title: t, Color: c, Archived: true}); err != nil {
				return err
			}
		}
		// Sharing: the entries that match; the original owner keeps it.
		if !copyOf {
			if owner, ok := m.subject(jb.Owner); !ok {
				m.miss(jb.Owner)
			} else if owner.ID != a.ID {
				if _, err := q.AddDeckACL(ctx, store.AddDeckACLParams{BoardID: boardID, Kind: "user", SubjectID: owner.ID, CanEdit: true, CanShare: true, CanManage: true}); err != nil {
					return err
				}
			}
			for _, e := range jb.ACL {
				sub, ok := m.subject(e.Participant)
				if !ok {
					m.miss(e.Participant)
					continue
				}
				if sub.Kind == "user" && sub.ID == a.ID {
					continue
				}
				if _, err := q.AddDeckACL(ctx, store.AddDeckACLParams{BoardID: boardID, Kind: sub.Kind, SubjectID: sub.ID,
					CanEdit: e.PermissionEdit, CanShare: e.PermissionShare, CanManage: e.PermissionManage}); err != nil {
					return err
				}
			}
		}
		labels := map[int64]int64{}
		labelByTitle := map[string]int64{}
		for _, l := range jb.Labels {
			lt, err := title(l.Title, 100)
			if err != nil {
				continue
			}
			lc, err := color(l.Color)
			if err != nil {
				lc = "999999"
			}
			r, err := q.CreateDeckLabel(ctx, store.CreateDeckLabelParams{BoardID: boardID, Title: lt, Color: lc})
			if err != nil {
				return err
			}
			labels[l.ID] = r.ID
			labelByTitle[strings.ToLower(lt)] = r.ID
		}
		stacks := append([]JStack(nil), jb.Stacks...)
		sort.SliceStable(stacks, func(i, j int) bool { return stacks[i].Order < stacks[j].Order })
		pos := 0.0
		for _, js := range stacks {
			if js.DeletedAt > 0 {
				continue
			}
			st, err := title(js.Title, 100)
			if err != nil {
				st = "Stack"
			}
			pos += step
			stack, err := q.CreateDeckStack(ctx, store.CreateDeckStackParams{BoardID: boardID, Title: st, Position: pos})
			if err != nil {
				return err
			}
			cards := append([]JCard(nil), js.Cards...)
			sort.SliceStable(cards, func(i, j int) bool { return cards[i].Order < cards[j].Order })
			cpos := 0.0
			for _, jc := range cards {
				if jc.DeletedAt > 0 {
					continue
				}
				if err := s.importCard(ctx, q, a, boardID, stack.ID, &cpos, jc, labels, labelByTitle, m, found, copyOf); err != nil {
					return err
				}
			}
		}
		action := "board_imported"
		if copyOf {
			action = "board_duplicated"
		}
		return s.record(ctx, q, boardID, 0, a, action, map[string]any{"title": jb.Title})
	})
	if err != nil {
		return 0, err
	}
	// Reminders for the imported cards' due dates.
	rows, err := s.q.DeckCards(ctx, store.DeckCardsParams{BoardID: boardID, Archived: false})
	if err == nil {
		cards, _ := s.cardsOf(ctx, s.q, rows)
		for _, c := range cards {
			s.scheduleDue(ctx, c)
		}
	}
	s.publish(ctx, Change{Board: boardID, By: a.ID, Summary: true})
	return boardID, nil
}

// importCard makes one card with its labels, assignees, comments,
// attachments and cover. Only a copy of a board here keeps who made it.
func (s *Service) importCard(ctx context.Context, q *store.Queries, a Actor, boardID, stackID int64, pos *float64, jc JCard,
	labels map[int64]int64, labelByTitle map[string]int64, m matcher, found map[fileKey]files.Node, copyOf bool) error {
	ct, err := title(jc.Title, 255)
	if err != nil {
		ct = "Card"
	}
	*pos += step
	created := s.now()
	if jc.CreatedAt > 0 {
		created = time.Unix(jc.CreatedAt, 0).UTC()
	}
	desc := jc.Description
	if r := []rune(desc); len(r) > 100000 {
		desc = string(r[:100000])
	}
	p := store.CreateDeckCardParams{BoardID: boardID, StackID: stackID, Title: ct, Description: desc, Position: *pos,
		DueAt: parseDeckTime(jc.Duedate), DoneAt: parseDeckTime(jc.Done), Archived: jc.Archived, CreatedAt: created, StartAt: parseDeckTime(jc.Startdate)}
	if !startFits(p.StartAt, p.DueAt) {
		p.StartAt = nil
	}
	p.OwnerID = &a.ID
	if owner, ok := m.subject(jc.Owner); copyOf && ok && owner.Kind == "user" {
		p.OwnerID = &owner.ID
	}
	id, err := q.CreateDeckCard(ctx, p)
	if err != nil {
		return err
	}
	var ids []int64
	for _, l := range jc.Labels {
		if to, ok := labels[l.ID]; ok {
			ids = append(ids, to)
		} else if to, ok := labelByTitle[strings.ToLower(l.Title)]; ok {
			ids = append(ids, to)
		}
	}
	if len(ids) > 0 {
		if err := q.AddDeckCardLabels(ctx, store.AddDeckCardLabelsParams{CardID: id, LabelIds: ids, BoardID: boardID}); err != nil {
			return err
		}
	}
	for _, u := range jc.AssignedUsers {
		sub, ok := m.subject(u.Participant)
		if !ok {
			m.miss(u.Participant)
			continue
		}
		if err := q.AddDeckAssignee(ctx, store.AddDeckAssigneeParams{CardID: id, Kind: sub.Kind, SubjectID: sub.ID}); err != nil {
			return err
		}
	}
	for _, cm := range jc.Comments {
		body := strings.TrimSpace(cm.Message)
		if body == "" {
			continue
		}
		cp := store.CreateDeckCommentParams{CardID: id, Body: clip(body, 9900), CreatedAt: s.now()}
		if t := parseDeckTime(&cm.CreationDateTime); t != nil {
			cp.CreatedAt = *t
		}
		uid := m.users[strings.ToLower(cm.ActorID)]
		name := cm.ActorDisplayName
		if name == "" {
			name = m.names[uid]
		}
		if uid == a.ID {
			cp.AuthorID = &a.ID
		} else if name != "" {
			// Somebody else, here or not: their name stays with the words.
			cp.Body = fmt.Sprintf("%s: %s", name, cp.Body)
		}
		if _, err := q.CreateDeckComment(ctx, cp); err != nil {
			return err
		}
	}
	for _, at := range jc.Attachments {
		n, ok := found[fileKey{jc.ID, at.ID}]
		if !ok {
			continue
		}
		aid, err := q.CreateDeckAttachment(ctx, store.CreateDeckAttachmentParams{CardID: id, FileID: n.ID, AddedBy: a.ID, Name: n.Name, Size: n.Size, Mime: n.Mime})
		if err != nil {
			return err
		}
		if jc.Cover != 0 && jc.Cover == at.ID && isPicture(n.Mime) {
			if _, err := q.SetDeckCardCover(ctx, store.SetDeckCardCoverParams{ID: id, CoverID: &aid}); err != nil {
				return err
			}
		}
	}
	return nil
}
