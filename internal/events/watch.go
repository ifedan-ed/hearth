package events

import (
	"context"
	"strconv"
	"strings"
	"time"

	"hearth/internal/kv"
)

// Watchers are the tabs that show one thing (a page's comments) right
// now, so an event about it goes to them alone, not to everyone who could
// read the thing: an intranet page open to every account is watched by a
// few tabs at a time. A tab says it is watching when it opens the thing
// and again every WatchEvery while it shows it; one that goes quiet for
// WatchFor is dropped. The module that owns the thing checks the person
// may read it before calling Watch; the event names the thing only, and
// the tab asks for what changed through the API (with its permissions).
const (
	WatchEvery = 60 * time.Second
	WatchFor   = 2*WatchEvery + 10*time.Second
)

func watchKey(topic string) string { return kv.Prefix + "watch:" + topic }

// Watch marks a tab's session as showing topic, for WatchFor.
func (h *Hub) Watch(ctx context.Context, topic string, userID int64, session string) error {
	key := watchKey(topic)
	val := strconv.FormatInt(userID, 10) + ":" + strconv.FormatInt(time.Now().Unix(), 10)
	for _, r := range h.kv.DoMulti(ctx,
		h.kv.B().Hset().Key(key).FieldValue().FieldValue(session, val).Build(),
		h.kv.B().Expire().Key(key).Seconds(int64(WatchFor.Seconds())).Build()) {
		if err := r.Error(); err != nil {
			return err
		}
	}
	return nil
}

// PublishWatchers sends an event to the tabs watching topic (and drops
// the ones gone quiet). No watcher: nothing is sent.
func (h *Hub) PublishWatchers(ctx context.Context, topic, typ string, data any) error {
	key := watchKey(topic)
	m, err := h.kv.Do(ctx, h.kv.B().Hgetall().Key(key).Build()).AsStrMap()
	if err != nil {
		return err
	}
	cutoff := time.Now().Add(-WatchFor).Unix()
	seen := map[int64]bool{}
	var users []int64
	var sessions, gone []string
	for session, v := range m {
		u, at, _ := strings.Cut(v, ":")
		uid, err1 := strconv.ParseInt(u, 10, 64)
		ts, err2 := strconv.ParseInt(at, 10, 64)
		if err1 != nil || err2 != nil || ts < cutoff {
			gone = append(gone, session)
			continue
		}
		sessions = append(sessions, session)
		if !seen[uid] {
			seen[uid] = true
			users = append(users, uid)
		}
	}
	if len(gone) > 0 {
		_ = h.kv.Do(ctx, h.kv.B().Hdel().Key(key).Field(gone...).Build()).Error()
	}
	if len(sessions) == 0 {
		return nil
	}
	return h.Publish(ctx, users, sessions, typ, data)
}
