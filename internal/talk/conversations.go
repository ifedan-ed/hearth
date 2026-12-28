package talk

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Conversations (docs/plans/talk.md, section
// 4a): a group may be made with nobody else in it, carry a description and
// a picture, be open to the organisation or a team, and have a link; each
// person has a Note to self. Those who join by themselves get the keys
// from the room's sealed copy (Join, PutCopies) or, when it does not
// cover every generation, from a member's device (a key request).

// MaxDescription bounds a conversation's description, in characters.
const MaxDescription = 2000

// MaxPicture bounds a conversation's picture as kept (after the picture
// engine made it small).
const MaxPicture = 256 << 10

var (
	ErrBadDescription = fault.Invalid("talk_bad_description", "The description is too long (at most 2,000 characters)")
	ErrNotJoinable    = fault.New(404, "talk_not_joinable", "That conversation is not there")
	ErrNotInTeam      = fault.New(403, "talk_not_in_team", "You are not in that team")
	ErrBadCopy        = fault.Invalid("talk_bad_copy", "Those keys do not belong to this conversation")
	ErrNoPicture      = fault.New(404, "talk_no_picture", "No picture")
	ErrBadPicture     = fault.Invalid("talk_bad_picture", "That picture cannot be used")
	ErrNoPictures     = fault.New(503, "talk_no_pictures", "Pictures cannot be set on this server")
)

// Openness is who can find a group and join it by themselves: everyone in
// the organisation (accounts of kind user, never guests), or the members
// of one team; neither is invited people only.
type Openness struct {
	Org  bool  `json:"org,omitempty"`
	Team int64 `json:"team,omitempty"`
}

// checkAbout trims and checks a group's name and description.
func checkAbout(name, description string) (string, string, error) {
	name, description = strings.TrimSpace(name), strings.TrimSpace(description)
	if name == "" || utf8.RuneCountInString(name) > 200 {
		return "", "", ErrBadName
	}
	if utf8.RuneCountInString(description) > MaxDescription {
		return "", "", ErrBadDescription
	}
	return name, description, nil
}

// checkOpen holds an Openness to one choice, and a team to one the person
// is in.
func (s *Service) checkOpen(ctx context.Context, q *store.Queries, uid int64, o Openness) error {
	if o.Org && o.Team != 0 {
		return ErrBadMembers
	}
	if o.Team == 0 {
		return nil
	}
	in, err := q.TalkInTeam(ctx, store.TalkInTeamParams{TeamID: o.Team, UserID: uid})
	if err != nil {
		return err
	}
	if !in {
		return ErrNotInTeam
	}
	return nil
}

func teamArg(o Openness) *int64 {
	if o.Team == 0 {
		return nil
	}
	return &o.Team
}

// createGroup makes a group with the person as owner and the given
// members (none is fine: people are added later). Its keys come with its
// first message, as any room's (rotate is set on a new room).
func (s *Service) createGroup(ctx context.Context, p Person, n NewRoom, members []int64) (int64, error) {
	name, description, err := checkAbout(n.Name, n.Description)
	if err != nil {
		return 0, err
	}
	var id int64
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		if err := s.checkOpen(ctx, q, p.ID, n.Open); err != nil {
			return err
		}
		if id, err = q.TalkCreateGroup(ctx, store.TalkCreateGroupParams{Name: name, Description: description, CreatedBy: &p.ID,
			Members: int32(len(members) + 1), OpenOrg: n.Open.Org, OpenTeam: teamArg(n.Open), Standard: n.standardOf()}); err != nil {
			return err
		}
		if err := q.TalkAddMember(ctx, store.TalkAddMemberParams{RoomID: id, UserID: p.ID, Role: "owner"}); err != nil {
			return err
		}
		for _, m := range members {
			if err := q.TalkAddMember(ctx, store.TalkAddMemberParams{RoomID: id, UserID: m, Role: "member"}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.publish(ctx, append(members, p.ID), event{T: "room", Room: id})
	return id, nil
}

// NoteToSelf gives the person's Note to self, making it on first use: a
// room with them alone in it, sealed like any other.
func (s *Service) NoteToSelf(ctx context.Context, p Person) (int64, error) {
	key := "self:" + strconv.FormatInt(p.ID, 10)
	q := store.New(s.d.Pool)
	if id, err := q.TalkKeyedRoom(ctx, &key); err == nil {
		// Opened again: back in the list if the person had hidden it.
		return id, s.unhide(ctx, p, id)
	} else if !db.NotFound(err) {
		return 0, err
	}
	var id int64
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		var err error
		if id, err = q.TalkCreateSelf(ctx, store.TalkCreateSelfParams{DirectKey: &key, CreatedBy: &p.ID}); err != nil {
			return err
		}
		return q.TalkAddMember(ctx, store.TalkAddMemberParams{RoomID: id, UserID: p.ID, Role: "owner"})
	})
	if db.NotFound(err) {
		// Made in another tab at the same moment: theirs is the room.
		return q.TalkKeyedRoom(ctx, &key)
	}
	if err != nil {
		return 0, err
	}
	s.publish(ctx, []int64{p.ID}, event{T: "room", Room: id})
	return id, nil
}

// SetAbout names and describes a group again: any member with an account
// of the organisation's own, never a guest's (guest: the person's account
// is one). The name, description and picture are what an open
// conversation shows the whole organisation in Browse and what its link
// shows a visitor (docs/plans/talk.md, section 4a), so someone from
// outside, who can neither find such a conversation nor join it by its
// link, does not write them either.
func (s *Service) SetAbout(ctx context.Context, guest bool, room int64, name, description string) error {
	if guest {
		return ErrNotForGuests
	}
	name, description, err := checkAbout(name, description)
	if err != nil {
		return err
	}
	q := store.New(s.d.Pool)
	r, err := q.TalkRoom(ctx, room)
	if err != nil {
		return err
	}
	if r.Kind != "group" {
		return ErrNotAllowed
	}
	if err := q.TalkSetAbout(ctx, store.TalkSetAboutParams{ID: room, Name: name, Description: description}); err != nil {
		return err
	}
	return s.tellMembers(ctx, room)
}

// tellMembers tells a room's members it changed.
func (s *Service) tellMembers(ctx context.Context, room int64) error {
	members, err := store.New(s.d.Pool).TalkMemberIDs(ctx, room)
	if err != nil {
		return err
	}
	s.publish(ctx, members, event{T: "room", Room: room})
	r, err := store.New(s.d.Pool).TalkRoom(ctx, room)
	if err == nil && r.Far && r.Host == "" {
		s.reach(room)
	}
	return err
}

// Renamed follows a username that changed (users.OnRenamed: a guest who
// became a member): it is the person's address for other servers, which
// are told of the groups they share with them.
func (s *Service) Renamed(ctx context.Context, userID int64) {
	rooms, err := store.New(s.d.Pool).TalkFarGroupsOf(ctx, userID)
	for _, room := range rooms {
		err = errors.Join(err, s.tellMembers(ctx, room))
	}
	if err != nil {
		s.d.Log.ErrorContext(ctx, "talk: other servers not told of a new username", "user", userID, "err", err)
	}
}

// Access is who may join a group by themselves: its openness and its
// link. Link is "keep", "new" (a new token, the old one stops working) or
// "off".
type Access struct {
	Open Openness
	Link string
}

// AccessSet is a group's access after a change: the link's token, if it
// has one.
type AccessSet struct {
	Link string `json:"link,omitempty"`
}

// newLinkToken is 22 characters of 16 random bytes (base64url).
func newLinkToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// SetAccess changes who may join a group by themselves (its owner only).
// A group made invite-only again with no link loses its sealed copies in
// the same statement; one made joinable gets them from its owner's device
// (PutCopies).
func (s *Service) SetAccess(ctx context.Context, p Person, role string, room int64, a Access) (AccessSet, error) {
	if role != "owner" {
		return AccessSet{}, ErrNotAllowed
	}
	var out AccessSet
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		r, err := q.TalkRoomForUpdate(ctx, room)
		if err != nil {
			return err
		}
		if r.Kind != "group" {
			return ErrNotAllowed
		}
		if err := s.checkOpen(ctx, q, p.ID, a.Open); err != nil {
			return err
		}
		// Who comes in by themselves has their keys from this server.
		if between(r) && (a.Open != Openness{} || a.Link == "new") {
			return ErrOnlyHere
		}
		link := r.LinkToken
		switch a.Link {
		case "keep":
		case "new":
			t := newLinkToken()
			link = &t
		case "off":
			link = nil
		default:
			return ErrBadMembers
		}
		if link != nil {
			out.Link = *link
		}
		return q.TalkSetAccess(ctx, store.TalkSetAccessParams{ID: room, OpenOrg: a.Open.Org, OpenTeam: teamArg(a.Open), LinkToken: link})
	})
	if err != nil {
		return AccessSet{}, err
	}
	return out, s.tellMembers(ctx, room)
}

