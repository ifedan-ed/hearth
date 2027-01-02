package talkbots

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
	"hearth/internal/publink"
	"hearth/internal/talk"
)

// Slash commands in a Standard room: the web sends a message that starts
// with "/" to POST /talk/rooms/{room}/commands instead of into the room,
// so the command itself never stays in the chat; what it makes is
// written by the server.
//
//   - /poll Question? | A | B | C posts a poll (Poster "command",
//     "Poll"); members vote with the number emoji on it (PollEmoji), one
//     vote each, which the web counts.
//   - /remind me|here in 10m|at 15:00|tomorrow [at 9:30] <text>: at that
//     time, "here" posts the text into the room as "Reminder"; "me" puts
//     it under the person's bell (their Note to self is Encrypted, so the
//     server could not write there).
//
// Anything else is refused to the sender alone (the route's answer).

// PollEmoji are a poll's votes, option by option: keycap digits, then
// the keycap ten. The web reads the same list (web/src/screens/talk/bots).
var PollEmoji = []string{"1️⃣", "2️⃣", "3️⃣", "4️⃣", "5️⃣", "6️⃣", "7️⃣", "8️⃣", "9️⃣", "🔟"}

// RemindKind is the job that says a reminder when it is due.
const RemindKind = "talk.remind"

// Command is a command as the web sends it.
type Command struct {
	Text string `json:"text" minLength:"2" maxLength:"16000" doc:"The command as typed, starting with /"`
	// Thread: the thread it was typed in (0: the chat).
	Thread int64 `json:"thread,omitempty" minimum:"0"`
	// Zone: the person's time zone (an IANA name), for "at 15:00".
	Zone string `json:"zone,omitempty" maxLength:"64"`
}

// Said is a command's answer to the person who typed it.
type Said struct {
	// Said is a line for the sender alone ("Reminder set for ...").
	Said string `json:"said"`
	// Seq: the message the command posted, when it posted one now.
	Seq int64 `json:"seq,omitempty"`
	// At: when a reminder is due.
	At *time.Time `json:"at,omitempty"`
}

// Refusals of commands, said to the sender alone.
var (
	ErrUnknownCommand = fault.Invalid("talk_bad_command", "Unknown command. Try /poll or /remind")
	ErrBadPoll        = fault.Invalid("talk_bad_poll", "Write /poll Question? | Option | Option (2 to 10 options)")
	ErrBadRemind      = fault.Invalid("talk_bad_remind", "Write /remind me or here, then in 10m, at 15:00 or tomorrow, then the text")
	ErrRemindRange    = fault.Invalid("talk_bad_remind_time", "Choose a time from a minute to a year from now")
	ErrCommandsBusy   = fault.New(429, "talk_commands_busy", "Too many commands; try again in a minute")
)

// commandsPerMinute bounds one person's commands.
const commandsPerMinute = 20

// Person is who typed a command.
type Person struct {
	ID   int64
	Name string
}

// Run carries out a command typed in a Standard room by one of its
// members (the route checked membership).
func (s *Service) Run(ctx context.Context, p Person, room int64, c Command) (Said, error) {
	if err := s.standard(ctx, room); err != nil {
		return Said{}, err
	}
	ok, err := publink.NewLimiterOf(s.d.KV, "talkcmd", commandsPerMinute, time.Minute).Allow(ctx, strconv.FormatInt(p.ID, 10))
	if err != nil {
		s.d.Log.WarnContext(ctx, "talkbots: command limit not counted", "err", err)
	}
	if !ok {
		return Said{}, ErrCommandsBusy
	}
	name, rest, _ := strings.Cut(strings.TrimSpace(c.Text), " ")
	switch strings.ToLower(name) {
	case "/poll":
		q, opts, err := ParsePoll(rest)
		if err != nil {
			return Said{}, err
		}
		sent, err := s.d.Talk.Post(ctx, room, talk.Poster{Bot: "command", Name: "Poll"}, talk.KindMessage, c.Thread,
			map[string]any{"text": q, "poll": map[string]any{"question": q, "options": opts}, "by": p.ID})
		return Said{Said: "Poll posted", Seq: sent.Seq}, err
	case "/remind":
		return s.remind(ctx, p, room, c, rest)
	}
	return Said{}, ErrUnknownCommand
}

