package talk

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/kv"
)

// Until the first LiveKit join, keep the admitted attempts separately
// from people and joined. A ticket does not mean someone connected.
// The starter alone cannot tell us who is still trying to get in.
func meetingCallPending(c store.TalkCall) bool {
	return c.EndedAt == nil && len(c.People) == 0 && len(c.Joined) == 0
}

// Only an accepted ticket can release its place. Retries of one join
// hold one place, as do clients without an attempt id per identity.
// Only the creator may start the set. After expiry, a Valkey restart
// or too many pending joins, let the sweep decide with the real roster.
// The sweep checks empty rooms after a minute. Keep the set for two,
// with no extension on retries. It contains no names or tokens.
var meetingTicket = valkey.NewLuaScript(`
if ARGV[1] == 'leave' then
    if redis.call('SREM', KEYS[1], ARGV[2]) == 1 and redis.call('SCARD', KEYS[1]) == 0 then return 1 end
elseif ARGV[1] == 'start' then
    redis.call('SADD', KEYS[1], ARGV[2])
    redis.call('EXPIRE', KEYS[1], 120)
elseif redis.call('EXISTS', KEYS[1]) == 1 then
    if redis.call('SADD', KEYS[1], ARGV[2]) == 1 and redis.call('SCARD', KEYS[1]) > 1024 then
        redis.call('DEL', KEYS[1])
    end
end
return 0
`)

// Hold the call row through the change to its ticket set. A join racing
// the last cancellation either has a place before the decision or finds
// no call and starts a fresh one. A webhook getting there first takes
// the call out of this path altogether.
func (s *Service) pendingMeetingCall(ctx context.Context, room int64, v Visitor, leaving int64, start *store.TalkStartCallParams) (store.TalkCall, error) {
	var row store.TalkCall
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		var err error
		action := "join"
		if start != nil {
			row, err = q.TalkStartCall(ctx, *start)
			if err == nil {
				action = "start"
			} else if !db.NotFound(err) {
				return err
			}
		}
		if action != "start" {
			row, err = q.TalkLiveCallForUpdate(ctx, room)
			if start != nil && db.NotFound(err) {
				// The conflicting call was cancelled between the insert
				// and the lock. Reuse this start's notice once.
				row, err = q.TalkStartCall(ctx, *start)
				action = "start"
			}
			if err != nil {
				return err
			}
		}
		if leaving != 0 {
			if row.ID != leaving {
				return pgx.ErrNoRows // the old call ended before the lock
			}
			action = "leave"
		}
		if !meetingCallPending(row) {
			return nil
		}
		short, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		key := kv.Prefix + "talk:meeting:pending:" + itoa(row.ID)
		// A legacy leave names only the visitor's legacy place. It
		// must never act as a wildcard over their newer tabs.
		ticket := itoa(v.identity())
		if v.Attempt != "" {
			ticket += ":" + v.Attempt
		}
		last, err := meetingTicket.Exec(short, s.d.KV, []string{key}, []string{action, ticket}).AsInt64()
		if err != nil || last == 0 {
			return err
		}
		row, err = q.TalkCallEnded(ctx, row.ID)
		return err
	})
	return row, err
}