// Team is one of the person's teams, to open a conversation to.
type Team struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// MyTeams gives the person's teams.
func (s *Service) MyTeams(ctx context.Context, p Person) ([]Team, error) {
	rows, err := store.New(s.d.Pool).TalkMyTeams(ctx, p.ID)
	out := make([]Team, len(rows))
	for i, r := range rows {
		out[i] = Team{ID: r.ID, Name: r.Name}
	}
	return out, err
}

// OpenRoom is an open conversation as Browse and a link's page show it.
type OpenRoom struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Members     int32  `json:"members"`
	// Picture changes when the picture does (0: none).
	Picture int64 `json:"picture,omitempty"`
	// Team: the team it is open to, if any.
	Team string `json:"team,omitempty"`
	// Member: the person is in it already (a link's page).
	Member bool `json:"member,omitempty"`
}

func pictureStamp(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.UnixMilli()
}

// OpenRooms lists the open conversations the person may join and is not
// in, whose name has q in it: those open to everyone (not for a guest)
// and those of their teams. At most 100.
func (s *Service) OpenRooms(ctx context.Context, p Person, guest bool, q string) ([]OpenRoom, error) {
	rows, err := store.New(s.d.Pool).TalkOpenRooms(ctx, store.TalkOpenRoomsParams{Org: !guest, UserID: p.ID, Q: strings.TrimSpace(q), Lim: 100})
	out := make([]OpenRoom, len(rows))
	for i, r := range rows {
		out[i] = OpenRoom{ID: r.ID, Name: r.Name, Description: r.Description, Members: r.Members, Picture: pictureStamp(r.PictureAt), Team: r.TeamName}
	}
	return out, err
}

