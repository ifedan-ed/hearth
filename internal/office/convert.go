package office

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/kv"
)

// Office files to PDF (docs/decisions.md, "Office files to PDF"): the PDF
// tools' Convert to PDF goes through Hearth Office, so Hearth runs one
// office renderer, not a second one beside it, and a PDF looks as the
// document does in the editor.
//
// It uses the engine's conversion API (ConvertService), which fetches the
// source by address. Hearth hands it a one-use source address on Hearth's
// address for the engine (the WOPI address), backed by a random key in
// Valkey that names the person and the file and lives for
// convertSourceTTL; the request is signed with the engine's JWT secret
// (OFFICE_JWT_SECRET), which the engine requires of every request it
// takes. The engine answers with where the PDF is; Hearth reads it from
// the engine's internal address only, whatever host the answer names.
//
// There is no fallback to anything else: with Office switched off, or the
// engine not set up, converting is off and the PDF tools say so.
//
// Conversions share the engine's converter with every open and save of a
// document (Hearth Office runs 4 at a time, docs/office-speed-capacity.md),
// so one instance sends at most convertWorkers at once and a further one
// waits up to convertWait for a turn, then is told the engine is busy.

const (
	// convertWorkers: conversions in flight per instance, half the
	// engine's converter, so editors' opens and saves always find room.
	convertWorkers = 2
	// convertWait: how long a conversion waits for a turn.
	convertWait = 60 * time.Second
	// convertTimeout: the most one conversion may take, from its turn
	// to the last byte of the PDF.
	convertTimeout = 3 * time.Minute
	// convertSourceTTL: how long the engine may fetch the source.
	convertSourceTTL = 5 * time.Minute
)

// convertPolls are the pauses between asking Hearth Office whether a
// conversion is done: short at first, as a small file is ready in one to
// two seconds, then longer for big ones. Measured against one waiting
// request (async false), which the engine answers on its once-a-second
// check: 1.73 s against 1.93 s for a .docx, 1.55 against 1.81 for a
// .xlsx, 1.74 against 2.03 for a .pptx (means of 9; docs/decisions.md,
// "Office files to PDF").
var convertPolls = []time.Duration{100 * time.Millisecond, 100 * time.Millisecond, 150 * time.Millisecond, 200 * time.Millisecond, 250 * time.Millisecond, 300 * time.Millisecond, 500 * time.Millisecond}

// ConvertExts are the office files that convert to PDF: what the engine
// reads (documents, spreadsheets, presentations, drawings).
var ConvertExts = map[string]bool{
	".doc": true, ".docx": true, ".odt": true, ".rtf": true, ".txt": true,
	".xls": true, ".xlsx": true, ".ods": true, ".csv": true,
	".ppt": true, ".pptx": true, ".odp": true,
	".odg": true, ".vsdx": true,
}

// Refusals of a conversion, in words the PDF tools show as they are.
var (
	ErrConvertOff       = fault.New(503, "convert_off", "Converting office files to PDF needs Office: it is switched off or not set up on this server")
	ErrConvertBusy      = fault.New(503, "convert_busy", "The office engine is busy; try again in a moment")
	ErrConvertFailed    = fault.New(422, "convert_failed", "This file could not be converted to PDF")
	ErrConvertProtected = fault.New(422, "convert_protected", "This file is protected by a password and cannot be converted")
	ErrConvertTooLarge  = fault.New(413, "convert_too_large", "This file is too large for the office engine to convert")
	ErrConvertTimeout   = fault.New(504, "convert_timeout", "The office engine took too long to convert this file")
	ErrConvertEngine    = fault.New(502, "convert_engine", "The office engine could not convert this file")
)

// Converts says whether office files can be turned into PDFs now: Office
// is on, the engine is set up and its JWT secret is known.
func (s *Service) Converts(ctx context.Context) bool {
	if s == nil {
		return false
	}
	set, err := s.current(ctx)
	if err != nil || set.ready() != nil {
		return false
	}
	return len(s.jwtSecret) > 0
}

