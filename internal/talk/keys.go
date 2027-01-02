package talk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/secretbox"
)

// A person's Talk keys as the server keeps them (docs/talk-format.md, "The
// key chain"): their identities' public bundles, the identities sealed
// under their unlock key, and the sealed copy of the unlock key itself.

// unlockContext binds a sealed copy to its account.
func unlockContext(uid int64) string { return "talk:unlock:" + strconv.FormatInt(uid, 10) }

// DeviceTag names the session a device's kept keys belong to: a device
// that finds another tag (a new sign-in in that browser) drops its keys
// and opens them again. A hash, so the session's id itself never reaches
// page script.
func DeviceTag(session string) string {
	h := sha256.Sum256([]byte("hearth talk device tag\x00" + session))
	return hex.EncodeToString(h[:16])
}

// Me is what Talk's screen needs about the person before anything opens.
type Me struct {
	// Ready: the person has Talk keys. Not ready: their device makes them.
	Ready bool  `json:"ready"`
	Pgen  int32 `json:"pgen,omitempty"`
	// SealedCopy: Hearth keeps the sealed copy (any sign-in opens).
	SealedCopy bool `json:"sealedCopy"`
	// NewKeysSealedCopy: whether keys made now keep a sealed copy
	// (TALK_SEALED_COPY_DEFAULT), so the device sends its unlock key.
	NewKeysSealedCopy bool `json:"newKeysSealedCopy"`
	// Tag is this session's device tag (DeviceTag).
	Tag string `json:"tag"`
	// Switches are the person's settings.
	Switches Switches `json:"switches"`
}

// Switches are a person's Talk settings: what others see of their
// presence, and whether opening their messages with Hearth's sign-in
// needs a second factor.
type Switches struct {
	Online           bool `json:"online"`
	LastSeen         bool `json:"lastSeen"`
	Typing           bool `json:"typing"`
	RequireTwoFactor bool `json:"requireTwoFactor"`
}

// MeOf reads the person's state.
func (s *Service) MeOf(ctx context.Context, p Person) (Me, error) {
	me := Me{Tag: DeviceTag(p.Session), NewKeysSealedCopy: s.d.SealedCopyDefault,
		Switches: Switches{Online: true, LastSeen: true, Typing: true}}
	a, err := store.New(s.d.Pool).TalkAccount(ctx, p.ID)
	if db.NotFound(err) {
		return me, nil
	}
	if err != nil {
		return Me{}, err
	}
	me.Ready, me.Pgen, me.SealedCopy = true, a.Pgen, len(a.UnlockSealed) > 0
	me.Switches = Switches{Online: a.ShowOnline, LastSeen: a.ShowLastSeen, Typing: a.ShowTyping, RequireTwoFactor: a.UnlockNeedsTwoFactor}
	return me, nil
}

// NewKeys is what a device sends when it makes the person's first Talk
// keys: the public bundle, the identity sealed under the unlock key, and
// the unlock key itself when the sealed copy is kept.
type NewKeys struct {
	Public []byte
	Sealed []byte
	Unlock []byte
}

// Setup keeps a person's first Talk keys. Rooms they were added to before
// they had keys ask their members' devices for them (key requests).
func (s *Service) Setup(ctx context.Context, p Person, k NewKeys) (Me, error) {
	fp, ok := Fingerprint(k.Public)
	if !ok || !SealedIdentityOK(k.Sealed, 1) || (s.d.SealedCopyDefault != (len(k.Unlock) == 32)) || (len(k.Unlock) != 0 && len(k.Unlock) != 32) {
		return Me{}, ErrBadKeys
	}
	var sealedCopy []byte
	if len(k.Unlock) == 32 {
		var err error
		if sealedCopy, err = s.d.Box.Seal(k.Unlock, unlockContext(p.ID)); err != nil {
			return Me{}, err
		}
	}
	var rooms []int64
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		if _, err := q.TalkAccount(ctx, p.ID); err == nil {
			return ErrHasKeys
		} else if !db.NotFound(err) {
			return err
		}
		if err := q.TalkInsertIdentity(ctx, store.TalkInsertIdentityParams{UserID: p.ID, Pgen: 1, PublicBundle: k.Public,
			Fingerprint: fp, SealedIdentity: k.Sealed}); err != nil {
			return err
		}
		if err := q.TalkInsertAccount(ctx, store.TalkInsertAccountParams{UserID: p.ID, Pgen: 1, UnlockSealed: sealedCopy}); err != nil {
			return err
		}
		var err error
		if rooms, err = q.TalkRequestKeys(ctx, p.ID); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Actor{ID: p.ID, Name: p.Username}, audit.TalkKeysMade, audit.UserTarget(p.ID, p.Username),
			map[string]any{"fingerprint": fp, "sealedCopy": sealedCopy != nil})
	})
	if db.IsUniqueViolation(err) {
		return Me{}, ErrHasKeys
	}
	if err != nil {
		return Me{}, err
	}
	s.askForKeys(ctx, p.ID, rooms)
	return s.MeOf(ctx, p)
}

