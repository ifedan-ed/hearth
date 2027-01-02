package app

// Where a meeting's recording lands (internal/meetrec): the organiser's Files, in a folder Recordings at the top,
// as "<meeting title> <date and time>.mp4", written as the organiser
// through files.Service (quota, virus scan, index). A notification links
// the file; one that could not be saved is said too.

import (
	"context"
	"errors"
	"io"
	"path"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/meetrec"
	"hearth/internal/notifications"
	"hearth/internal/pim"
	"hearth/internal/shares"
)

// recordingsFolder is the folder recordings are saved in.
const recordingsFolder = "/Recordings"

// recordingKeeper is meetrec.Keeper over Files and the notifications.
type recordingKeeper struct{ a *App }

// owner is the organiser as Files knows them.
func (k recordingKeeper) owner(ctx context.Context, id int64) (files.User, error) {
	u, err := store.New(k.a.Pool).GetUser(ctx, id)
	if err != nil {
		return files.User{}, err
	}
	return files.User{ID: u.ID, Username: u.Username, Guest: u.Kind == "guest"}, nil
}

// Save writes the recording, after checking there is room for one of
// known size, so a full quota fails before the download rather than
// after; Files counts one of unknown size (-1) as it is written.
func (k recordingKeeper) Save(ctx context.Context, r meetrec.Kept, body io.Reader, size int64) (int64, string, error) {
	id, name, err := k.save(ctx, r, body, size)
	// Said once, at the first try, while there is still time to make room:
	// Lost, half a day later, would be the first word of it otherwise.
	if errors.Is(err, files.ErrQuota) && r.Attempt == 1 {
		k.tell(ctx, r.Owner, "Not enough storage to save the recording of "+meetingTitle(r.Title)+". Free some space and Hearth saves it at a later try", "/files")
	}
	return id, name, err
}

func (k recordingKeeper) save(ctx context.Context, r meetrec.Kept, body io.Reader, size int64) (int64, string, error) {
	u, err := k.owner(ctx, r.Owner)
	if err != nil {
		return 0, "", err
	}
	if _, err := k.a.Files.Mkdir(ctx, u, recordingsFolder); err != nil && !errors.Is(err, files.ErrExists) {
		return 0, "", err
	}
	room, err := k.a.Files.RoomIn(ctx, u, recordingsFolder)
	if err != nil {
		return 0, "", err
	}
	if room >= 0 && room < size {
		return 0, "", files.ErrQuota
	}
	name, err := k.a.Files.FreeName(ctx, u, recordingsFolder, recordingName(r, k.zone(ctx, r)))
	if err != nil {
		return 0, "", err
	}
	done, err := k.a.Files.WriteEntry(ctx, u, path.Join(recordingsFolder, name), body, size, files.WriteOptions{IfNoneMatch: "*"})
	if err != nil {
		return 0, "", err
	}
	k.tell(ctx, r.Owner, "Recording saved: "+name, "/files/id/"+strconv.FormatInt(done.Node.ID, 10))
	return done.Node.ID, name, nil
}

// Lost tells the organiser a recording could not be saved.
func (k recordingKeeper) Lost(ctx context.Context, r meetrec.Kept) {
	k.tell(ctx, r.Owner, "A recording of "+meetingTitle(r.Title)+" could not be saved", "/files")
}

// tell notifies the organiser (best effort: the file is saved either way).
func (k recordingKeeper) tell(ctx context.Context, owner int64, subject, link string) {
	var announce func()
	err := db.InTx(ctx, k.a.Pool, func(q *store.Queries) error {
		var err error
		announce, err = k.a.notes.Notify(ctx, q, owner, notifications.KindFiles, subject, link)
		return err
	})
	if err != nil {
		k.a.Log.WarnContext(ctx, "plugnmeet: recording notification", "err", err)
		return
	}
	if announce != nil {
		announce()
	}
}

