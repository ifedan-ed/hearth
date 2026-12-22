package plugnmeet

// Recordings (docs/talk-meetings-plan.md, "Recording"). The organiser
// allows recording per meeting (Occurrence.Recorder, part of the room's
// policy); a moderator starts and stops it in the provider's client,
// which shows everyone that the meeting is being recorded. The provider's
// recorder makes an MP4, and when it is ready the provider sends a signed
// recording_proceeded notification. Hearth then downloads the file with a
// short-lived download token into the organiser's Files, tells them, and
// deletes it on the provider. The job also asks the provider about rooms
// that allow recording, so a lost notification only delays a recording.
// Only a room bound by this connection, whose policy allowed recording,
// can give a recording, and its owner comes from that binding.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
)

// MaxRecording bounds one download: about ten hours of the recorder's
// 720p. A larger file stays on the provider for its own clean-up.
const MaxRecording = 8 << 30

// recordingAttempts is how often a recording is tried before it is given
// up; with the waits below, about half a day.
const recordingAttempts = 8

// Recorded is one finished recording as the provider lists it. Its
// metadata (titles, participants) is never decoded.
type Recorded struct {
	ID      string   `json:"record_id"`
	Room    string   `json:"room_id"`
	Size    float32  `json:"file_size"` // in MB
	Created unixTime `json:"creation_time"`
}

// unixTime is a time in seconds. The provider's protocol writes 64-bit
// numbers as JSON strings; a plain number is read too.
type unixTime int64

func (t *unixTime) UnmarshalJSON(b []byte) error {
	n, err := strconv.ParseInt(strings.Trim(string(b), `"`), 10, 64)
	if err != nil {
		return err
	}
	*t = unixTime(n)
	return nil
}

// startedAt is when a recording started. The provider reports only when
// the file was ready, which for an hour's meeting is an hour later, but
// ends the recording's id with its start in milliseconds. An id without a
// likely time gives ready.
func startedAt(id string, ready time.Time) time.Time {
	ms, err := strconv.ParseInt(id[strings.LastIndexByte(id, '-')+1:], 10, 64)
	if at := time.UnixMilli(ms); err == nil && at.Before(ready.Add(time.Minute)) && at.After(ready.AddDate(0, 0, -7)) {
		return at
	}
	return ready
}

// recordings lists the finished recordings of rooms (at most 100).
func (c *Client) recordings(ctx context.Context, rooms []string) ([]Recorded, error) {
	r, err := c.call(ctx, "recording/fetch", object{"room_ids": rooms, "from": 0, "limit": 100, "order_by": "DESC"})
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return r.Result.Recordings, nil
}

// download opens a recording's bytes through a one-use download token.
// The token is in the path only, never logged or kept. The caller closes
// the body; size is the announced length (-1 when the reply is chunked),
// refused beyond MaxRecording, and the body never yields more than that.
func (c *Client) download(ctx context.Context, id string) (io.ReadCloser, int64, error) {
	r, err := c.call(ctx, "recording/getDownloadToken", object{"record_id": id})
	if err != nil {
		return nil, 0, err
	}
	if r.Token == "" {
		return nil, 0, errors.New("missing plugNmeet download token")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.origin+"/download/recording/"+url.PathEscape(r.Token), nil)
	if err != nil {
		return nil, 0, err
	}
	res, err := c.files.Do(req)
	if err != nil {
		// The URL carries the token: report the failure without it.
		return nil, 0, errors.New("plugNmeet recording download failed")
	}
	if res.StatusCode != http.StatusOK || res.ContentLength == 0 || res.ContentLength > MaxRecording {
		res.Body.Close()
		return nil, 0, fmt.Errorf("plugNmeet recording download refused (HTTP %d, %d bytes)", res.StatusCode, res.ContentLength)
	}
	return &capped{ReadCloser: res.Body, left: MaxRecording}, res.ContentLength, nil
}

// errTooLarge: a recording ran past MaxRecording.
var errTooLarge = errors.New("plugNmeet recording larger than allowed")

// capped fails a body that runs past its limit, so an unannounced length
// cannot fill the owner's Files beyond MaxRecording.
type capped struct {
	io.ReadCloser
	left int64
}

