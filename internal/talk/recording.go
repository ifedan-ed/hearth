package talk

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/meetrec"
)

// Recording a call (docs/decisions.md, "Recording Talk's calls"). A host
// starts it; LiveKit's recorder (Egress) opens Hearth's own page of the
// call (RecorderPage) in its browser and records what that shows and
// plays, as one more participant nobody sees. It writes the video in a
// folder Hearth shares with it. The minute job finds the finished video
// there and saves it as every meeting service's recordings are saved
// (internal/meetrec): in the Files of the meeting's organiser, or of
// whoever started it in a chat.
//
// Everyone in the call sees that it is recorded from LiveKit itself, which
// marks a room its recorder is in. The end of the call closes the LiveKit
// room, and that ends the recording.
//
// Only the call's main room is recorded. A call in an Encrypted chat never
// is: its media key is in a notice the server cannot read.

// Recorder is LiveKit's recorder as this server is set up with it.
type Recorder struct {
	// Dir is the folder it writes in, at the same path here and there
	// (CALLS_RECORDINGS_DIR).
	Dir string
	// Max is how many calls are recorded at the same time
	// (CALLS_RECORDINGS_MAX).
	Max int
}

// RecorderPage is the address of the page the recorder records.
const RecorderPage = "/recorder"

// RecordingsKind is the minute job (Recordings), RecordingsForgetKind the
// hourly one (ForgetRecordings).
const (
	RecordingsKind       = "talk.recordings"
	RecordingsForgetKind = "talk.recordings_forget"
)

// recordingsConnection names Talk's rows among the meeting services'
// recordings (plugnmeet_recordings.connection_id).
const recordingsConnection = "talk"

// keyTopic is the data channel topic that tells the recorder's page the
// call has a new media key.
const keyTopic = "hearth.key"

// Refusals.
var (
	ErrRecordingOff = fault.New(404, "talk_recording_off", "Recording is not set up on this server")
	ErrRecordSealed = fault.Invalid("talk_recording_encrypted", "A call in an Encrypted chat cannot be recorded")
	ErrRecorderBusy = fault.Conflict("talk_recorder_busy", "Other calls are being recorded. Try again when one has ended")
	ErrRecorderAway = fault.New(503, "talk_recorder_away", "The recorder is not answering. Try again in a moment")
	errNotRecorder  = errors.New("talk: not the recorder's token")
)

// recordingOf is what a recording of a call would be made with, from the
// person's place in it (CallSide).
type recordingOf struct {
	// may: the person may start and stop one (a chat's owner, either person
	// of a direct chat, a meeting's hosts).
	may bool
	// sealed: an Encrypted chat's call.
	sealed bool
	// owner is whose Files it goes to.
	owner   int64
	chat    *int64
	meeting *int64
	title   string
}

// CallRecording says whether the person asking may record the call.
type CallRecording struct {
	Can bool `json:"can" doc:"The one asking may start and stop a recording"`
}

// RecorderOn says whether calls can be recorded on this server.
func (s *Service) RecorderOn() bool { return s.d.LiveKit != nil && s.d.Recorder != nil }

// recordable says why the person may not record the call (nil: they may).
func (s *Service) recordable(ctx context.Context, side CallSide) error {
	switch {
	case !s.RecorderOn() || side.call.HostCall != nil:
		return ErrRecordingOff
	case side.rec.sealed:
		return ErrRecordSealed
	case !side.rec.may:
		return ErrNotHost
	}
	// A guest account has no Files of its own for the video.
	u, err := store.New(s.d.Pool).GetUser(ctx, side.rec.owner)
	if err != nil {
		return err
	}
	if u.Kind == "guest" {
		return ErrNotHost
	}
	return nil
}

// RecordingFor says whether the person may record the call they are in.
func (s *Service) RecordingFor(ctx context.Context, side CallSide) (CallRecording, error) {
	err := s.recordable(ctx, side)
	if _, refused := fault.As(err); refused {
		return CallRecording{}, nil
	}
	return CallRecording{Can: err == nil}, err
}