// ParsePoll reads "Question? | A | B": the question and 2 to 10 options,
// each at most 200 characters.
func ParsePoll(s string) (string, []string, error) {
	parts := strings.Split(s, "|")
	var opts []string
	for _, p := range parts[1:] {
		if p = strings.TrimSpace(p); p != "" {
			opts = append(opts, p)
		}
	}
	q := strings.TrimSpace(parts[0])
	if q == "" || utf8.RuneCountInString(q) > 500 || len(opts) < 2 || len(opts) > len(PollEmoji) {
		return "", nil, ErrBadPoll
	}
	for _, o := range opts {
		if utf8.RuneCountInString(o) > 200 {
			return "", nil, ErrBadPoll
		}
	}
	return q, opts, nil
}

// Forms of a reminder's time: "in 1h30m" (m, min, h, hr, d and their
// longer words), "at 15:00" or "at 3pm" (today, or tomorrow when that is
// past), "tomorrow" (at 9:00) or "tomorrow at 15:00".
var (
	remindIn       = regexp.MustCompile(`(?i)^in\s+((?:\d{1,4}\s*(?:minutes?|mins?|m|hours?|hrs?|h|days?|d)\s*)+)\s+(\S.*)$`)
	remindPart     = regexp.MustCompile(`(?i)(\d{1,4})\s*(minutes?|mins?|m|hours?|hrs?|h|days?|d)`)
	remindAt       = regexp.MustCompile(`(?i)^at\s+(\d{1,2})(?::(\d{2}))?\s*(am|pm)?\s+(\S.*)$`)
	remindTomorrow = regexp.MustCompile(`(?i)^tomorrow(?:\s+at\s+(\d{1,2})(?::(\d{2}))?\s*(am|pm)?)?\s+(\S.*)$`)
)

// ParseRemind reads "me|here <when> <text>" against now in loc: whether
// it is for the room, when it is due and its text.
func ParseRemind(s string, now time.Time, loc *time.Location) (here bool, at time.Time, text string, err error) {
	who, rest, _ := strings.Cut(strings.TrimSpace(s), " ")
	switch strings.ToLower(who) {
	case "here":
		here = true
	case "me":
	default:
		return false, time.Time{}, "", ErrBadRemind
	}
	rest = strings.TrimSpace(rest)
	now = now.In(loc)
	if m := remindIn.FindStringSubmatch(rest); m != nil {
		var d time.Duration
		for _, p := range remindPart.FindAllStringSubmatch(m[1], -1) {
			n, _ := strconv.Atoi(p[1])
			switch u := strings.ToLower(p[2]); {
			case strings.HasPrefix(u, "d"):
				d += time.Duration(n) * 24 * time.Hour
			case strings.HasPrefix(u, "h"):
				d += time.Duration(n) * time.Hour
			default:
				d += time.Duration(n) * time.Minute
			}
		}
		at, text = now.Add(d), m[2]
	} else if m := remindAt.FindStringSubmatch(rest); m != nil {
		day := now
		if at, err = clock(day, m[1], m[2], m[3]); err != nil {
			return false, time.Time{}, "", err
		}
		if !at.After(now) {
			at, _ = clock(day.AddDate(0, 0, 1), m[1], m[2], m[3])
		}
		text = m[4]
	} else if m := remindTomorrow.FindStringSubmatch(rest); m != nil {
		h := m[1]
		if h == "" {
			h = "9"
		}
		if at, err = clock(now.AddDate(0, 0, 1), h, m[2], m[3]); err != nil {
			return false, time.Time{}, "", err
		}
		text = m[4]
	} else {
		return false, time.Time{}, "", ErrBadRemind
	}
	text = strings.TrimSpace(text)
	if text == "" || utf8.RuneCountInString(text) > MaxText {
		return false, time.Time{}, "", ErrBadRemind
	}
	if at.Sub(now) < time.Minute || at.Sub(now) > 366*24*time.Hour {
		return false, time.Time{}, "", ErrRemindRange
	}
	return here, at, text, nil
}