// askForKeys tells the other members of rooms that someone now has keys
// and waits for them; their devices answer (AnswerRequest).
func (s *Service) askForKeys(ctx context.Context, uid int64, rooms []int64) {
	if len(rooms) == 0 {
		return
	}
	members, err := store.New(s.d.Pool).TalkRoomsMembers(ctx, store.TalkRoomsMembersParams{Rooms: rooms, NotUser: uid})
	if err != nil {
		s.d.Log.Warn("talk: key request not announced", "err", err)
		return
	}
	s.publish(ctx, members, event{T: "keys", Room: rooms[0], User: uid})
}

// Identity is one generation of the person's own identity.
type Identity struct {
	Pgen   int32  `json:"pgen"`
	Public []byte `json:"public"`
	Sealed []byte `json:"sealed"`
}

// Unlocked is what a device needs to open everything: the unlock key from
// the sealed copy and every identity sealed under it.
type Unlocked struct {
	Unlock     []byte     `json:"unlock"`
	Identities []Identity `json:"identities"`
	Tag        string     `json:"tag"`
}

// Unlock releases the sealed copy of the person's unlock key to this
// session (a full session: the access rule admits no half-signed-in
// browser and no app password), refusing a sign-in without two-factor
// when the person asked for that, and records each release.
func (s *Service) Unlock(ctx context.Context, p Person) (Unlocked, error) {
	q := store.New(s.d.Pool)
	a, err := q.TalkAccount(ctx, p.ID)
	if db.NotFound(err) {
		return Unlocked{}, ErrNoKeys
	}
	if err != nil {
		return Unlocked{}, err
	}
	if len(a.UnlockSealed) == 0 {
		return Unlocked{}, ErrNoSealedCopy
	}
	if a.UnlockNeedsTwoFactor && !p.SecondFactor {
		return Unlocked{}, ErrNeedsTwo
	}
	key, err := s.d.Box.Open(a.UnlockSealed, unlockContext(p.ID))
	if err != nil {
		return Unlocked{}, err
	}
	ids, err := s.identities(ctx, p.ID)
	if err != nil {
		return Unlocked{}, err
	}
	if err := audit.Record(ctx, q, audit.Actor{ID: p.ID, Name: p.Username}, audit.TalkUnlock, audit.UserTarget(p.ID, p.Username), nil); err != nil {
		return Unlocked{}, err
	}
	return Unlocked{Unlock: key, Identities: ids, Tag: DeviceTag(p.Session)}, nil
}

// identities gives every generation of the person's identity, sealed.
func (s *Service) identities(ctx context.Context, uid int64) ([]Identity, error) {
	rows, err := store.New(s.d.Pool).TalkOwnIdentities(ctx, uid)
	if err != nil {
		return nil, err
	}
	out := make([]Identity, len(rows))
	for i, r := range rows {
		out[i] = Identity{Pgen: r.Pgen, Public: r.PublicBundle, Sealed: r.SealedIdentity}
	}
	return out, nil
}

// SetSwitches changes the person's Talk settings. Requiring two-factor
// needs an account that has one, and a session that used it (so nobody
// locks this very session out by mistake). No longer requiring it needs
// such a session too while the sealed copy is kept, or a password alone
// could drop the requirement and then take the key. A sign-in through the
// organisation may always: where its provider's second step is not
// counted, the person has no sign-in that passes.
func (s *Service) SetSwitches(ctx context.Context, p Person, sw Switches) (Me, error) {
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		a, err := q.TalkAccount(ctx, p.ID)
		if db.NotFound(err) {
			return ErrNoKeys
		}
		if err != nil {
			return err
		}
		if sw.RequireTwoFactor && !a.UnlockNeedsTwoFactor {
			has, err := s.d.TwoFactor.HasSecondFactor(ctx, p.ID)
			if err != nil {
				return err
			}
			if !has || !p.SecondFactor {
				return ErrNeedsTwo
			}
		}
		if !sw.RequireTwoFactor && a.UnlockNeedsTwoFactor && len(a.UnlockSealed) > 0 && !p.SecondFactor && !p.SSO {
			return ErrNeedsTwo
		}
		if err := q.TalkSetSwitches(ctx, store.TalkSetSwitchesParams{UserID: p.ID, ShowOnline: sw.Online, ShowLastSeen: sw.LastSeen,
			ShowTyping: sw.Typing, UnlockNeedsTwoFactor: sw.RequireTwoFactor}); err != nil {
			return err
		}
		if sw.RequireTwoFactor != a.UnlockNeedsTwoFactor {
			action := audit.TalkTwoFactorOff
			if sw.RequireTwoFactor {
				action = audit.TalkTwoFactorOn
			}
			return audit.Record(ctx, q, audit.Actor{ID: p.ID, Name: p.Username}, action, audit.UserTarget(p.ID, p.Username), nil)
		}
		return nil
	})
	if err != nil {
		return Me{}, err
	}
	s.announce(ctx, p.ID)
	return s.MeOf(ctx, p)
}

