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
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/meetrec"
)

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
// the body (meetrec.Body).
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
	return meetrec.Body(res, "plugNmeet")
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

// Recordings is the minute job (meetrec.Job).
func (s *Service) Recordings(ctx context.Context, keep meetrec.Keeper, log *slog.Logger) error {
	return meetrec.Job{Q: s.q, Connection: s.connection, Name: "plugnmeet", Source: recorder{s}, Keep: keep, Log: log}.Run(ctx)
}

// recorder is the provider as a meetrec.Source.
type recorder struct{ s *Service }

func (r recorder) Look(ctx context.Context) error { return r.s.lookForRecordings(ctx) }

func (r recorder) Open(ctx context.Context, record, _ string) (io.ReadCloser, int64, error) {
	return r.s.client.download(ctx, record)
}

func (r recorder) Delete(ctx context.Context, record, room string) error {
	return r.s.client.deleteRecording(ctx, record, room)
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
