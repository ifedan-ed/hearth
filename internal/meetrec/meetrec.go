// Package meetrec brings the recordings of meetings held on another server
// (plugNmeet, BigBlueButton), and those LiveKit's recorder makes of Talk's
// calls, into their organisers' Files, and then removes them there. The organiser allows recording per meeting; a moderator starts
// and stops it in the provider's client, which shows everyone that it
// records. Each provider is a Source: it notes what it has (only for rooms
// Hearth opened with recording allowed, whose owner comes from Hearth's own
// record of the room), opens a recording's file, and deletes it.
//
// The rows are in plugnmeet_recordings, named for the first provider; the
// connection id tells whose each is.
package meetrec

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"hearth/internal/db/store"
)

// MaxRecording bounds one download: about ten hours of the
// recorders' 720p. A larger file stays on the provider for its own clean-up.
const MaxRecording = 8 << 30

// Attempts is how often a recording is tried before it is given
// up; with the waits below, about half a day.
const Attempts = 8

// Kept is a recording on its way to its organiser's Files.
type Kept struct {
	Owner      int64
	Meeting    *int64
	Title      string
	RecordedAt time.Time
	// Attempt counts the tries to save it, from 1.
	Attempt int
	// Room is where it was recorded, as its Source names rooms.
	Room string
}

// Keeper writes a recording into the owner's Files and tells them
// (internal/app). Save gives the new file's id and name; Lost tells the
// owner a recording could not be saved.
type Keeper interface {
	Save(ctx context.Context, k Kept, body io.Reader, size int64) (file int64, name string, err error)
	Lost(ctx context.Context, k Kept)
}

// Source is a meeting server that records.
type Source interface {
	// Look notes the finished recordings the server has for rooms that
	// allow recording.
	Look(ctx context.Context) error
	// Open gives a recording's bytes and announced length (-1: unknown),
	// through Body. The caller closes them.
	Open(ctx context.Context, record, room string) (io.ReadCloser, int64, error)
	// Delete removes a recording from the server; one already gone is a
	// success.
	Delete(ctx context.Context, record, room string) error
}

// Job is one source's minute job.
type Job struct {
	Q *store.Queries
	// Connection is the server's id, as in the rooms' bindings; Name is the
	// service in the log.
	Connection, Name string
	Source           Source
	Keep             Keeper
	Log              *slog.Logger
}

// Run notes recordings the server has, then saves and deletes what is due,
// one at a time. A failed step is logged and tried again later, and given
// up after Attempts, leaving the file to the server's own clean-up; only
// the database failing fails the job.
func (j Job) Run(ctx context.Context) error {
	if err := j.Source.Look(ctx); err != nil {
		j.Log.WarnContext(ctx, j.Name+": listing recordings", "err", err)
	}
	due, err := j.Q.PlugnmeetRecordingsDue(ctx, j.Connection)
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range due {
		if err := j.advance(ctx, &r); err != nil {
			// The record id is the server's opaque name, not a secret.
			j.Log.WarnContext(ctx, j.Name+": recording", "record", r.RecordID, "state", r.State, "attempt", r.Attempts, "err", err)
			errs = append(errs, j.retry(ctx, r))
		}
	}
	return errors.Join(errs...)
}

// advance takes one recording a step: saved into Files, then removed
// from the server.
func (j Job) advance(ctx context.Context, r *store.PlugnmeetRecording) error {
	key := struct{ c, r string }{r.ConnectionID, r.RecordID}
	if r.State == "waiting" {
		body, size, err := j.Source.Open(ctx, r.RecordID, r.RoomID)
		if err != nil {
			return err
		}
		k := Kept{Owner: r.OwnerID, Meeting: r.MeetingID, Title: r.Title, RecordedAt: r.RecordedAt, Attempt: int(r.Attempts), Room: r.RoomID}
		file, name, err := j.Keep.Save(ctx, k, body, size)
		body.Close()
		if err != nil {
			return err
		}
		if err := j.Q.PlugnmeetRecordingSaved(ctx, store.PlugnmeetRecordingSavedParams{
			ConnectionID: key.c, RecordID: key.r, FileID: &file, FileName: name,
		}); err != nil {
			return err
		}
		// As the row now is: only its removal is left to try.
		r.State, r.Attempts = "saved", 0
	}
	if err := j.Source.Delete(ctx, r.RecordID, r.RoomID); err != nil {
		return err
	}
	return j.Q.PlugnmeetRecordingRemoved(ctx, store.PlugnmeetRecordingRemovedParams{ConnectionID: key.c, RecordID: key.r})
}

// retry schedules the next try: five minutes, doubling, at most six
// hours; after the last attempt a recording not yet saved is given up
// and its owner told.
func (j Job) retry(ctx context.Context, r store.PlugnmeetRecording) error {
	ctx = context.WithoutCancel(ctx)
	wait := min(5*time.Minute<<min(max(r.Attempts-1, 0), 10), 6*time.Hour)
	giveUp := r.Attempts >= Attempts
	err := j.Q.PlugnmeetRecordingRetry(ctx, store.PlugnmeetRecordingRetryParams{
		ConnectionID: r.ConnectionID, RecordID: r.RecordID, GiveUp: giveUp, Wait: wait.Seconds(),
	})
	if err == nil && giveUp && r.State == "waiting" {
		j.Keep.Lost(ctx, Kept{Owner: r.OwnerID, Meeting: r.MeetingID, Title: r.Title, RecordedAt: r.RecordedAt})
	}
	return err
}

// Body is a download's answer as a recording: refused when it is not one,
// is empty, or is announced larger than MaxRecording, and never more than
// that however long it runs. name is the service, for the error.
func Body(res *http.Response, name string) (io.ReadCloser, int64, error) {
	if res.StatusCode != http.StatusOK || res.ContentLength == 0 || res.ContentLength > MaxRecording {
		res.Body.Close()
		return nil, 0, fmt.Errorf("%s recording download refused (HTTP %d, %d bytes)", name, res.StatusCode, res.ContentLength)
	}
	return &capped{ReadCloser: res.Body, left: MaxRecording}, res.ContentLength, nil
}

// errTooLarge: a recording ran past MaxRecording.
var errTooLarge = errors.New("meeting recording larger than allowed")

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