// StartRecording records the call from now on. One already going on is
// left as it is.
func (s *Service) StartRecording(ctx context.Context, side CallSide) error {
	if err := s.recordable(ctx, side); err != nil {
		return err
	}
	title := side.rec.title
	if title == "" && side.direct {
		title = s.directTitle(ctx, *side.rec.chat)
	}
	var id int64
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		if err := q.TalkRecordingLock(ctx); err != nil {
			return err
		}
		if _, err := q.TalkRecordingOn(ctx, side.call.ID); err == nil || !db.NotFound(err) {
			return err
		}
		n, err := q.TalkRecordingsOn(ctx)
		if err != nil {
			return err
		}
		if n >= int64(s.d.Recorder.Max) {
			return ErrRecorderBusy
		}
		id, err = q.TalkRecordingStart(ctx, store.TalkRecordingStartParams{CallID: side.call.ID, ChatID: side.rec.chat,
			MeetingID: side.rec.meeting, OwnerID: side.rec.owner, Title: title})
		return err
	})
	if err != nil || id == 0 {
		return err
	}
	// Whether the recorder took it is noted even if the person's page goes.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	q := store.New(s.d.Pool)
	egress, err := s.d.LiveKit.startEgress(ctx, side.call.ID, s.d.Origin+RecorderPage, s.d.Recorder.file(id))
	if err != nil {
		s.d.Log.WarnContext(ctx, "talk: recording not started", "call", side.call.ID, "err", err)
		if err := q.TalkRecordingDrop(ctx, id); err != nil {
			return err
		}
		return ErrRecorderAway
	}
	if err := q.TalkRecordingStarted(ctx, store.TalkRecordingStartedParams{ID: id, EgressID: egress}); err != nil {
		return err
	}
	// Said in the chat too: the apps' call screens show no sign of it. A
	// meeting's own chat never passes the server (meetings.go), so there
	// the host's page says it.
	if side.rec.chat != nil {
		if _, err := s.Post(ctx, *side.rec.chat, recordingPoster, KindMessage, 0, map[string]any{"text": side.name + " started recording the call"}); err != nil {
			s.d.Log.WarnContext(ctx, "talk: recording not said in its chat", "call", side.call.ID, "err", err)
		}
	}
	return nil
}

