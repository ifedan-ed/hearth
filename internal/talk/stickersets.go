package talk

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"
	"unicode/utf8"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/stickers"
	"hearth/internal/telegram"
)

// Sticker packs from Telegram (decisions.md, "Talk: sticker packs from
// Telegram"). The rule, one for everything here:
//
//	A pack is fetched once for the whole server; each person adds it to
//	their own picker.
//
// A person pastes a pack's link or name. If the server has the pack, it
// is added to their picker at once. If not, and the admin has set a bot
// token (TELEGRAM_BOT_TOKEN), the server reads the pack from Telegram's
// Bot API in the background (never the person's browser), converts every
// sticker to a WebP (internal/stickers) and keeps only that. Taking a
// pack out of one's picker deletes nothing; only an admin removes a pack
// from the server, and then it is gone from every picker and its
// stickers already sent show as no longer available.
//
// A message names a sticker by its id only (docs/talk-format.md, "A
// sticker from a pack"), in an Encrypted chat inside the sealed text as
// everything else. What the server can see is that a device fetched a
// sticker's picture, as it sees every picture fetched, never in which
// chat or from whom it came.
//
// The packs belong to their artists. Hearth ships none: adding one is
// the choice of whoever runs the server.
//
// An admin can also add a pack for everyone: one flag on the pack puts
// it in every person's picker, now and for people added later, with no
// row per person. A person who does not want it hides it from their own
// picker (talk_sticker_hidden) and can show it again; an admin turning
// the flag off takes it out of the pickers of those who did not add it
// themselves.

// The import's job and its lane: one pack at a time across the whole
// server, so an afternoon of imports never crowds the picture engine.
const (
	StickerImportKind    = "talk.sticker_import"
	StickerImportLane    = "stickers"
	StickerImportTimeout = 20 * time.Minute
	// StickerImportAttempts: tries before a pack is marked failed (a
	// try that was cut short keeps the stickers it converted).
	StickerImportAttempts = 4
	// MaxSetStickers is the largest set taken (Telegram's own limit is
	// 120 stickers, 200 for some kinds).
	MaxSetStickers = 200
)

// A set's states.
const (
	SetFetching = "fetching"
	SetReady    = "ready"
	SetFailed   = "failed"
)

var (
	ErrBadSetLink = fault.Invalid("talk_bad_sticker_link", "Paste a pack's link (t.me/addstickers/...) or its name")
	ErrImportOff  = fault.New(409, "talk_sticker_import_off", "This server does not have that pack, and adding packs from Telegram is not set up")
	ErrNoSet      = fault.New(404, "talk_no_sticker_pack", "That pack is not there")
	ErrGuestSets  = fault.New(403, "talk_not_for_guests", "A guest can add only packs this server already has")
)

// SetSticker is one sticker of a pack as the picker lists it. Its
// pictures are GET /talk/sticker-sets/stickers/{id} and .../thumb.
type SetSticker struct {
	ID       int64  `json:"id"`
	Emoji    string `json:"emoji" doc:"The emoji the sticker is filed under; what the picker searches"`
	W        int32  `json:"w" doc:"The picture's size in pixels (at most 320; 256 when animated)"`
	H        int32  `json:"h"`
	Animated bool   `json:"animated,omitempty" doc:"The picture is an animated WebP"`
}

// StickerSet is a pack in a person's picker.
type StickerSet struct {
	ID       int64  `json:"id"`
	Name     string `json:"name" doc:"Telegram's name of the pack (the end of t.me/addstickers/<name>)"`
	Title    string `json:"title"`
	State    string `json:"state" enum:"fetching,ready,failed" doc:"fetching: the server is still bringing the pack in (ask again in a moment); failed: error says why, and adding the pack again tries again"`
	Error    string `json:"error,omitempty"`
	Total    int32  `json:"total" doc:"How many stickers Telegram says the pack has (0 until it answered)"`
	Everyone bool   `json:"everyone,omitempty" doc:"An admin added the pack for everyone; taking it out of the picker hides it, and hidden lists it to show again"`
	// Stickers are those kept so far, in the pack's order: all of them
	// once the state is ready.
	Stickers []SetSticker `json:"stickers"`
}