func (c *capped) Read(p []byte) (int, error) {
	if c.left <= 0 {
		if n, _ := c.ReadCloser.Read(make([]byte, 1)); n > 0 {
			return 0, errTooLarge
		}
		return 0, io.EOF
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.ReadCloser.Read(p)
	c.left -= int64(n)
	return n, err
}

// deleteRecording removes a recording from the provider. One already
// gone is a success: a repeated delete after a lost reply finds nothing.
func (c *Client) deleteRecording(ctx context.Context, id, room string) error {
	_, err := c.call(ctx, "recording/delete", object{"record_id": id})
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err == nil || ctx.Err() != nil {
		return err
	}
	left, check := c.recordings(ctx, []string{room})
	if check != nil || slices.ContainsFunc(left, func(r Recorded) bool { return r.ID == id }) {
		return err
	}
	return nil
}

// found records a recording the provider reported, ready at that time,
// for one of our rooms.
func (s *Service) found(ctx context.Context, room, id string, ready time.Time) error {
	if !validID(id) || !validID(room) {
		return errWebhook
	}
	_, err := s.q.PlugnmeetRecordingFound(ctx, store.PlugnmeetRecordingFoundParams{
		ConnectionID: s.connection, RoomID: room, RecordID: id, RecordedAt: startedAt(id, ready).UTC(),
	})
	return err
}

// SetRecorder says whether the provider has a recorder
// (PLUGNMEET_RECORDING). Without one, organisers are not offered
// recording; meetings that already allow it keep their rooms.
func (s *Service) SetRecorder(on bool) { s.recorder = on }

// Recorder says whether organisers may allow recording.
func (s *Service) Recorder() bool { return s != nil && s.recorder }

// Kept is a recording on its way to its organiser's Files.
type Kept struct {
	Owner      int64
	Meeting    *int64
	Title      string
	RecordedAt time.Time
	// Attempt counts the tries to save it, from 1.
	Attempt int
}

// Keeper writes a recording into the owner's Files and tells them
// (internal/app). Save gives the new file's id and name; Lost tells the
// owner a recording could not be saved.
type Keeper interface {
	Save(ctx context.Context, k Kept, body io.Reader, size int64) (file int64, name string, err error)
	Lost(ctx context.Context, k Kept)
}

// Recordings is the minute job: note recordings the provider has for
// rooms that allow recording, then save and delete what is due, one at a
// time. A failed step is logged and tried again later, and given up after
// recordingAttempts, leaving the file to the provider's own clean-up; only
// the database failing fails the job.
func (s *Service) Recordings(ctx context.Context, keep Keeper, log *slog.Logger) error {
	if err := s.lookForRecordings(ctx); err != nil {
		log.WarnContext(ctx, "plugnmeet: listing recordings", "err", err)
	}
	due, err := s.q.PlugnmeetRecordingsDue(ctx, s.connection)
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range due {
		if err := s.advance(ctx, keep, r); err != nil {
			// The record id is the provider's opaque name, not a secret.
			log.WarnContext(ctx, "plugnmeet: recording", "record", r.RecordID, "state", r.State, "attempt", r.Attempts, "err", err)
			errs = append(errs, s.retry(ctx, keep, r))
		}
	}
	return errors.Join(errs...)
}

// lookForRecordings asks the provider about the rooms allowing recording.
func (s *Service) lookForRecordings(ctx context.Context) error {
	rooms, err := s.q.PlugnmeetRecordingRooms(ctx, s.connection)
	if err != nil || len(rooms) == 0 {
		return err
	}
	list, err := s.client.recordings(ctx, rooms)
	if err != nil {
		return err
	}
	for _, r := range list {
		at := time.Now()
		if r.Created > 0 {
			at = time.Unix(int64(r.Created), 0)
		}
		// A room outside the list asked about is not taken from a reply.
		if slices.Contains(rooms, r.Room) {
			if err := s.found(ctx, r.Room, r.ID, at); err != nil {
				return err
			}
		}
	}
	return nil
}

// advance takes one recording a step: saved into Files, then removed
// from the provider.
func (s *Service) advance(ctx context.Context, keep Keeper, r store.PlugnmeetRecording) error {
	key := struct{ c, r string }{r.ConnectionID, r.RecordID}
	if r.State == "waiting" {
		body, size, err := s.client.download(ctx, r.RecordID)
		if err != nil {
			return err
		}
		k := Kept{Owner: r.OwnerID, Meeting: r.MeetingID, Title: r.Title, RecordedAt: r.RecordedAt, Attempt: int(r.Attempts)}
		file, name, err := keep.Save(ctx, k, body, size)
		body.Close()
		if err != nil {
			return err
		}
		if err := s.q.PlugnmeetRecordingSaved(ctx, store.PlugnmeetRecordingSavedParams{
			ConnectionID: key.c, RecordID: key.r, FileID: &file, FileName: name,
		}); err != nil {
			return err
		}
	}
	if err := s.client.deleteRecording(ctx, r.RecordID, r.RoomID); err != nil {
		return err
	}
	return s.q.PlugnmeetRecordingRemoved(ctx, store.PlugnmeetRecordingRemovedParams{ConnectionID: key.c, RecordID: key.r})
}

// retry schedules the next try: five minutes, doubling, at most six
// hours; after the last attempt a recording not yet saved is given up
// and its owner told.
func (s *Service) retry(ctx context.Context, keep Keeper, r store.PlugnmeetRecording) error {
	ctx = context.WithoutCancel(ctx)
	wait := min(5*time.Minute<<min(max(r.Attempts-1, 0), 10), 6*time.Hour)
	giveUp := r.Attempts >= recordingAttempts
	err := s.q.PlugnmeetRecordingRetry(ctx, store.PlugnmeetRecordingRetryParams{
		ConnectionID: r.ConnectionID, RecordID: r.RecordID, GiveUp: giveUp, Wait: wait.Seconds(),
	})
	if err == nil && giveUp && r.State == "waiting" {
		keep.Lost(ctx, Kept{Owner: r.OwnerID, Meeting: r.MeetingID, Title: r.Title, RecordedAt: r.RecordedAt})
	}
	return err
}

// Saved is one of a meeting's recordings in its organiser's Files.
type Saved struct {
	File       int64     `json:"file"`
	Name       string    `json:"name"`
	RecordedAt time.Time `json:"recordedAt"`
}

// MeetingRecordings lists a meeting's saved recordings for its owner.
func MeetingRecordings(ctx context.Context, q *store.Queries, meeting, owner int64) ([]Saved, error) {
	rows, err := q.PlugnmeetMeetingRecordings(ctx, store.PlugnmeetMeetingRecordingsParams{MeetingID: &meeting, OwnerID: owner})
	if err != nil {
		return nil, err
	}
	out := make([]Saved, 0, len(rows))
	for _, r := range rows {
		if r.FileID != nil {
			out = append(out, Saved{File: *r.FileID, Name: r.FileName, RecordedAt: r.RecordedAt})
		}
	}
	return out, nil
}