// joinable reads a room as someone who may join it sees it: by its id
// (open to them) or by its link's token. ErrNotJoinable when they may
// not, the same answer as a room that is not there; ErrBanned when only a
// ban (bans.go) keeps them out. A member always may.
func (s *Service) joinable(ctx context.Context, q *store.Queries, p Person, guest bool, room int64, token string) (store.TalkJoinableRow, error) {
	if token != "" {
		id, err := q.TalkRoomByLink(ctx, &token)
		if db.NotFound(err) {
			return store.TalkJoinableRow{}, ErrNotJoinable
		}
		if err != nil {
			return store.TalkJoinableRow{}, err
		}
		room = id
	}
	r, err := q.TalkJoinable(ctx, store.TalkJoinableParams{ID: room, UserID: p.ID})
	if db.NotFound(err) {
		return r, ErrNotJoinable
	}
	if err != nil {
		return r, err
	}
	byLink := token != "" && r.LinkToken != nil && *r.LinkToken == token && !guest
	if r.Member || (r.Kind == "group" && (byLink || (r.OpenOrg && !guest) || r.InTeam)) {
		if r.Banned && !r.Member {
			return r, ErrBanned
		}
		return r, nil
	}
	return r, ErrNotJoinable
}

// Peek shows a room to someone who may join it (a link's page).
func (s *Service) Peek(ctx context.Context, p Person, guest bool, room int64, token string) (OpenRoom, error) {
	r, err := s.joinable(ctx, store.New(s.d.Pool), p, guest, room, token)
	if err != nil {
		return OpenRoom{}, err
	}
	return OpenRoom{ID: r.ID, Name: r.Name, Description: r.Description, Members: r.Members, Picture: pictureStamp(r.PictureAt), Member: r.Member}, nil
}

// CopyKey is one generation's key from a room's sealed copy, with the
// generation's record the joiner's device checks it against.
type CopyKey struct {
	Gen         int32  `json:"gen"`
	Key         []byte `json:"key"`
	Creator     int64  `json:"creator"`
	CreatorPgen int32  `json:"creatorPgen"`
	Commitment  []byte `json:"commitment"`
	Signature   []byte `json:"signature"`
}

