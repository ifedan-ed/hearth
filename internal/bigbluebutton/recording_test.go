package bigbluebutton

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"hearth/internal/meetrec"
)

// kept records what the job hands to Files.
type kept struct {
	saved []meetrec.Kept
	body  string
}

func (k *kept) Save(_ context.Context, r meetrec.Kept, body io.Reader, _ int64) (int64, string, error) {
	raw, err := io.ReadAll(body)
	k.saved, k.body = append(k.saved, r), string(raw)
	return 7, "saved.mp4", err
}

func (k *kept) Lost(context.Context, meetrec.Kept) {}

// TestBigBlueButtonRecording saves a finished video of a room opened with
// recording allowed for the organiser that Hearth's receipt names, deletes
// it on the provider, and takes nothing else the provider lists: another
// room's, one not published, one in another format.
func TestBigBlueButtonRecording(t *testing.T) {
	ctx := t.Context()
	const video, id = "one finished video", sessionID
	began := time.Now().Add(-2 * time.Hour).Truncate(time.Millisecond)
	entry := func(id, room, state, kind string) string {
		return fmt.Sprintf(`<recording><recordID>%s</recordID><meetingID>%s</meetingID><name>private</name><state>%s</state><startTime>%d</startTime>
			<metadata><meetingName>private</meetingName></metadata><playback><format><type>%s</type><url>https://elsewhere.invalid/x</url></format></playback></recording>`,
			id, room, state, began.UnixMilli(), kind)
	}
	var asked, deleted []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/playback/video/"+id+"/video-0.m4v" {
			_, _ = io.WriteString(w, video)
			return
		}
		action := strings.TrimPrefix(r.URL.Path, "/bigbluebutton/api/")
		raw, sum, _ := strings.Cut(r.URL.RawQuery, "&checksum=")
		if sum != fmt.Sprintf("%x", sha256.Sum256([]byte(action+raw+testSecret))) {
			t.Error("unsigned request", r.URL.Path)
		}
		q, _ := url.ParseQuery(raw)
		switch action {
		case "getRecordings":
			asked = append(asked, q.Get("meetingID"))
			respond(w, success+"<recordings>"+entry(id, roomID, "published", "video")+entry("other-1", strings.Repeat("a", 32), "published", "video")+
				entry("other-2", roomID, "processing", "video")+entry("other-3", roomID, "published", "presentation")+"</recordings>")
		case "deleteRecordings":
			deleted = append(deleted, q.Get("recordID"))
			respond(w, success+"<deleted>true</deleted>")
		default:
			t.Error("unexpected request", action)
		}
	}))
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	client, err := NewWithRoots(server.URL, testSecret, roots)
	if err != nil {
		t.Fatal(err)
	}
	w := newMeetingWorld(t, nil)
	s := Connect(client, w.pool)
	job := func(k *kept) {
		t.Helper()
		if err := s.Recordings(ctx, k, slog.New(slog.DiscardHandler)); err != nil {
			t.Fatal(err)
		}
	}
	receipt := func(room string, recording bool) {
		w.exec(t, `INSERT INTO bigbluebutton_cleanup (room_id,connection_id,participant_limit,verify_after,completed_at,recording,owner_id,meeting_id)
			SELECT $1,$2,25,now(),now(),$3,owner_id,id FROM talk_meetings`, room, s.ConnectionID(), recording)
	}
	k := &kept{}
	receipt(strings.Repeat("a", 32), false)
	if job(k); len(asked) != 0 {
		t.Fatal("asked about rooms that never allowed recording")
	}
	receipt(roomID, true)
	job(k)
	if !slices.Equal(asked, []string{roomID}) || len(k.saved) != 1 || k.body != video || !slices.Equal(deleted, []string{id}) {
		t.Fatalf("asked %v, saved %d, deleted %v", asked, len(k.saved), deleted)
	}
	if got := k.saved[0]; got.Owner != w.owner.UserID || got.Meeting == nil || got.Title != "Check in" || !got.RecordedAt.Equal(began) {
		t.Fatalf("saved for the wrong person or meeting: %+v", got)
	}
	if job(k); len(k.saved) != 1 || len(deleted) != 1 {
		t.Fatal("a saved recording was fetched again")
	}
	// Many newer rooms do not keep an older one from being asked about.
	for i := range 60 {
		receipt(fmt.Sprintf("%032d", i), true)
	}
	asked = nil
	job(k)
	if len(asked) != 2 || !strings.Contains(strings.Join(asked, ","), roomID) || strings.Count(asked[0], ",") != 49 {
		t.Fatalf("asked about 61 rooms as %v", asked)
	}
}

// TestBigBlueButtonRecordingPolicy makes a room that can be recorded only
// for a meeting whose organiser allowed it, and nothing records by itself.
func TestBigBlueButtonRecordingPolicy(t *testing.T) {
	for _, record := range []bool{false, true} {
		var got url.Values
		c := provider(t, func(w http.ResponseWriter, _ *http.Request, action string, q url.Values) {
			if action == "getMeetingInfo" {
				respond(w, missing)
				return
			}
			got = q
			respond(w, success+identity)
		})
		if _, err := c.EnsureRoom(t.Context(), roomID, "Planning", "", 10, record, time.Now().Add(time.Hour), 0); err != nil {
			t.Fatal(err)
		}
		want, title := fmt.Sprint(record), map[bool]string{false: "Planning", true: "May be recorded: Planning"}[record]
		if got.Get("record") != want || got.Get("allowStartStopRecording") != want || got.Get("notifyRecordingIsOn") != want ||
			got.Get("autoStartRecording") != "false" || got.Get("name") != title {
			t.Errorf("recording allowed %v: %v", record, got)
		}
	}
	// The visit and the invitation must agree on it.
	w := newMeetingWorld(t, nil)
	v := w.owner
	v.Occurrence.Recorder = true
	w.denied(t, grant(v))
	w.exec(t, `UPDATE talk_meetings SET bigbluebutton_recording = true`)
	w.join(t, v)
	w.denied(t, grant(w.owner))
}
