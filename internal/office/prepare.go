package office

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/jobs"
)

// Documents converted ahead of their open (docs/office-speed-capacity.md,
// section 6).
//
// The first open of each version of a document waits for the engine's
// converter (x2t) to turn the file into the editor's own format: 0.2 to
// 0.9 s on this server under load, more for big workbooks. The engine
// keeps the result per file and version (its edit session's key is the
// file's id, and CheckFileInfo's Version, the file's ETag, tells it when
// the copy is stale), so a reopen of an unchanged file waits for nothing.
// What remained was the first open after an upload or a change: when a
// person writes an office document, a job in the lane "office-prepare"
// asks Hearth Office to convert it then (its POST /hearth/prepare,
// hearth-office change 14), at the converter's low priority, as if the
// person who wrote it had opened it. The next open finds the converted
// document.
//
// The job runs as that person, with a token for editing (the file's
// information the engine keeps for the session is then the same as their
// own open's), used only for CheckFileInfo and the converter's GetFile and
// revoked as soon as the engine has its copy. A file someone has open, or
// whose last save the engine is still finishing, is left alone ("busy")
// and tried again a little later, a few times: the save itself writes the
// file again and starts a new job.

const (
	prepareLane = "office-prepare"
	// KindPrepare is the job's kind.
	KindPrepare = "office.prepare"
	// prepareDelay lets a burst of writes (a sync client's, an editor's
	// saves) settle into one conversion: the job is keyed by the file, so
	// each write moves the waiting job instead of adding one.
	prepareDelay = 20 * time.Second
	// prepareRetry and prepareRetries: a busy document is tried again
	// after a minute, at most three times.
	prepareRetry   = time.Minute
	prepareRetries = 3
)

// errPrepareMissing: the engine has no /hearth/prepare (an image older
// than hearth-office change 14).
var errPrepareMissing = errors.New("office: the engine cannot convert ahead of an open (image without /hearth/prepare)")

// prepareJob is the job's payload: the file and who wrote it.
type prepareJob struct {
	File int64 `json:"f"`
	User int64 `json:"u"`
	// Try counts the times it found the document busy.
	Try int `json:"t,omitempty"`
}

// prepareReply is the engine's answer.
type prepareReply struct {
	// Result: prepared, kept, busy, queued, skipped or failed.
	Result string `json:"result"`
	MS     int64  `json:"ms"`
}

// RegisterPrepare adds the lane, the kind and the watcher of Files that
// enqueues it. Call once at start-up, before the runner runs. One
// conversion at a time: it is background work, and the converter's
// workers are the people's.
func (s *Service) RegisterPrepare(r *jobs.Runner) {
	s.jobs = r
	r.AddLane(jobs.Lane{Name: prepareLane, Width: 1})
	r.Register(jobs.Kind{Name: KindPrepare, Lane: prepareLane, Forget: true, MaxAttempts: 2, Timeout: 2 * time.Minute, Handler: s.runPrepare})
	s.files.AddWatcher(prepareWatcher{s})
}

// prepareWatcher hears every write in Files and queues the office
// documents (quick, and it never fails the write).
type prepareWatcher struct{ s *Service }

func (w prepareWatcher) Changed(ctx context.Context, u files.User, _, _ string, action string, e *store.FsEntry) {
	if e == nil || e.IsDir || u.ID == 0 || u.Guest {
		return
	}
	switch action {
	case "created", "changed", "restored", "restored_version":
	default:
		return
	}
	if !w.s.officeName(ctx, e.Name) {
		return
	}
	j := prepareJob{File: e.ID, User: u.ID}
	if _, err := w.s.jobs.Enqueue(ctx, KindPrepare, prepareKey(e.ID), j, w.s.now().Add(prepareDelay)); err != nil {
		w.s.log.WarnContext(ctx, "office: conversion ahead not queued", "file", e.ID, "err", err)
	}
}

// prepareKey keys the job by file, so writes in a burst make one job. A
// write while the job runs merges into the running job and is not
// converted ahead: its open converts, as without this job.
func prepareKey(fileID int64) string { return "f" + strconv.FormatInt(fileID, 10) }

// officeName says whether a file of this name is one Office edits: in
// the admins' list (read through the settings' short cache, so a burst
// of writes costs one query) and, once the engine's discovery has been
// read, one the engine edits. The job checks everything again.
func (s *Service) officeName(ctx context.Context, name string) bool {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	if ext == "" || len(s.jwtSecret) == 0 {
		return false
	}
	set, err := s.current(ctx)
	if err != nil || set.ready() != nil || !contains(set.Extensions, ext) {
		return false
	}
	d := s.kept()
	return d == nil || d.can(ext, "edit")
}

