package quota

import (
	"context"
	"strconv"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// How long a person's meetings may last (migration 00310). An admin sets
// it for the site (Administration > Meetings), a group or a person, and
// Resolve's rule picks among them as it does for storage, in minutes
// instead of bytes. The organiser's limit holds for the whole meeting,
// whoever else is in it.
//
// It is read where a meeting is planned (CheckMeeting: Calendar and
// booking pages), and where one goes on: Talk ends a call that has run
// for the limit (internal/talk meetings.go) and BigBlueButton is told it
// as the room is made. Interviews keep the times of their day.

// MaxMeetingMinutes bounds the setting: a year.
const MaxMeetingMinutes = 525600

// ReadMeetings is Read for how long people's meetings may last.
func ReadMeetings(ctx context.Context, q *store.Queries, ids ...int64) (map[int64]Inputs, error) {
	if len(ids) == 0 {
		return map[int64]Inputs{}, nil
	}
	rows, err := q.MeetingLimitInputs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]Inputs, len(rows))
	for _, r := range rows {
		out[r.ID] = inputsOf(store.QuotaInputsRow(r))
	}
	return out, nil
}

// Longest is how long a meeting may last by these settings; 0: no limit.
func Longest(in Inputs) time.Duration {
	return time.Duration(max(Resolve(in).Limit, 0)) * time.Minute
}

// LongestMeeting is how long owner's meetings may last; 0: no limit.
func LongestMeeting(ctx context.Context, q *store.Queries, owner int64) (time.Duration, error) {
	all, err := ReadMeetings(ctx, q, owner)
	return Longest(all[owner]), err
}

// CheckMeeting refuses a meeting of owner's that is planned for longer
// than their limit.
func CheckMeeting(ctx context.Context, q *store.Queries, owner int64, start, end time.Time) error {
	longest, err := LongestMeeting(ctx, q, owner)
	if err != nil || longest == 0 || end.Sub(start) <= longest {
		return err
	}
	return TooLong(longest)
}

// TooLong is the refusal of a meeting longer than longest.
func TooLong(longest time.Duration) error {
	return fault.Invalid("meeting_too_long", "Meetings can last at most "+lengthText(longest)+". Choose a shorter time")
}

// lengthText is a length in words: "1 hour 30 minutes".
func lengthText(d time.Duration) string {
	count := func(n int, one string) string {
		if n == 1 {
			return "1 " + one
		}
		return strconv.Itoa(n) + " " + one + "s"
	}
	h, m := int(d/time.Hour), int(d%time.Hour/time.Minute)
	switch {
	case h == 0:
		return count(m, "minute")
	case m == 0:
		return count(h, "hour")
	}
	return count(h, "hour") + " " + count(m, "minute")
}