// HiddenStickerSet is a pack for everyone a person took out of their
// picker; adding it again (by its name) shows it again.
type HiddenStickerSet struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Title string `json:"title"`
}

// StickerSets is a person's picker: their packs in their order, then the
// packs for everyone they have not hidden.
type StickerSets struct {
	CanImport bool               `json:"canImport" doc:"The server can bring in packs it does not have yet (a bot token is set and the picture engine runs); without it only packs the server already has can be added"`
	Sets      []StickerSet       `json:"sets"`
	Hidden    []HiddenStickerSet `json:"hidden" doc:"Packs for everyone the person took out of their picker; POST /talk/sticker-sets with the name shows one again"`
}

// AdminStickerSet is a pack as the admins see it.
type AdminStickerSet struct {
	ID       int64     `json:"id"`
	Name     string    `json:"name"`
	Title    string    `json:"title"`
	State    string    `json:"state" enum:"fetching,ready,failed"`
	Error    string    `json:"error,omitempty"`
	Total    int32     `json:"total"`
	Stickers int32     `json:"stickers" doc:"Stickers kept"`
	Bytes    int64     `json:"bytes" doc:"What the pack's pictures weigh on the server"`
	People   int32     `json:"people" doc:"How many people added the pack to their picker themselves"`
	Everyone bool      `json:"everyone" doc:"The pack is in every person's picker (each can hide it)"`
	AddedBy  string    `json:"addedBy,omitempty"`
	Created  time.Time `json:"created"`
}

// CanImportStickers reports whether packs the server does not have can
// be brought in: a bot token and the converter (the picture engine).
func (s *Service) CanImportStickers() bool { return s.d.Telegram != nil && s.d.Stickers != nil }

// StickerVideos reports whether video stickers can be converted (ffmpeg
// is set); without it a pack's video stickers are left out.
func (s *Service) StickerVideos() bool { return s.d.Stickers.Videos() }

// StickerSets gives a person's packs with their stickers, and the packs
// for everyone they hid, in three statements however many packs there
// are.
func (s *Service) StickerSets(ctx context.Context, user int64) (StickerSets, error) {
	q := store.New(s.d.Pool)
	out := StickerSets{CanImport: s.CanImportStickers(), Sets: []StickerSet{}, Hidden: []HiddenStickerSet{}}
	hidden, err := q.TalkStickerHiddenSets(ctx, user)
	if err != nil {
		return out, err
	}
	for _, r := range hidden {
		out.Hidden = append(out.Hidden, HiddenStickerSet{ID: r.ID, Name: r.Name, Title: r.Title})
	}
	sets, err := q.TalkStickerPicker(ctx, user)
	if err != nil {
		return out, err
	}
	at := make(map[int64]int, len(sets))
	ids := make([]int64, 0, len(sets))
	for i, r := range sets {
		out.Sets = append(out.Sets, StickerSet{ID: r.ID, Name: r.Name, Title: r.Title, State: r.State, Error: r.Error, Total: r.Total, Everyone: r.ForEveryone, Stickers: []SetSticker{}})
		at[r.ID] = i
		ids = append(ids, r.ID)
	}
	if len(sets) == 0 {
		return out, nil
	}
	items, err := q.TalkSetStickerItems(ctx, ids)
	if err != nil {
		return out, err
	}
	for _, k := range items {
		if i, ok := at[k.SetID]; ok {
			out.Sets[i].Stickers = append(out.Sets[i].Stickers, SetSticker{ID: k.ID, Emoji: k.Emoji, W: k.Width, H: k.Height, Animated: k.Animated})
		}
	}
	return out, nil
}