// ToPDF converts the file n, which u may read, to PDF through the chosen
// engine and returns the PDF. The caller closes it.
func (s *Service) ToPDF(ctx context.Context, u files.User, n files.Node) (io.ReadCloser, error) {
	return s.convertPDF(ctx, n, convertSource{UserID: u.ID, Username: u.Username, Guest: u.Guest, FileID: n.ID})
}

// LibrarySource binds the converter to one authorised representation.
// The ordinary Files grant is left empty: a library may not be mounted.
type LibrarySource struct {
	Space, Library, File int64
	Path, ETag           string
}

// LibraryPDF renders a read-only copy without writing a file.
func (s *Service) LibraryPDF(ctx context.Context, u files.User, n files.Node, space, library int64) (io.ReadCloser, error) {
	src := &LibrarySource{Space: space, Library: library, File: n.ID, Path: n.Path, ETag: n.ETag}
	return s.convertPDF(ctx, n, convertSource{UserID: u.ID, Guest: u.Guest, Library: src})
}

// A library grant does not override the administrator's Office groups.
// Check at dispatch and again when the engine actually fetches the file.
func (s *Service) allowLibraryPDF(ctx context.Context, set OfficeSettings, userID int64) error {
	if err := set.ready(); err != nil {
		return err
	}
	ok, err := s.mayUse(ctx, set, userID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotAllowed
	}
	return nil
}

func (s *Service) convertPDF(ctx context.Context, n files.Node, src convertSource) (io.ReadCloser, error) {
	if !ConvertExts[strings.ToLower(path.Ext(n.Name))] {
		return nil, fault.Invalid("not_office", "Only documents, spreadsheets and presentations convert to PDF")
	}
	if !s.Converts(ctx) {
		return nil, ErrConvertOff
	}
	set, err := s.current(ctx)
	if err != nil {
		return nil, err
	}
	if src.Library != nil {
		if err := s.allowLibraryPDF(ctx, set, src.UserID); err != nil {
			return nil, err
		}
	}
	select {
	case s.convertSlots <- struct{}{}:
	case <-time.After(convertWait):
		return nil, ErrConvertBusy
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	release := func() { <-s.convertSlots }
	cctx, cancel := context.WithTimeout(ctx, convertTimeout)
	started := time.Now()
	pdf, err := s.hearthOfficePDF(cctx, set, src, n)
	s.log.Info("office convert to pdf", "file", n.ID, "bytes", n.Size, "took", time.Since(started), "err", err)
	if err != nil {
		cancel()
		release()
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return nil, ErrConvertTimeout
		}
		return nil, err
	}
	// The turn and the timeout last until the PDF is read whole.
	return &doneReader{ReadCloser: pdf, done: func() { cancel(); release() }}, nil
}

// doneReader runs done once, when the body is closed.
type doneReader struct {
	io.ReadCloser
	done func()
}

func (d *doneReader) Close() error {
	err := d.ReadCloser.Close()
	if d.done != nil {
		d.done()
		d.done = nil
	}
	return err
}

// unreachable is a request to the engine that got no answer: the person
// is told the engine cannot be reached (and the log has why), unless the
// conversion's own time ran out.
func unreachable(err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return err
	}
	return fmt.Errorf("office: convert: %v: %w", err, ErrUnavailable)
}

// --- Hearth Office: ConvertService --------------------------------------

// convertSource is what a source key stands for: the person and the file
// the engine may fetch while it presents the key.
type convertSource struct {
	UserID   int64          `json:"u"`
	Username string         `json:"n"`
	Guest    bool           `json:"g,omitempty"`
	FileID   int64          `json:"f"`
	Library  *LibrarySource `json:"library,omitempty"`
}

// convertKey is where a source key's grant is kept.
func convertKey(key string) string { return kv.Prefix + "office:conv:" + key }