// Joined is what a joiner's device needs: the room, and when the sealed
// copy covers every generation, the keys and their creators' signing
// keys (otherwise a member's device is asked, and Keys is empty).
type Joined struct {
	Room    int64     `json:"room"`
	Keys    []CopyKey `json:"keys"`
	Signers []Signer  `json:"signers"`
}

// copyContext binds a room's sealed copy of one generation.
func copyContext(room int64, gen int32) string {
	return "talk:room:" + strconv.FormatInt(room, 10) + ":gen:" + strconv.FormatInt(int64(gen), 10)
}

// Join puts the person in a room they may join by themselves (open to
// them, or by its link). Joining twice is no error. The keys: the room's
// sealed copy when it covers every generation (each release recorded),
// else a key request that a member's device answers.
func (s *Service) Join(ctx context.Context, p Person, guest bool, room int64, token string) (Joined, error) {
	out := Joined{Keys: []CopyKey{}, Signers: []Signer{}}
	var tell []int64
	asked, reach := false, false
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		r, err := s.joinable(ctx, q, p, guest, room, token)
		if err != nil {
			return err
		}
		out.Room = r.ID
		// Locked from here, so a generation cannot be added between reading
		// the copies and the room's count of them.
		locked, err := q.TalkRoomForUpdate(ctx, r.ID)
		if err != nil {
			return err
		}
		if !r.Member {
			// Banned since joinable looked.
			if err := noneBanned(ctx, q, r.ID, []int64{p.ID}, ErrBanned); err != nil {
				return err
			}
			if locked.Far {
				if err := s.canFar(ctx, p.ID); err != nil {
					return err
				}
				reach = true
			}
			if err := q.TalkAddMember(ctx, store.TalkAddMemberParams{RoomID: r.ID, UserID: p.ID, Role: "member"}); err != nil {
				return err
			}
			if err := q.TalkCountMembers(ctx, r.ID); err != nil {
				return err
			}
		}
		if locked.Gen == 0 {
			tell, err = q.TalkMemberIDs(ctx, r.ID)
			return err
		}
		has, err := q.TalkHasRoomKey(ctx, store.TalkHasRoomKeyParams{RoomID: r.ID, Gen: locked.Gen, UserID: p.ID})
		if err != nil || has {
			return err
		}
		copies, err := q.TalkCopies(ctx, r.ID)
		if err != nil {
			return err
		}
		if int32(len(copies)) == locked.Gen {
			for _, c := range copies {
				key, err := s.d.Box.Open(c.Sealed, copyContext(r.ID, c.Gen))
				if err != nil {
					return err
				}
				out.Keys = append(out.Keys, CopyKey{Gen: c.Gen, Key: key, Creator: c.CreatorID, CreatorPgen: c.CreatorPgen,
					Commitment: c.Commitment, Signature: c.Signature})
			}
			if err := audit.Record(ctx, q, audit.Actor{ID: p.ID, Name: p.Username}, audit.TalkRoomCopy, audit.TalkRoomTarget(r.ID),
				map[string]any{"generations": len(copies)}); err != nil {
				return err
			}
		} else if _, err := q.TalkSenderKey(ctx, p.ID); err == nil {
			if err := q.TalkRequestKey(ctx, store.TalkRequestKeyParams{RoomID: r.ID, UserID: p.ID}); err != nil {
				return err
			}
			asked = true
		} else if !db.NotFound(err) {
			return err
		}
		tell, err = q.TalkMemberIDs(ctx, r.ID)
		return err
	})
	if err != nil {
		return Joined{}, err
	}
	if len(out.Keys) > 0 {
		want := signersOf{}
		for _, k := range out.Keys {
			want[signerOf{0, k.Creator, k.CreatorPgen}] = true
		}
		if out.Signers, err = s.signers(ctx, want); err != nil {
			return Joined{}, err
		}
	}
	s.publish(ctx, tell, event{T: "room", Room: out.Room})
	if reach {
		s.reach(out.Room)
	}
	if asked {
		s.askForKeys(ctx, p.ID, []int64{out.Room})
	}
	return out, nil
}

// GenKey is one generation's key given whole by a member's device, to be
// kept as the room's sealed copy.
type GenKey struct {
	Gen int32  `json:"gen"`
	Key []byte `json:"key"`
}