// AddStickerSet adds the pack a person names (a link or Telegram's
// name) to their picker, and starts bringing it in when the server does
// not have it. Gives the pack's id. A pack that failed before is tried
// again. A guest's account starts no import. A pack for everyone the
// person had hidden is shown again.
func (s *Service) AddStickerSet(ctx context.Context, user int64, guest bool, pasted string) (int64, error) {
	name := telegram.SetName(pasted)
	if name == "" {
		return 0, ErrBadSetLink
	}
	q := store.New(s.d.Pool)
	var id int64
	if !s.CanImportStickers() || guest {
		// Only a pack the server has, as it is.
		row, err := q.TalkStickerSetByName(ctx, name)
		switch {
		case db.NotFound(err) && guest:
			return 0, ErrGuestSets
		case db.NotFound(err):
			return 0, ErrImportOff
		case err != nil:
			return 0, err
		}
		id = row.ID
	} else {
		var err error
		if id, err = s.ensureStickerSet(ctx, name, user); err != nil {
			return 0, err
		}
	}
	if err := q.TalkStickerUnhide(ctx, store.TalkStickerUnhideParams{UserID: user, SetID: id}); err != nil {
		return 0, err
	}
	return id, q.TalkStickerInstall(ctx, store.TalkStickerInstallParams{UserID: user, SetID: id})
}

// AddStickerSetForEveryone is an admin's "Add for everyone": the pack is
// brought in as AddStickerSet would, and put in every person's picker
// (it shows there once it is ready). The admin's own picker is left as
// it is, as everyone else's: the pack is in it through the flag.
func (s *Service) AddStickerSetForEveryone(ctx context.Context, admin int64, pasted string) (int64, error) {
	name := telegram.SetName(pasted)
	if name == "" {
		return 0, ErrBadSetLink
	}
	q := store.New(s.d.Pool)
	var id int64
	if s.CanImportStickers() {
		var err error
		if id, err = s.ensureStickerSet(ctx, name, admin); err != nil {
			return 0, err
		}
	} else {
		row, err := q.TalkStickerSetByName(ctx, name)
		if db.NotFound(err) {
			return 0, ErrImportOff
		}
		if err != nil {
			return 0, err
		}
		id = row.ID
	}
	_, err := q.TalkStickerSetEveryone(ctx, store.TalkStickerSetEveryoneParams{ID: id, ForEveryone: true})
	return id, err
}

// SetStickerSetForEveryone turns an admin's "for everyone" on or off for
// a pack the server has.
func (s *Service) SetStickerSetForEveryone(ctx context.Context, set int64, on bool) error {
	n, err := store.New(s.d.Pool).TalkStickerSetEveryone(ctx, store.TalkStickerSetEveryoneParams{ID: set, ForEveryone: on})
	if err == nil && n == 0 {
		return ErrNoSet
	}
	return err
}

// ensureStickerSet makes the server's row for a pack by Telegram's name
// when it has none, and starts bringing it in: when the row is new, or
// the pack failed before (tried again). Gives the pack's id.
func (s *Service) ensureStickerSet(ctx context.Context, name string, by int64) (int64, error) {
	q := store.New(s.d.Pool)
	row, err := q.TalkStickerSetEnsure(ctx, store.TalkStickerSetEnsureParams{Name: name, AddedBy: &by})
	if err != nil {
		return 0, err
	}
	start := row.Made
	if !start && row.State == SetFailed {
		n, err := q.TalkStickerSetRetry(ctx, row.ID)
		if err != nil {
			return 0, err
		}
		start = n > 0
	}
	if start {
		if _, err := s.d.Jobs.Enqueue(ctx, StickerImportKind, strconv.FormatInt(row.ID, 10), stickerImport{Set: row.ID}, time.Now()); err != nil {
			// Never a pack left "fetching" with nothing fetching it.
			_ = q.TalkStickerSetDone(ctx, store.TalkStickerSetDoneParams{ID: row.ID, State: SetFailed, Error: "The import could not be started; add the pack again"})
			return 0, err
		}
	}
	return row.ID, nil
}

// RemoveStickerSet takes a pack out of a person's picker. The pack
// stays on the server for everyone else. A pack for everyone is hidden
// from this person's picker as well, until they add it again.
func (s *Service) RemoveStickerSet(ctx context.Context, user, set int64) error {
	q := store.New(s.d.Pool)
	n, err := q.TalkStickerUninstall(ctx, store.TalkStickerUninstallParams{UserID: user, SetID: set})
	if err != nil {
		return err
	}
	h, err := q.TalkStickerHide(ctx, store.TalkStickerHideParams{UserID: user, ID: set})
	if err == nil && n+h == 0 {
		return ErrNoSet
	}
	return err
}