// convertRequest is ConvertService's request body (the engine's API).
type convertRequest struct {
	Async      bool   `json:"async"`
	FileType   string `json:"filetype"`
	Key        string `json:"key"`
	OutputType string `json:"outputtype"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	// SpreadsheetLayout, for workbooks: without it the engine prints the
	// active sheet alone; with it, every sheet (ignorePrintArea false
	// keeps the print areas the workbook sets, as Excel's "entire
	// workbook" does).
	SpreadsheetLayout *spreadsheetLayout `json:"spreadsheetLayout,omitempty"`
}

// spreadsheetLayout is the part of the engine's spreadsheet options
// Hearth sets.
type spreadsheetLayout struct {
	IgnorePrintArea bool `json:"ignorePrintArea"`
}

// workbooks are the kinds the engine prints sheet by sheet.
var workbooks = map[string]bool{"xlsx": true, "xls": true, "ods": true, "csv": true}

// convertReply is its answer: done with an address, under way, or an
// error code.
type convertReply struct {
	EndConvert bool   `json:"endConvert"`
	FileURL    string `json:"fileUrl"`
	Percent    int    `json:"percent"`
	Error      int    `json:"error"`
}

// keepSource keeps src under a new random key for convertSourceTTL and
// returns the key.
func (s *Service) keepSource(ctx context.Context, src convertSource) (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	key := base64.RawURLEncoding.EncodeToString(b)
	raw, _ := json.Marshal(src)
	return key, s.kv.Do(ctx, s.kv.B().Set().Key(convertKey(key)).Value(string(raw)).Ex(convertSourceTTL).Build()).Error()
}

// sourceURL is where the engine fetches the source kept under key.
func sourceURL(set OfficeSettings, key string) string {
	return wopiOrigin(set.WOPIURL) + "/api/v1/office/convert/" + key
}

// hearthOfficePDF converts through Hearth Office's ConvertService.
func (s *Service) hearthOfficePDF(ctx context.Context, set OfficeSettings, src convertSource, n files.Node) (io.ReadCloser, error) {
	// The key is both the source's address and the engine's job key
	// (letters, digits, - and _ only, as the engine wants it).
	key, err := s.keepSource(ctx, src)
	if err != nil {
		return nil, err
	}
	// The source goes when the conversion ends, read or not.
	defer s.kv.Do(context.WithoutCancel(ctx), s.kv.B().Del().Key(convertKey(key)).Build())

	ext := strings.TrimPrefix(strings.ToLower(path.Ext(n.Name)), ".")
	body := convertRequest{Async: true, FileType: ext, Key: key, OutputType: "pdf", Title: "document." + ext,
		URL: sourceURL(set, key)}
	if workbooks[ext] {
		body.SpreadsheetLayout = &spreadsheetLayout{IgnorePrintArea: false}
	}
	internal := strings.TrimRight(set.HearthOffice.InternalURL, "/")
	for i := 0; ; i++ {
		r, err := s.convertCall(ctx, internal, body)
		if err != nil {
			return nil, err
		}
		if r.Error != 0 {
			return nil, convertError(r.Error)
		}
		if r.EndConvert {
			return s.engineFile(ctx, internal, r.FileURL)
		}
		select {
		case <-time.After(convertPolls[min(i, len(convertPolls)-1)]):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// convertCall sends one ConvertService request (asking again with the
// same key is how the engine is asked whether the job is done).
func (s *Service) convertCall(ctx context.Context, internal string, body convertRequest) (convertReply, error) {
	payload, _ := json.Marshal(body)
	var claims jwt.MapClaims
	_ = json.Unmarshal(payload, &claims)
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(s.jwtSecret)
	if err != nil {
		return convertReply{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, internal+"/converter", bytes.NewReader(payload))
	if err != nil {
		return convertReply{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+signed)
	resp, err := s.convertHTTP.Do(req)
	if err != nil {
		return convertReply{}, unreachable(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		s.log.Warn("office convert refused", "status", resp.StatusCode, "body", string(data))
		return convertReply{}, ErrConvertEngine
	}
	var r convertReply
	if err := json.Unmarshal(data, &r); err != nil {
		s.log.Warn("office convert answer", "body", string(data))
		return convertReply{}, ErrConvertEngine
	}
	return r, nil
}

// convertError maps the JSON error number returned by POST /converter.
// Hearth Office's Common/sources/utils.js (mapAscServerErrorToOldError)
// maps queue and result failures to -6 and format detection to -9.
// Older servers folded limits into -3. Only -10 identifies a limit.
func convertError(code int) error {
	switch code {
	case -5:
		return ErrConvertProtected
	case -3, -7, -9:
		return ErrConvertFailed
	case -10:
		return ErrConvertTooLarge
	case -2:
		return ErrConvertTimeout
	default:
		// Includes -4 (source fetch), -6 (queue or result) and -8
		// (authentication). Keep the number out of the public message.
		return fmt.Errorf("office: convert: engine error %d: %w", code, ErrConvertEngine)
	}
}

// engineFile reads the PDF the engine made. Its answer names a host the
// engine thinks it is reached at; only its path and query are taken,
// against the engine's internal address, so an answer cannot send Hearth
// anywhere else.
func (s *Service) engineFile(ctx context.Context, internal, fileURL string) (io.ReadCloser, error) {
	u, err := url.Parse(fileURL)
	if err != nil || u.Path == "" {
		return nil, ErrConvertEngine
	}
	base, err := url.Parse(internal)
	if err != nil {
		return nil, err
	}
	u.Scheme, u.Host, u.User = base.Scheme, base.Host, nil
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.convertHTTP.Do(req)
	if err != nil {
		return nil, unreachable(err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("office: convert: the PDF: HTTP %d: %w", resp.StatusCode, ErrConvertEngine)
	}
	return resp.Body, nil
}

// ConvertSource is the engine fetching a conversion's source, or a file
// chosen for an open document (source.go): the key, from an address the WOPI settings allow. The file is read
// as the person who asked, so their access is checked again.
func (s *Service) ConvertSource(ctx context.Context, key string, ip netip.Addr,
	library func(context.Context, files.User, LibrarySource) (io.ReadCloser, files.Node, error)) (Reply, error) {
	set, err := s.current(ctx)
	if err != nil {
		return Reply{}, err
	}
	if !allowed(set.WOPIAllow, ip) {
		return Reply{}, errNotAllowedHere
	}
	if len(key) != 32 {
		return Reply{}, errToken
	}
	raw, err := s.kv.Do(ctx, s.kv.B().Get().Key(convertKey(key)).Build()).AsBytes()
	if valkey.IsValkeyNil(err) {
		return Reply{}, errToken
	}
	if err != nil {
		return Reply{}, err
	}
	var src convertSource
	if json.Unmarshal(raw, &src) != nil {
		return Reply{}, errToken
	}
	u := files.User{ID: src.UserID, Username: src.Username, Guest: src.Guest}
	if src.Library != nil {
		if err := s.allowLibraryPDF(ctx, set, u.ID); err != nil {
			return Reply{}, err
		}
		r, n, err := library(ctx, u, *src.Library)
		if err != nil {
			return Reply{}, err
		}
		if n.ID != src.Library.File || n.ETag != src.Library.ETag {
			r.Close()
			return Reply{}, errGone
		}
		out := reply(http.StatusOK, "Content-Type", "application/octet-stream")
		out.Body, out.Length = r, n.Size
		return out, nil
	}
	nodes, err := s.files.ByIDs(ctx, u, []int64{src.FileID})
	if err != nil {
		return Reply{}, err
	}
	if len(nodes) == 0 || nodes[0].IsDir {
		return Reply{}, errGone
	}
	r, node, err := s.files.Read(ctx, u, nodes[0].Path, 0, -1)
	if err != nil {
		return Reply{}, err
	}
	length := node.Size
	if strings.EqualFold(path.Ext(node.Name), ".csv") && length <= csvMost {
		if r, length, err = csvText(r); err != nil {
			return Reply{}, err
		}
	}
	out := reply(http.StatusOK, "Content-Type", "application/octet-stream")
	out.Body, out.Length = r, length
	return out, nil
}