// zone is the organiser's time zone: the one in their settings, else the
// calendar event's, else UTC.
func (k recordingKeeper) zone(ctx context.Context, r meetrec.Kept) *time.Location {
	q := store.New(k.a.Pool)
	if u, err := q.GetUser(ctx, r.Owner); err == nil {
		if l := pim.LoadZone(u.Timezone); l != nil {
			return l
		}
	}
	if r.Meeting != nil {
		if data, err := q.TalkMeetingEventData(ctx, *r.Meeting); err == nil {
			if l := pim.EventZone(data); l != nil {
				return l
			}
		}
	}
	return time.UTC
}

// recordingName is "<title> 2026-12-22 14.05.mp4", when the recording
// started in the zone given, the title cut and cleared of characters a
// file name cannot hold.
func recordingName(r meetrec.Kept, zone *time.Location) string {
	title := strings.Map(func(c rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, c) || c < ' ' {
			return ' '
		}
		return c
	}, meetingTitle(r.Title))
	title = strings.Join(strings.Fields(title), " ")
	// Files counts a name in bytes, of which a letter may have four.
	rs := []rune(title)
	for len(rs) > 80 || len(string(rs)) > 200 {
		rs = rs[:len(rs)-1]
	}
	title = strings.TrimSpace(string(rs))
	return title + " " + r.RecordedAt.In(zone).Format("2006-01-02 15.04") + ".mp4"
}

// meetingTitle is a meeting's title, or "Meeting" for one without.
func meetingTitle(t string) string {
	if strings.TrimSpace(t) == "" {
		return "Meeting"
	}
	return strings.TrimSpace(t)
}

// RunMeetingRecordings is the minute job's handler (and the tests' way
// to run it), bounded below the claim's 45 minutes by
// recordingsJobTimeout so a recording is never worked on twice at once.
func (a *App) RunMeetingRecordings(ctx context.Context) error {
	return a.PlugNmeet.Recordings(ctx, recordingKeeper{a}, a.Log)
}

// callRecordingKeeper keeps the recordings of Talk's own calls: one made in
// a chat is also shared with the chat's people, who may view it, and
// linked in a message there.
type callRecordingKeeper struct{ recordingKeeper }

func (k callRecordingKeeper) Save(ctx context.Context, r meetrec.Kept, body io.Reader, size int64) (int64, string, error) {
	id, name, err := k.recordingKeeper.Save(ctx, r, body, size)
	if err != nil || r.Room == "" {
		return id, name, err
	}
	// The file is saved: whatever fails from here on must not have it
	// saved a second time.
	if err := k.post(ctx, r, id, name); err != nil {
		k.a.Log.WarnContext(ctx, "talk: recording not linked in its chat", "room", r.Room, "err", err)
	}
	return id, name, nil
}

// post shares a saved recording with the chat's people and says so there.
func (k callRecordingKeeper) post(ctx context.Context, r meetrec.Kept, file int64, name string) error {
	room, err := strconv.ParseInt(r.Room, 10, 64)
	if err != nil {
		return err
	}
	u, err := k.owner(ctx, r.Owner)
	if err != nil {
		return err
	}
	q := store.New(k.a.Pool)
	ids, err := q.TalkMemberIDs(ctx, room)
	if err != nil {
		return err
	}
	members, err := q.TalkPeople(ctx, ids)
	if err != nil {
		return err
	}
	at, view := path.Join(recordingsFolder, name), files.PermRead
	for _, m := range members {
		// People of other servers read the file's name (talk farOut).
		if m.ID == r.Owner || m.Kind == "remote" {
			continue
		}
		_, err := k.a.Shares.Create(ctx, u, shares.Request{Path: at, Type: shares.TypeUser, WithID: m.ID, Permissions: &view, ExpectedFileID: &file})
		if err != nil {
			k.a.Log.WarnContext(ctx, "talk: recording not shared", "user", m.ID, "err", err)
		}
	}
	return k.a.Talk.RecordingMessage(ctx, room, r.Owner, file, name, at)
}

// RunCallRecordings is the minute job of Talk's own recordings.
func (a *App) RunCallRecordings(ctx context.Context) error {
	return a.Talk.Recordings(ctx, callRecordingKeeper{recordingKeeper{a}}, a.Log)
}

// recordingsJobTimeout bounds one run: two downloads of MaxRecording at a
// modest speed.
const recordingsJobTimeout = 30 * time.Minute