// OrderStickerSets puts a person's packs in the order given; packs not
// named follow in the order they had. A pack for everyone named becomes
// one of the person's own, so its place is kept.
func (s *Service) OrderStickerSets(ctx context.Context, user int64, sets []int64) error {
	q := store.New(s.d.Pool)
	if err := q.TalkStickerAdopt(ctx, store.TalkStickerAdoptParams{UserID: user, Sets: sets}); err != nil {
		return err
	}
	return q.TalkStickerOrder(ctx, store.TalkStickerOrderParams{UserID: user, Sets: sets})
}

// SetStickerPicture gives a sticker's WebP: the picture a chat shows, or
// its small still for the picker. Any signed-in person may ask: a chat
// shows stickers of packs its reader never added.
func (s *Service) SetStickerPicture(ctx context.Context, id int64, thumb bool) ([]byte, error) {
	q := store.New(s.d.Pool)
	get := q.TalkSetStickerData
	if thumb {
		get = q.TalkSetStickerThumb
	}
	b, err := get(ctx, id)
	if db.NotFound(err) {
		return nil, ErrNoSticker
	}
	return b, err
}

// AdminStickerSets lists every pack on the server with its size.
func (s *Service) AdminStickerSets(ctx context.Context) ([]AdminStickerSet, error) {
	rows, err := store.New(s.d.Pool).TalkStickerSetsAdmin(ctx)
	out := make([]AdminStickerSet, 0, len(rows))
	for _, r := range rows {
		out = append(out, AdminStickerSet{ID: r.ID, Name: r.Name, Title: r.Title, State: r.State, Error: r.Error, Total: r.Total,
			Stickers: r.Kept, Bytes: r.Bytes, People: r.People, Everyone: r.ForEveryone, AddedBy: r.AddedBy, Created: r.CreatedAt})
	}
	return out, err
}

// DeleteStickerSet removes a pack from the server: its pictures, and its
// place in every picker. An import of it still running stops at its
// next sticker (the set is gone).
func (s *Service) DeleteStickerSet(ctx context.Context, set int64) error {
	n, err := store.New(s.d.Pool).TalkStickerSetDelete(ctx, set)
	if err == nil && n == 0 {
		return ErrNoSet
	}
	if err == nil {
		_, _ = s.d.Jobs.Cancel(ctx, StickerImportKind, strconv.FormatInt(set, 10))
	}
	return err
}

// stickerImport is the import job's payload: the set's id, nothing else.
type stickerImport struct {
	Set int64 `json:"set"`
}

// The reasons a person is shown for a pack that failed.
const (
	failNoSet    = "Telegram has no pack of that name"
	failKind     = "Only sticker packs can be added, not emoji or mask sets"
	failSize     = "The pack is empty or too large"
	failToken    = "Telegram refused this server's bot token; an admin has to renew it"
	failNone     = "None of the pack's stickers could be converted"
	failTelegram = "Telegram could not be reached; add the pack again later"
)

// fileLimit is the largest file fetched for a sticker of each kind.
func fileLimit(kind string) int64 {
	switch kind {
	case telegram.Animated:
		return stickers.MaxAnimation
	case telegram.Video:
		return stickers.MaxVideo
	}
	return stickers.MaxStill
}