// StopRecording ends the call's recording; none is no error. The job
// stops the recorder again if it did not hear.
func (s *Service) StopRecording(ctx context.Context, side CallSide) error {
	if err := s.recordable(ctx, side); err != nil {
		return err
	}
	r, err := store.New(s.d.Pool).TalkRecordingStop(ctx, side.call.ID)
	if db.NotFound(err) || err == nil && r.EgressID == "" {
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.d.LiveKit.stopEgress(ctx, r.EgressID); err != nil {
		s.d.Log.WarnContext(ctx, "talk: recorder not stopped", "call", side.call.ID, "err", err)
	}
	return nil
}

// directTitle names a direct chat for both people in it ("Ada and Ben").
func (s *Service) directTitle(ctx context.Context, room int64) string {
	q := store.New(s.d.Pool)
	ids, err := q.TalkMemberIDs(ctx, room)
	if err != nil {
		return "Call"
	}
	people, err := q.TalkPeople(ctx, ids)
	if err != nil || len(people) == 0 {
		return "Call"
	}
	names := make([]string, len(people))
	for i, p := range people {
		names[i] = displayName(p.DisplayName, p.Username)
	}
	return strings.Join(names, " and ")
}

// file is where the recorder writes a recording.
func (r *Recorder) file(id int64) string {
	return filepath.Join(r.Dir, "talk-"+strconv.FormatInt(id, 10)+".mp4")
}

// RecorderCall is what the recorder's page joins the call with: beside
// LiveKit's address, the media key of a chat's call with its place in
// LiveKit's key ring ("": a meeting's call has no frame encryption).
type RecorderCall struct {
	Call Call   `json:"call"`
	URL  string `json:"url"`
	Key  string `json:"key,omitempty"`
	N    int    `json:"n"`
}

// RecorderJoin gives the recorder's page its call. token is the one the
// recorder made for the page, signed with LiveKit's secret and naming the
// room; nobody else holds one that says recorder.
func (s *Service) RecorderJoin(ctx context.Context, token string) (RecorderCall, error) {
	if !s.RecorderOn() {
		return RecorderCall{}, ErrRecordingOff
	}
	id, err := s.d.LiveKit.recorderIn(token)
	if err != nil {
		return RecorderCall{}, fault.Unauthorized
	}
	q := store.New(s.d.Pool)
	r, err := q.TalkRecordingOn(ctx, id)
	if err != nil {
		return RecorderCall{}, orNoCall(err)
	}
	c, err := q.TalkCall(ctx, id)
	if err != nil {
		return RecorderCall{}, orNoCall(err)
	}
	if c.EndedAt != nil {
		return RecorderCall{}, ErrNoCall
	}
	out := RecorderCall{Call: callOf(c), URL: s.d.LiveKit.URL}
	if r.ChatID == nil {
		return out, nil
	}
	body, err := q.TalkCallNoticeBody(ctx, store.TalkCallNoticeBodyParams{RoomID: c.RoomID, Seq: c.KeySeq})
	if err != nil {
		return RecorderCall{}, orNoCall(err)
	}
	var notice struct {
		Key string `json:"key"`
		N   int    `json:"n"`
	}
	if p, ok := ParsePlain(body); !ok || json.Unmarshal(p.Payload, &notice) != nil || notice.Key == "" {
		return RecorderCall{}, ErrNoCall
	}
	out.Key, out.N = notice.Key, notice.N
	return out, nil
}

// tellRecorder has the recorder's page of a call fetch its new media key.
func (s *Service) tellRecorder(ctx context.Context, c Call) {
	if !s.RecorderOn() {
		return
	}
	r, err := store.New(s.d.Pool).TalkRecordingOn(ctx, c.ID)
	if err == nil && r.EgressID != "" {
		err = s.d.LiveKit.sendKeyTo(ctx, c.ID, r.EgressID)
	}
	if err != nil && !db.NotFound(err) {
		s.d.Log.WarnContext(ctx, "talk: the recorder was not told of a new key", "call", c.ID, "err", err)
	}
}

// Recordings is the minute job: it finds the videos the recorder has
// finished and hands them to keep (meetrec.Job).
func (s *Service) Recordings(ctx context.Context, keep meetrec.Keeper, log *slog.Logger) error {
	return meetrec.Job{Q: store.New(s.d.Pool), Connection: recordingsConnection, Name: "talk", Source: recordings{s, keep}, Keep: keep, Log: log}.Run(ctx)
}

// ForgetRecordings drops the rows with nothing left to do.
func (s *Service) ForgetRecordings(ctx context.Context) error {
	q := store.New(s.d.Pool)
	return errors.Join(q.TalkForgetRecordings(ctx), q.PlugnmeetForgetRecordings(ctx))
}

// recordings is the recorder as a meetrec.Source.
type recordings struct {
	s    *Service
	keep meetrec.Keeper
}

// neverTaken is when a recording the recorder has not answered for is
// given up: StartRecording waits no longer than half a minute for it.
const neverTaken = 2 * time.Minute

// Look asks the recorder about each recording not finished. One it is
// done with goes on to Files; one without a video is told to its owner.
// One going on after its call or a host stopped it is stopped again.
func (r recordings) Look(ctx context.Context) error {
	q := store.New(r.s.d.Pool)
	open, err := q.TalkRecordingsOpen(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, o := range open {
		rec := o.TalkRecording
		if rec.EgressID == "" {
			if time.Since(rec.StartedAt) > neverTaken {
				errs = append(errs, q.TalkRecordingDrop(ctx, rec.ID))
			}
			continue
		}
		going, err := r.s.d.LiveKit.recording(ctx, rec.EgressID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if going {
			if o.Over {
				errs = append(errs, r.s.d.LiveKit.stopEgress(ctx, rec.EgressID))
			}
			continue
		}
		if at, err := os.Stat(r.s.d.Recorder.file(rec.ID)); err == nil && at.Size() > 0 {
			errs = append(errs, q.TalkRecordingFound(ctx, rec.ID))
			continue
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		if err := q.TalkRecordingDone(ctx, rec.ID); err != nil {
			errs = append(errs, err)
			continue
		}
		r.keep.Lost(ctx, meetrec.Kept{Owner: rec.OwnerID, Meeting: rec.MeetingID, Title: rec.Title, RecordedAt: rec.StartedAt})
	}
	return errors.Join(errs...)
}

func (r recordings) path(record string) (string, error) {
	id, err := strconv.ParseInt(record, 10, 64)
	if err != nil {
		return "", errors.New("talk: not a recording's id")
	}
	return r.s.d.Recorder.file(id), nil
}

func (r recordings) Open(_ context.Context, record, _ string) (io.ReadCloser, int64, error) {
	p, err := r.path(record)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, 0, err
	}
	at, err := f.Stat()
	if err != nil || at.Size() > meetrec.MaxRecording {
		f.Close()
		return nil, 0, errors.Join(err, errors.New("talk: recording not readable or too large"))
	}
	return f, at.Size(), nil
}

func (r recordings) Delete(_ context.Context, record, _ string) error {
	p, err := r.path(record)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// recordingPoster is who a chat's messages about a recording are from.
var recordingPoster = Poster{Bot: "recording", Name: "Recording"}

// RecordingMessage posts a saved recording in the chat it was made in, as
// a card everyone the file was shared with opens it from.
func (s *Service) RecordingMessage(ctx context.Context, room, owner, file int64, name, path string) error {
	_, err := s.Post(ctx, room, recordingPoster, KindMessage, 0, map[string]any{
		"card": map[string]any{"kind": "file", "title": name, "url": "/files/id/" + strconv.FormatInt(file, 10),
			"file": file, "mime": "video/mp4", "path": path, "by": owner},
	})
	return err
}

// recorderIn reads the call from a token LiveKit's recorder made for its
// page: signed with the key pair, for the recorder itself, naming the
// main room of one of Hearth's calls.
func (l *LiveKit) recorderIn(token string) (int64, error) {
	var c lkClaims
	if _, err := jwt.ParseWithClaims(token, &c, func(*jwt.Token) (any, error) { return []byte(l.Secret), nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(l.Key), jwt.WithLeeway(30*time.Second), jwt.WithExpirationRequired()); err != nil {
		return 0, errNotRecorder
	}
	if c.Video == nil || !c.Video.Recorder {
		return 0, errNotRecorder
	}
	id, n, ok := callOfRoom(c.Video.Room)
	if !ok || n != 0 {
		return 0, errNotRecorder
	}
	return id, nil
}

// egress calls one method of LiveKit's Egress service.
func (l *LiveKit) egress(ctx context.Context, method string, in any) ([]byte, error) {
	return l.call(ctx, "livekit.Egress/"+method, lkClaims{Video: &videoGrant{RoomRecord: true}}, in)
}

// startEgress has the recorder record a call's main room from Hearth's
// page into file, and gives its id for the recording.
func (l *LiveKit) startEgress(ctx context.Context, call int64, page, file string) (string, error) {
	body, err := l.egress(ctx, "StartEgress", map[string]any{
		"room_name": roomName(call),
		"template":  map[string]any{"layout": "speaker", "custom_base_url": page},
		"preset":    "H264_720P_30",
		"outputs":   []any{map[string]any{"file": map[string]any{"file_type": "MP4", "filepath": file, "disable_manifest": true}}},
	})
	if err != nil {
		return "", err
	}
	var out struct {
		ID string `json:"egress_id"`
	}
	if json.Unmarshal(body, &out) != nil || out.ID == "" {
		return "", errors.New("livekit: StartEgress: no recording in the answer")
	}
	return out.ID, nil
}

// stopEgress ends a recording; one already over is no error to act on.
func (l *LiveKit) stopEgress(ctx context.Context, egress string) error {
	_, err := l.egress(ctx, "StopEgress", map[string]string{"egress_id": egress})
	return err
}

// recording says whether the recorder still works on a recording. One
// LiveKit no longer knows is over.
func (l *LiveKit) recording(ctx context.Context, egress string) (bool, error) {
	body, err := l.egress(ctx, "ListEgress", map[string]string{"egress_id": egress})
	if err != nil || body == nil {
		return false, err
	}
	var out struct {
		Items []struct {
			Status string `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return false, fmt.Errorf("livekit: ListEgress: %w", err)
	}
	for _, i := range out.Items {
		switch i.Status {
		case "", "EGRESS_STARTING", "EGRESS_ACTIVE", "EGRESS_ENDING":
			return true, nil
		}
	}
	return false, nil
}

// sendKeyTo tells the recorder's page alone that the call has a new key
// (keyTopic); the page asks Hearth for it.
func (l *LiveKit) sendKeyTo(ctx context.Context, call int64, recorder string) error {
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	room := roomName(call)
	_, err := l.twirp(ctx, "SendData", room, map[string]any{"room": room, "data": []byte("{}"), "kind": "RELIABLE", "topic": keyTopic,
		"destination_identities": []string{recorder}, "nonce": nonce})
	return err
}