// PublicKey is someone's current public bundle, for wrapping a room key
// for them.
type PublicKey struct {
	User        int64  `json:"user"`
	Pgen        int32  `json:"pgen"`
	Public      []byte `json:"public"`
	Fingerprint string `json:"fingerprint"`
}

// PublicKeys gives the current public keys of people who have Talk keys;
// those without are left out (they are pending members).
func (s *Service) PublicKeys(ctx context.Context, ids []int64) ([]PublicKey, error) {
	q := store.New(s.d.Pool)
	rows, err := q.TalkPublicKeys(ctx, ids)
	if err == nil && len(rows) < len(ids) && s.d.Servers != nil && s.d.Servers.Enabled() {
		// Those of people of other servers are asked for when first needed.
		var lack []store.TalkKeylessRow
		if lack, err = q.TalkKeyless(ctx, ids); err == nil && len(lack) > 0 {
			by := map[string][]string{}
			for _, l := range lack {
				by[l.Server] = append(by[l.Server], addressIn(l.Username))
			}
			for server, people := range by {
				if lerr := s.learn(ctx, server, people); lerr != nil {
					s.d.Log.WarnContext(ctx, "talk: people's keys not learned", "err", lerr)
				}
			}
			rows, err = q.TalkPublicKeys(ctx, ids)
		}
	}
	if err != nil {
		return nil, err
	}
	out := make([]PublicKey, len(rows))
	for i, r := range rows {
		out[i] = PublicKey{User: r.UserID, Pgen: r.Pgen, Public: r.PublicBundle, Fingerprint: r.Fingerprint}
	}
	return out, nil
}

// Signer is someone's signing key of one generation: what a device needs
// to check their messages (the Ed25519 half of the bundle, 32 bytes) and
// the bundle's fingerprint it remembers.
type Signer struct {
	User        int64  `json:"user"`
	Pgen        int32  `json:"pgen"`
	Key         []byte `json:"key"`
	Fingerprint string `json:"fingerprint"`
	// Room and Number: in that Encrypted chat between servers, messages and
	// keys name them by this number (farkeys.go). User is who they are here.
	Room   int64 `json:"room,omitempty"`
	Number int64 `json:"number,omitempty"`
}

// signersOf are the signing keys an answer needs: whose, of which
// generation, and for a chat between servers in which room (else 0).
type signersOf map[signerOf]bool

type signerOf struct {
	room, user int64
	pgen       int32
}

// add asks for the key of a message by sender in room. What a chat between
// servers' messages name is not this server's room.
func (w signersOf) add(room, sender int64, body []byte) {
	h := HeadOf(body)
	if h.Room == room {
		room = 0
	}
	w[signerOf{room, sender, h.SenderPgen}] = true
}

// signers reads the given signing keys.
func (s *Service) signers(ctx context.Context, want signersOf) ([]Signer, error) {
	if len(want) == 0 {
		return []Signer{}, nil
	}
	users, pgens := make([]int64, 0, len(want)), make([]int32, 0, len(want))
	var in store.TalkNumbersParams
	for k := range want {
		// pgen 0: a Standard room's message, which nobody signs.
		if k.pgen > 0 {
			users, pgens = append(users, k.user), append(pgens, k.pgen)
			if k.room > 0 {
				in.Rooms, in.Users = append(in.Rooms, k.room), append(in.Users, k.user)
			}
		}
	}
	if len(users) == 0 {
		return []Signer{}, nil
	}
	rows, err := store.New(s.d.Pool).TalkSigners(ctx, store.TalkSignersParams{Users: users, Pgens: pgens})
	if err != nil {
		return nil, err
	}
	number := map[[2]int64]int64{}
	if len(in.Rooms) > 0 {
		numbers, err := store.New(s.d.Pool).TalkNumbers(ctx, in)
		if err != nil {
			return nil, err
		}
		for _, n := range numbers {
			number[[2]int64{n.RoomID, n.UserID}] = n.Number
		}
	}
	keys := make(map[identity]store.TalkSignersRow, len(rows))
	for _, r := range rows {
		keys[identity{r.UserID, r.Pgen}] = r
	}
	out := make([]Signer, 0, len(want))
	for k := range want {
		if r, ok := keys[identity{k.user, k.pgen}]; ok {
			out = append(out, Signer{User: r.UserID, Pgen: r.Pgen, Key: SignerKey(r.PublicBundle), Fingerprint: r.Fingerprint,
				Room: k.room, Number: number[[2]int64{k.room, k.user}]})
		}
	}
	return out, nil
}

// SealedColumns are Talk's copies sealed with the master key: a person's
// unlock key and a room's key per generation (internal/reseal).
var SealedColumns = []secretbox.Column{
	{Table: "talk_accounts", Column: "unlock_sealed", Fields: []string{"user_id"}, Context: secretbox.ByID(unlockContext)},
	{Table: "talk_room_copies", Column: "sealed", Fields: []string{"room_id", "gen"},
		Context: func(f []string) (string, error) {
			room, err := strconv.ParseInt(f[0], 10, 64)
			if err != nil {
				return "", err
			}
			gen, err := strconv.ParseInt(f[1], 10, 32)
			return copyContext(room, int32(gen)), err
		}},
}