// StickerImportJob brings one pack in: Telegram's description of it,
// then each sticker fetched, converted and kept in turn. It goes on from
// where an earlier try stopped (a deploy, Telegram asking to wait): the
// stickers already kept are not fetched again. A sticker whose file is
// refused (too large, not what it says, over the converter's bounds) is
// left out and the rest of the pack is still brought in.
func (s *Service) StickerImportJob(ctx context.Context, payload json.RawMessage) error {
	var p stickerImport
	if err := json.Unmarshal(payload, &p); err != nil || p.Set <= 0 || !s.CanImportStickers() {
		return nil
	}
	q := store.New(s.d.Pool)
	row, err := q.TalkStickerSetByID(ctx, p.Set)
	if db.NotFound(err) || (err == nil && row.State != SetFetching) {
		return nil
	}
	if err != nil {
		return err
	}
	fail := func(reason string) error {
		return q.TalkStickerSetDone(ctx, store.TalkStickerSetDoneParams{ID: row.ID, State: SetFailed, Error: reason})
	}
	set, err := s.d.Telegram.StickerSet(ctx, row.Name)
	switch {
	case errors.Is(err, telegram.ErrNoSet):
		return fail(failNoSet)
	case errors.Is(err, telegram.ErrToken):
		s.d.Log.ErrorContext(ctx, "talk: Telegram refused the bot token (TELEGRAM_BOT_TOKEN)")
		return fail(failToken)
	case err != nil:
		return err
	case set.Type != "" && set.Type != "regular":
		return fail(failKind)
	case len(set.Stickers) == 0 || len(set.Stickers) > MaxSetStickers:
		return fail(failSize)
	}
	title := set.Title
	if utf8.RuneCountInString(title) > 200 {
		title = string([]rune(title)[:200])
	}
	if err := q.TalkStickerSetDescribe(ctx, store.TalkStickerSetDescribeParams{ID: row.ID, Title: title, Total: int32(len(set.Stickers))}); err != nil {
		return err
	}
	places, err := q.TalkSetStickerPlaces(ctx, row.ID)
	if err != nil {
		return err
	}
	have := make(map[int32]bool, len(places))
	for _, pos := range places {
		have[pos] = true
	}
	kept := len(places)
	for i, st := range set.Stickers {
		if have[int32(i)] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		kind := st.Kind()
		data, err := s.d.Telegram.File(ctx, st.FileID, fileLimit(kind))
		if errors.Is(err, telegram.ErrTooLarge) {
			s.d.Log.InfoContext(ctx, "talk: a sticker left out of a pack", "set", row.Name, "place", i, "why", "its file is too large")
			continue
		}
		if err != nil {
			return err
		}
		made, err := s.d.Stickers.Convert(ctx, kind, data)
		var refused *stickers.Refused
		if errors.As(err, &refused) {
			s.d.Log.InfoContext(ctx, "talk: a sticker left out of a pack", "set", row.Name, "place", i, "why", refused.Reason)
			continue
		}
		if err != nil {
			return err
		}
		emoji := st.Emoji
		if len(emoji) > 64 || !utf8.ValidString(emoji) {
			emoji = ""
		}
		err = q.TalkSetStickerPut(ctx, store.TalkSetStickerPutParams{SetID: row.ID, Pos: int32(i), Emoji: emoji,
			Width: int32(made.Width), Height: int32(made.Height), Animated: made.Animated, Data: made.Data, Thumb: made.Thumb})
		if db.IsForeignKeyViolation(err) {
			// An admin removed the pack while it was being brought in.
			return nil
		}
		if err != nil {
			return err
		}
		kept++
	}
	if kept == 0 {
		return fail(failNone)
	}
	return q.TalkStickerSetDone(ctx, store.TalkStickerSetDoneParams{ID: row.ID, State: SetReady, Error: ""})
}

// StickerImportFailed hears of an import that used up its tries (Telegram
// unreachable or asking to wait each time): the pack is marked failed, so
// its people see why and can add it again, and nothing stays "fetching".
func (s *Service) StickerImportFailed(ctx context.Context, payload json.RawMessage, cause error) {
	var p stickerImport
	if err := json.Unmarshal(payload, &p); err != nil || p.Set <= 0 {
		return
	}
	s.d.Log.WarnContext(ctx, "talk: a sticker pack was not brought in", "set", p.Set, "err", cause)
	q := store.New(s.d.Pool)
	if row, err := q.TalkStickerSetByID(ctx, p.Set); err != nil || row.State != SetFetching {
		return
	}
	_ = q.TalkStickerSetDone(ctx, store.TalkStickerSetDoneParams{ID: p.Set, State: SetFailed, Error: failTelegram})
}
