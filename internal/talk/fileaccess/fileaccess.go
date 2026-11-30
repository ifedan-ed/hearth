// Package fileaccess keeps a file's Talk chat to the people who can read
// the file (decisions.md, "A file's chat follows the file's access").
//
// A file's chat is joined by opening it while one can read the file
// (internal/talk files.go). Whoever then loses sight of the file (a share
// taken back or expired, a share left, out of a team, a group or a team
// folder, switched off, the file deleted or moved out of reach) is taken
// out of its chat here, and the room is marked to rotate: the next
// sender's device makes a new generation wrapped only for those left, so
// nothing said afterwards opens for them. Back with access, they join
// again by opening the chat, as anyone else.
//
// Files says where access may have shrunk (files.Narrowing, after the
// change is saved); each such word becomes a job here, which finds the
// file chats it may touch and asks Files, as each member, what they see
// now (SeesNow, a mount table built fresh). A daily sweep looks at every
// file chat, for a change that came by a way that says nothing. Talk sits
// beside Files and never under it: Files knows nothing of chats, and Talk
// asks Files rather than reading shares itself.
package fileaccess

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/jobs"
	"hearth/internal/talk"
)

// Job kinds: one look after a change, and the daily sweep.
const (
	KindCheck = "talk.file_access"
	KindSweep = "talk.file_access_sweep"
)

// Keeper is the rule's one place.
type Keeper struct {
	pool  *pgxpool.Pool
	talk  *talk.Service
	files *files.Service
	jobs  *jobs.Runner
	log   *slog.Logger
}

// New makes the Keeper.
func New(pool *pgxpool.Pool, t *talk.Service, f *files.Service, j *jobs.Runner, log *slog.Logger) *Keeper {
	return &Keeper{pool: pool, talk: t, files: f, jobs: j, log: log}
}

// Register adds the job kinds and listens to Files. Called at start-up,
// in every role: the web process queues the jobs, the jobs process runs
// them.
func (k *Keeper) Register() {
	k.jobs.Register(jobs.Kind{Name: KindCheck, Forget: true, Timeout: 10 * time.Minute, Handler: func(ctx context.Context, raw json.RawMessage) error {
		var n files.Narrowing
		if err := json.Unmarshal(raw, &n); err != nil {
			return jobs.Permanent(err)
		}
		return k.Check(ctx, n)
	}})
	k.jobs.Register(jobs.Kind{Name: KindSweep, Every: 24 * time.Hour, Timeout: 30 * time.Minute, Handler: func(ctx context.Context, _ json.RawMessage) error {
		return k.Check(ctx, files.Narrowing{All: true})
	}})
	k.files.OnNarrowed(k.queue)
}

// queue books a look at what n names, at once. A look at everything is
// keyed, so a run of them waiting is one job.
func (k *Keeper) queue(ctx context.Context, n files.Narrowing) {
	key := ""
	if n.All {
		key, n = "all", files.Narrowing{All: true}
	}
	if _, err := k.jobs.Enqueue(ctx, KindCheck, key, n, time.Now()); err != nil {
		// The daily sweep finds it later; say so loudly meanwhile.
		k.log.ErrorContext(ctx, "talk: file chat access check not queued", "err", err)
	}
}

// room is a file chat and its file.
type room struct{ id, file int64 }

// Check takes out of the file chats n may touch everyone who can no
// longer read the file, and says what failed. Running it again is
// harmless.
func (k *Keeper) Check(ctx context.Context, n files.Narrowing) error {
	rooms, err := k.rooms(ctx, n)
	if err != nil {
		return err
	}
	for _, r := range rooms {
		if err := k.checkRoom(ctx, r); err != nil {
			return err
		}
	}
	return nil
}

// rooms are the file chats with members that n may touch. After anything
// about entries or storage (a delete, a move) the chats whose file is gone
// or in the trash come too: a move to other storage or over another file
// leaves an id behind that no entry names any more.
func (k *Keeper) rooms(ctx context.Context, n files.Narrowing) ([]room, error) {
	q := store.New(k.pool)
	seen := map[int64]bool{}
	var out []room
	add := func(id, file int64) {
		if !seen[id] {
			seen[id] = true
			out = append(out, room{id, file})
		}
	}
	if n.All {
		rows, err := q.TalkFileRoomsAll(ctx)
		for _, r := range rows {
			add(r.ID, r.FileID)
		}
		return out, err
	}
	if len(n.Users) > 0 {
		rows, err := q.TalkFileRoomsOfUsers(ctx, n.Users)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			add(r.ID, r.FileID)
		}
	}
	for _, id := range n.Entries {
		e, err := q.GetEntryByID(ctx, id)
		if db.NotFound(err) {
			continue // gone: the lost chats below
		}
		if err != nil {
			return nil, err
		}
		rows, err := q.TalkFileRoomsUnder(ctx, store.TalkFileRoomsUnderParams{StorageKey: e.StorageKey, Path: e.Path})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			add(r.ID, r.FileID)
		}
	}
	if n.Storage != "" {
		rows, err := q.TalkFileRoomsInStorage(ctx, n.Storage)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			add(r.ID, r.FileID)
		}
	}
	if len(n.Entries) > 0 || n.Storage != "" {
		rows, err := q.TalkFileRoomsLost(ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			add(r.ID, r.FileID)
		}
	}
	return out, nil
}

// checkRoom asks Files, as each member, whether they see the room's file
// now, and takes out those who do not (and anyone switched off).
func (k *Keeper) checkRoom(ctx context.Context, r room) error {
	people, err := store.New(k.pool).TalkRoomPeople(ctx, r.id)
	if err != nil {
		return err
	}
	for _, p := range people {
		keep := false
		if !p.Disabled {
			seen, err := k.files.SeesNow(ctx, files.User{ID: p.UserID, Username: p.Username, Guest: p.Kind == "guest"}, []int64{r.file})
			if err != nil {
				return err
			}
			keep = slices.Contains(seen, r.file)
		}
		if keep {
			continue
		}
		if err := k.talk.DropFromFileRoom(ctx, r.id, p.UserID); err != nil {
			return err
		}
		k.log.InfoContext(ctx, "talk: taken out of a file's chat, no longer reads the file", "room", r.id, "user", p.UserID)
	}
	return nil
}