// PutCopies keeps a joinable room's sealed copy of the given generations,
// sent by a member's device: only while the room is open or has a link,
// only from a member who keeps their own sealed copy (so the server can
// open nothing it could not already), and only keys that match their
// generation's commitment. A copy once kept is never replaced.
func (s *Service) PutCopies(ctx context.Context, p Person, room int64, keys []GenKey) error {
	if len(keys) == 0 || len(keys) > 100000 {
		return ErrBadCopy
	}
	q := store.New(s.d.Pool)
	keeps, err := q.TalkKeepsSealedCopy(ctx, p.ID)
	if db.NotFound(err) || (err == nil && !keeps) {
		return ErrNoSealedCopy
	}
	if err != nil {
		return err
	}
	return db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		r, err := q.TalkRoomForUpdate(ctx, room)
		if err != nil {
			return err
		}
		if r.Kind != "group" || (!r.OpenOrg && r.OpenTeam == nil && r.LinkToken == nil) {
			return ErrNotJoinable
		}
		commits, err := q.TalkCommitments(ctx, room)
		if err != nil {
			return err
		}
		byGen := make(map[int32][]byte, len(commits))
		for _, c := range commits {
			byGen[c.Gen] = c.Commitment
		}
		for _, k := range keys {
			want, ok := byGen[k.Gen]
			if !ok || len(k.Key) != 32 || !bytes.Equal(Commitment(k.Key, room, k.Gen), want) {
				return ErrBadCopy
			}
			sealed, err := s.d.Box.Seal(k.Key, copyContext(room, k.Gen))
			if err != nil {
				return err
			}
			if err := q.TalkPutCopy(ctx, store.TalkPutCopyParams{RoomID: room, Gen: k.Gen, Sealed: sealed, CreatedBy: p.ID}); err != nil {
				return err
			}
		}
		return nil
	})
}

// pictureSide is the box a conversation's picture is made to fit: twice
// the largest it is drawn (a chat's header on a sharp screen).
const pictureSide = 256

// UploadPicture makes a picture someone sent a group's: decoded and made
// small by the picture engine only (never decoded here), then kept.
func (s *Service) UploadPicture(ctx context.Context, guest bool, room int64, src io.Reader) error {
	if guest {
		return ErrNotForGuests
	}
	if s.d.Images == nil {
		return ErrNoPictures
	}
	data, mime, err := s.d.Images.Thumbnail(ctx, src, pictureSide, pictureSide)
	if err != nil {
		return ErrBadPicture
	}
	return s.setPicture(ctx, room, mime, data)
}

// RemovePicture takes a group's picture away.
func (s *Service) RemovePicture(ctx context.Context, guest bool, room int64) error {
	if guest {
		return ErrNotForGuests
	}
	return s.setPicture(ctx, room, "", nil)
}

// setPicture keeps a group's picture, made small already; nil takes it
// away. Any member but a guest, as renaming (SetAbout says why).
func (s *Service) setPicture(ctx context.Context, room int64, mime string, data []byte) error {
	q := store.New(s.d.Pool)
	r, err := q.TalkRoom(ctx, room)
	if err != nil {
		return err
	}
	if r.Kind != "group" {
		return ErrNotAllowed
	}
	if data == nil {
		err = q.TalkDeletePicture(ctx, room)
	} else if len(data) > MaxPicture || !strings.HasPrefix(mime, "image/") {
		return ErrBadPicture
	} else {
		err = q.TalkPutPicture(ctx, store.TalkPutPictureParams{ID: room, Mime: mime, Data: data})
	}
	if err != nil {
		return err
	}
	return s.tellMembers(ctx, room)
}

// Picture gives a group's picture to a member or to someone who may join
// it (by its id when open to them, or with its link's token).
func (s *Service) Picture(ctx context.Context, p Person, guest bool, room int64, token string) (string, []byte, error) {
	q := store.New(s.d.Pool)
	r, err := s.joinable(ctx, q, p, guest, room, token)
	if err == nil && r.ID != room {
		err = ErrNotJoinable // a link's token opens only its own room's picture
	}
	if err != nil {
		return "", nil, err
	}
	pic, err := q.TalkPicture(ctx, r.ID)
	if db.NotFound(err) {
		return "", nil, ErrNoPicture
	}
	return pic.Mime, pic.Data, err
}
