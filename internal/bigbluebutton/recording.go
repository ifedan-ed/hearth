package bigbluebutton

// Recordings (docs/talk-meetings-plan.md, "Recording"). The organiser
// allows recording per meeting, which is part of how its room is made; a
// moderator starts and stops it in the provider's client, which shows
// everyone that the meeting is being recorded. After the meeting the
// provider makes its "video" format of it: one file with the slides, the
// cameras and the shared screen. The job asks for finished recordings of
// the rooms Hearth opened with recording allowed (there is no
// notification), saves each into its organiser's Files and deletes it on
// the provider. Its owner comes from Hearth's own receipt of the room.

import (
	"context"
	"encoding/xml"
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

// videoFile is what the provider's "video" format calls its file (the
// first of the formats in its video.yml).
const videoFile = "video-0.m4v"

// recorded is one published recording as the provider lists it. Names,
// participants and metadata are never decoded.
type recorded struct {
	ID        string   `xml:"recordID"`
	Room      string   `xml:"meetingID"`
	State     string   `xml:"state"`
	StartTime string   `xml:"startTime"`
	Formats   []format `xml:"playback>format"`
}

type format struct {
	Type string `xml:"type"`
	// URL holds a token when Scalelite protects the recording: never logged.
	URL string `xml:"url"`
}

// startedAt is when the recorded meeting began, or now when the provider
// says something unlikely.
func (r recorded) startedAt(now time.Time) time.Time {
	ms, err := strconv.ParseInt(r.StartTime, 10, 64)
	if at := time.UnixMilli(ms); err == nil && at.Before(now) && at.After(now.AddDate(0, 0, -30)) {
		return at
	}
	return now
}

// recordings lists the published videos of rooms.
func (c *Client) recordings(ctx context.Context, rooms []string) ([]recorded, error) {
	for _, room := range rooms {
		if !identifier(room) {
			return nil, errReply
		}
	}
	list, err := c.listRecordings(ctx, url.Values{"meetingID": {strings.Join(rooms, ",")}, "state": {"published"}})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(list, func(v recorded) bool {
		return v.State != "published" || !identifier(v.ID) || !slices.Contains(rooms, v.Room) ||
			!slices.ContainsFunc(v.Formats, func(f format) bool { return f.Type == "video" })
	}), nil
}

func (c *Client) listRecordings(ctx context.Context, q url.Values) ([]recorded, error) {
	raw, _, _, err := c.fetch(ctx, "getRecordings", q, 4<<20)
	if err != nil {
		return nil, err
	}
	var r struct {
		XMLName    xml.Name   `xml:"response"`
		Code       string     `xml:"returncode"`
		Recordings []recorded `xml:"recordings>recording"`
	}
	if xml.Unmarshal(raw, &r) != nil || r.Code != "SUCCESS" {
		return nil, errReply
	}
	return r.Recordings, nil
}

// download opens a recording's file. Its address is Hearth's own, from the
// recording's id, always on the configured server: one the provider names
// is not followed. Scalelite keeps its servers' recordings itself, at an
// address of its own, and may want a token first (openProtected).
func (c *Client) download(ctx context.Context, id string) (io.ReadCloser, int64, error) {
	if !identifier(id) {
		return nil, 0, errReply
	}
	res, err := c.file(ctx, "/playback/video/"+id+"/"+videoFile, nil)
	if err != nil {
		return nil, 0, err
	}
	if to, err := res.Location(); err == nil && to.EscapedPath() == "/video/"+id+"/"+videoFile {
		res.Body.Close()
		if res, err = c.file(ctx, to.EscapedPath(), nil); err != nil {
			return nil, 0, err
		}
		if res.StatusCode == http.StatusNotFound {
			res.Body.Close()
			if res, err = c.openProtected(ctx, id); err != nil {
				return nil, 0, err
			}
		}
	}
	return meetrec.Body(res, "BigBlueButton")
}

// file asks the configured server for a file, whose size only the job
// bounds: the client's own limit is for short answers.
func (c *Client) file(ctx context.Context, path string, cookie *http.Cookie) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.origin+path, nil)
	if err != nil {
		return nil, errReply
	}
	if cookie != nil {
		req.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
	}
	files := *c.http
	files.Timeout = 0
	res, err := files.Do(req)
	if err != nil {
		// The address can carry a token: report the failure without it.
		return nil, errors.New("BigBlueButton recording download failed")
	}
	return res, nil
}

// deleteRecording removes a recording from the provider. One already gone
// is a success.
func (c *Client) deleteRecording(ctx context.Context, id string) error {
	raw, _, _, err := c.fetch(ctx, "deleteRecordings", url.Values{"recordID": {id}}, 1<<20)
	if err != nil {
		return err
	}
	var r struct {
		XMLName xml.Name `xml:"response"`
		Code    string   `xml:"returncode"`
		Key     string   `xml:"messageKey"`
		Deleted string   `xml:"deleted"`
	}
	if xml.Unmarshal(raw, &r) != nil {
		return errReply
	}
	if r.Code == "SUCCESS" && r.Deleted == "true" || r.Code == "FAILED" && r.Key == "notFound" {
		return nil
	}
	return errors.New("BigBlueButton refused deleteRecordings")
}

// SetRecorder says whether the provider makes videos of recordings
// (BIGBLUEBUTTON_RECORDING). Without that organisers are not offered
// recording; meetings that already allow it keep their rooms, and
// recordings made are still fetched.
func (c *Client) SetRecorder(on bool) { c.recorder = on }

// Recorder says whether organisers may allow recording.
func (s *Service) Recorder() bool { return s != nil && s.client.recorder }

// Recordings is the minute job (meetrec.Job).
func (s *Service) Recordings(ctx context.Context, keep meetrec.Keeper, log *slog.Logger) error {
	return meetrec.Job{Q: s.q, Connection: s.ConnectionID(), Name: "bigbluebutton", Source: recorder{s}, Keep: keep, Log: log}.Run(ctx)
}

// recorder is the provider as a meetrec.Source.
type recorder struct{ s *Service }

func (r recorder) Look(ctx context.Context) error {
	rooms, err := r.s.q.BigBlueButtonRecordingRooms(ctx, r.s.ConnectionID())
	if err != nil {
		return err
	}
	// Some at a time: the rooms are in the request's address.
	for some := range slices.Chunk(rooms, 50) {
		list, err := r.s.client.recordings(ctx, some)
		if err != nil {
			return err
		}
		for _, v := range list {
			if err := r.s.q.BigBlueButtonRecordingFound(ctx, store.BigBlueButtonRecordingFoundParams{
				ConnectionID: r.s.ConnectionID(), RoomID: v.Room, RecordID: v.ID, RecordedAt: v.startedAt(time.Now()).UTC(),
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r recorder) Open(ctx context.Context, record, _ string) (io.ReadCloser, int64, error) {
	return r.s.client.download(ctx, record)
}

func (r recorder) Delete(ctx context.Context, record, _ string) error {
	return r.s.client.deleteRecording(ctx, record)
}