// runPrepare is the job: the engine converts the file as its writer
// would open it, unless Office is off for them, they may no longer
// change it, or it lives where the server cannot read it.
func (s *Service) runPrepare(ctx context.Context, raw json.RawMessage) error {
	var j prepareJob
	if err := json.Unmarshal(raw, &j); err != nil {
		return jobs.Permanent(err)
	}
	res, err := s.Prepare(ctx, j.File, j.User)
	if err != nil {
		return err
	}
	if res == "busy" && j.Try+1 < prepareRetries {
		// A key of its own: enqueued under the file's key it would merge
		// into this running job and go with it.
		j.Try++
		if _, err := s.jobs.Enqueue(ctx, KindPrepare, prepareKey(j.File)+".r"+strconv.Itoa(j.Try), j, s.now().Add(prepareRetry)); err != nil {
			return err
		}
	}
	return nil
}

// Prepare asks the engine to convert one file ahead of its open, as
// person userID; it returns the engine's result ("" when there was
// nothing to ask: Office off or not theirs, a file they cannot edit, not
// an office document, or end-to-end encrypted).
func (s *Service) Prepare(ctx context.Context, fileID, userID int64) (string, error) {
	set, err := s.current(ctx)
	if err != nil {
		return "", err
	}
	if set.ready() != nil || len(s.jwtSecret) == 0 {
		return "", nil
	}
	if ok, err := s.mayUse(ctx, set, userID); err != nil || !ok {
		return "", err
	}
	person, err := s.q.GetUser(ctx, userID)
	if err != nil || person.DisabledAt != nil {
		return "", nil
	}
	u := files.User{ID: person.ID, Username: person.Username, Guest: person.Kind == "guest"}
	nodes, err := s.files.ByIDs(ctx, u, []int64{fileID})
	if err != nil || len(nodes) == 0 {
		return "", err
	}
	n := nodes[0]
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(n.Name), "."))
	if n.IsDir || n.Size == 0 || !contains(set.Extensions, ext) || !n.Perm.Has(files.PermUpdate) {
		return "", nil
	}
	if key, inner, _, err := s.files.Where(ctx, u, n.Path); err != nil || s.files.InEndToEnd(ctx, key, inner) {
		return "", err
	}
	d, err := s.discovery(ctx, set)
	if err != nil || !d.can(ext, "edit") {
		return "", err
	}
	name := person.DisplayName
	if name == "" {
		name = person.Username
	}
	token, ttl, err := s.issue(ctx, Grant{FileID: n.ID, UserID: person.ID, Name: name, Write: true})
	if err != nil {
		return "", err
	}
	r, err := s.askPrepare(ctx, set, WOPISrc(set, n.ID), token, ttl)
	// The engine has its copy (or gave up): the token has done its work.
	// A conversion still under way ("queued") keeps it to its idle end.
	if r.Result != "queued" {
		if rerr := s.revoke(context.WithoutCancel(ctx), token); rerr != nil && err == nil {
			err = rerr
		}
	}
	if err != nil {
		return "", err
	}
	s.log.InfoContext(ctx, "office: converted ahead", "file", n.ID, "result", r.Result, "engine_ms", r.MS)
	return r.Result, nil
}

// askPrepare sends POST /hearth/prepare to the engine's internal address,
// signed as ConvertService's requests are, with the engine's public
// address as the forwarded host (the address an open would come
// through, which the engine keeps with the document).
func (s *Service) askPrepare(ctx context.Context, set OfficeSettings, wopiSrc, token string, ttl int64) (prepareReply, error) {
	body := map[string]any{"wopisrc": wopiSrc, "access_token": token, "access_token_ttl": ttl}
	payload, _ := json.Marshal(body)
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims(body)).SignedString(s.jwtSecret)
	if err != nil {
		return prepareReply{}, err
	}
	internal := strings.TrimRight(set.HearthOffice.InternalURL, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, internal+"/hearth/prepare", bytes.NewReader(payload))
	if err != nil {
		return prepareReply{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+signed)
	if pub, err := url.Parse(set.HearthOffice.URL); err == nil && pub.Host != "" {
		req.Header.Set("X-Forwarded-Proto", pub.Scheme)
		req.Header.Set("X-Forwarded-Host", pub.Host)
	}
	// Timed by the job's context: the engine waits up to 90 s for its
	// converter.
	resp, err := s.convertHTTP.Do(req)
	if err != nil {
		return prepareReply{}, unreachable(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return prepareReply{}, jobs.Permanent(errPrepareMissing)
	case resp.StatusCode != http.StatusOK:
		return prepareReply{}, fmt.Errorf("office: prepare refused: %d", resp.StatusCode)
	}
	var r prepareReply
	if err := json.Unmarshal(data, &r); err != nil || r.Result == "" {
		return prepareReply{}, fmt.Errorf("office: prepare: an answer that is not one: %q", truncateBody(data))
	}
	return r, nil
}

// truncateBody is the start of an answer, for an error.
func truncateBody(b []byte) string {
	if len(b) > 200 {
		b = b[:200]
	}
	return string(b)
}
