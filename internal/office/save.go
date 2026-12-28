package office

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// An open document written to Files now (Send in the editor's bar).
//
// The engine writes a document to Files when somebody presses Save in the
// editor and when the last person leaves it. Between the two the file is
// older than what is on screen, and a page of Hearth's cannot press that
// Save: the editor is a frame on another origin, and none of its messages
// asks for one. So Hearth asks the engine itself, with its command
// forcesave, and answers once the new version is in Files.

const (
	// saveWait: how long the engine may take to write the file.
	saveWait = 30 * time.Second
	// saveSettle: the engine answers "nothing to save" also while a Save
	// pressed a moment ago is still on its way; that one is waited for this
	// long.
	saveSettle = 3 * time.Second
	savePoll   = 200 * time.Millisecond
)

// The engine's answers to a command (commondefines.js,
// c_oAscServerCommandErrors).
const (
	commandDone     = 0
	commandNotOpen  = 1
	commandNoChange = 4
)

// ErrNotSaved: the open document's changes did not reach Files.
var ErrNotSaved = fault.New(502, "office_not_saved", "The latest changes could not be saved. Click Save in the editor and try again")

// SaveOpen writes what is changed in an open document to Files, and
// returns when it is there (at once when the document is not open).
func (s *Service) SaveOpen(ctx context.Context, person store.User, fileID int64) error {
	set, err := s.current(ctx)
	if err != nil {
		return err
	}
	if err := set.ready(); err != nil {
		return err
	}
	if ok, err := s.mayUse(ctx, set, person.ID); err != nil || !ok {
		if err == nil {
			err = ErrNotAllowed
		}
		return err
	}
	u := files.User{ID: person.ID, Username: person.Username, Guest: person.Kind == "guest"}
	stored := func() (files.Node, error) {
		nodes, err := s.files.ByIDs(ctx, u, []int64{fileID})
		if err == nil && len(nodes) == 0 {
			err = files.ErrNotFound
		}
		if err != nil {
			return files.Node{}, err
		}
		return nodes[0], nil
	}
	n, err := stored()
	if err != nil {
		return err
	}
	if n.IsDir {
		return files.ErrNotFound
	}
	if !n.Perm.Has(files.PermUpdate) {
		return files.ErrForbidden
	}
	if len(s.jwtSecret) == 0 {
		return ErrNotSaved
	}
	code, err := s.askSave(ctx, set, fileID)
	if err != nil {
		return err
	}
	wait := saveWait
	switch code {
	case commandDone:
	case commandNoChange:
		wait = saveSettle
	case commandNotOpen:
		return nil
	default:
		s.log.WarnContext(ctx, "office: an open document was not saved", "file", fileID, "engine_error", code)
		return ErrNotSaved
	}
	for end := time.Now().Add(wait); time.Now().Before(end); {
		select {
		case <-time.After(savePoll):
		case <-ctx.Done():
			return ctx.Err()
		}
		now, err := stored()
		if err != nil {
			return err
		}
		if now.ETag != n.ETag {
			return nil
		}
	}
	if code == commandNoChange {
		return nil
	}
	s.log.WarnContext(ctx, "office: the engine did not write an open document in time", "file", fileID)
	return ErrNotSaved
}

// askSave asks the engine to save an open document. The document's key
// there is the file's id (the engine takes it from the WOPI address).
func (s *Service) askSave(ctx context.Context, set OfficeSettings, fileID int64) (int, error) {
	return s.command(ctx, set, map[string]any{"c": "forcesave", "key": itoa(fileID)})
}

// command sends one command to the engine's internal address, signed as
// ConvertService's requests are, and returns its answer's number.
func (s *Service) command(ctx context.Context, set OfficeSettings, body map[string]any) (int, error) {
	payload, _ := json.Marshal(body)
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims(body)).SignedString(s.jwtSecret)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, saveWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(set.HearthOffice.InternalURL, "/")+"/coauthoring/CommandService.ashx", bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+signed)
	if pub, err := url.Parse(set.HearthOffice.URL); err == nil && pub.Host != "" {
		req.Header.Set("X-Forwarded-Proto", pub.Scheme)
		req.Header.Set("X-Forwarded-Host", pub.Host)
	}
	resp, err := s.convertHTTP.Do(req)
	if err != nil {
		return 0, fmt.Errorf("office: %v: %v: %w", body["c"], err, ErrUnavailable)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	var r struct {
		Error *int `json:"error"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(data, &r) != nil || r.Error == nil {
		return 0, fmt.Errorf("office: %v: HTTP %d, %q: %w", body["c"], resp.StatusCode, truncateBody(data), ErrNotSaved)
	}
	return *r.Error, nil
}