// clock is a time of day on day's date, in day's zone.
func clock(day time.Time, hour, minute, ampm string) (time.Time, error) {
	h, _ := strconv.Atoi(hour)
	m := 0
	if minute != "" {
		m, _ = strconv.Atoi(minute)
	}
	switch strings.ToLower(ampm) {
	case "am", "pm":
		if h < 1 || h > 12 {
			return time.Time{}, ErrBadRemind
		}
		h %= 12
		if strings.EqualFold(ampm, "pm") {
			h += 12
		}
	}
	if h > 23 || m > 59 {
		return time.Time{}, ErrBadRemind
	}
	return time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, day.Location()), nil
}

// reminder is a reminder's job.
type reminder struct {
	Room   int64  `json:"room"`
	User   int64  `json:"user"`
	Here   bool   `json:"here"`
	Thread int64  `json:"thread,omitempty"`
	Text   string `json:"text"`
}

func (s *Service) remind(ctx context.Context, p Person, room int64, c Command, rest string) (Said, error) {
	loc := time.UTC
	if c.Zone != "" {
		if l, err := time.LoadLocation(c.Zone); err == nil {
			loc = l
		}
	}
	here, at, text, err := ParseRemind(rest, time.Now(), loc)
	if err != nil {
		return Said{}, err
	}
	key := "remind:" + strconv.FormatInt(room, 10) + ":" + strconv.FormatInt(p.ID, 10) + ":" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if _, err := s.d.Jobs.Enqueue(ctx, RemindKind, key, reminder{Room: room, User: p.ID, Here: here, Thread: c.Thread, Text: text}, at); err != nil {
		return Said{}, err
	}
	when := at.In(loc).Format("Mon 2 Jan 15:04")
	said := "Reminder set for " + when
	if here {
		said = "Reminder for this chat set for " + when
	}
	at = at.UTC()
	return Said{Said: said, At: &at}, nil
}

// RemindJob says a reminder that is due (the job's handler): into the
// room while the person who set it is still in it, or under their bell.
// A disabled account's is dropped.
func (s *Service) RemindJob(ctx context.Context, raw json.RawMessage) error {
	var r reminder
	if err := json.Unmarshal(raw, &r); err != nil {
		return jobs.Permanent(err)
	}
	if _, err := s.d.Talk.Authorize(ctx, r.User, r.Room); err != nil {
		if _, ok := fault.As(err); ok {
			// They left the room, or it is gone: the reminder goes with it.
			return nil
		}
		return err
	}
	// Disabling an account leaves its memberships in place.
	u, err := store.New(s.d.Pool).GetUser(ctx, r.User)
	if db.NotFound(err) || err == nil && u.DisabledAt != nil {
		return nil
	}
	if err != nil {
		return err
	}
	if !r.Here {
		subject := "Reminder: " + r.Text
		if utf8.RuneCountInString(subject) > 200 {
			subject = string([]rune(subject)[:199]) + "…"
		}
		announce, err := s.d.Notify.Notify(ctx, nil, r.User, "talk", subject, "/talk/r/"+strconv.FormatInt(r.Room, 10))
		if err != nil {
			return err
		}
		announce()
		return nil
	}
	_, err = s.d.Talk.Post(ctx, r.Room, talk.Poster{Bot: "command", Name: "Reminder"}, talk.KindMessage, r.Thread, map[string]any{"text": r.Text, "by": r.User})
	if _, ok := fault.As(err); ok {
		return jobs.Permanent(err)
	}
	return err
}
