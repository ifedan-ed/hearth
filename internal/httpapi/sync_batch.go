package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/changes"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/readaudit"
)

// Batches of small files (docs/sync-api.md section 22, feature `batch`):
// many one-request uploads in one request, and many whole files read in
// one answer. A first sync of many small files otherwise pays one
// request, and one wait for the disk, for every file.
//
// What this file keeps:
//
//   - An item of a batch is exactly the write of 9.1 or 9.2, or the read
//     of section 7, that it would be alone: the same options, the same
//     door of internal/files, the same refusal with the same details. A
//     batch adds no way to write or read that a single request lacks.
//   - Every uploaded item is atomic and durable on its own before the
//     answer (8.2, 8.3). The batch is not one write: an item's outcome
//     says nothing of another's.
//   - Nothing of an upload is done before the whole request has arrived
//     and its framing has been read to the end: a body cut on the way, or
//     one that is not a batch, changes nothing.
//   - What a batch holds in memory is bounded by the limits hello gives
//     (batchFilesMax, batchBytesMax), which are checked before the body is
//     read, and by how many uploaded batches the server holds at once
//     (syncBatchBodiesMax): a further batch waits for one of them to end
//     before its body is read.

// The limits of a batch (hello's `batchFilesMax` and `batchBytesMax`):
// how many files one batch may carry, and the most bytes of file content
// in one, either way.
const (
	syncBatchFilesMax = 256
	syncBatchBytesMax = 8 << 20
)

// syncBatchLineMax is the longest line that describes one item: a name
// of 250 bytes may take 1,500 as JSON escapes, and two ids, two hashes
// and an etag come to a few hundred more.
const syncBatchLineMax = 4096

// syncBatchWorkers is how many items of one uploaded batch are written
// at once. Each write waits for the storage to flush its file (8.3);
// several waiting together share the storage's flushes, which is where a
// batch gains its time on a disk.
const syncBatchWorkers = 8

// syncBatchType is the media type of a batch's framed body (22.1).
const syncBatchType = "application/vnd.hearth.batch"

// syncBatchBodiesMax is how many uploaded batches the server holds in
// memory at once, from every device together: at most this many times
// about 9 MiB. A batch beyond it waits, unread, for one to end, so a slow
// or hostile client cannot make the server hold an unbounded number of
// bodies (review of 2026-12-10, S4).
const syncBatchBodiesMax = 16

// syncBatchStall is how long a batch that has its place may send nothing (a
// test shortens it), and syncBatchSlowest the slowest line it is waited
// for over, four batches at once on it, in bytes a second, counted from the
// bytes that came: the desktop keeps going down to 16 KiB/s. The half hour of an ordinary upload would
// let one device that sends nothing keep the places from everybody
// else's.
var syncBatchStall = 60 * time.Second

const syncBatchSlowest = 4 << 10

// errSyncBatchStalled is for a line that went quiet: the same batch is
// sent again, it was not wrong.
var errSyncBatchStalled = &fault.Error{Status: 503, Code: "unavailable", Message: "The batch stopped arriving", RetryAfter: 5 * time.Second}

// readSyncBatch fills raw from the body for as long as bytes keep coming.
func readSyncBatch(in *streamBody, raw []byte) error {
	start := time.Now()
	for n := 0; n < len(raw); {
		by := time.Now().Add(syncBatchStall)
		if last := start.Add(syncBatchStall + time.Duration(n)*time.Second/syncBatchSlowest); by.After(last) {
			by = last
		}
		_ = in.readBy(by)
		k, err := in.body.Read(raw[n:])
		n += k
		if n == len(raw) {
			break
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return errSyncBatchStalled
		}
		if err != nil {
			return errSyncBadRequest
		}
	}
	// The writes are not held to the body's time.
	_ = in.readBy(time.Time{})
	return nil
}

// syncBatchBodies holds one place for each uploaded batch being held.
var syncBatchBodies = make(chan struct{}, syncBatchBodiesMax)

var errSyncBatchFull = fault.New(413, "batch_full", "This file does not fit in the batch: read it alone")

// errSyncBatchTooLarge refuses a batch past hello's batch limits: a fact
// of the batch, not of any file in it, so its own code (22.2), never
// `too_large`, which tells a client to send that file in a session.
var errSyncBatchTooLarge = fault.New(413, "batch_too_large", "Too many files or bytes for one batch: send smaller batches")

// syncBatchItem is the line that describes one uploaded file (22.2). The
// file's bytes follow the line.
type syncBatchItem struct {
	Op      string `json:"op"`
	Parent  string `json:"parent,omitempty"`
	Name    string `json:"name,omitempty"`
	ID      string `json:"id,omitempty"`
	IfMatch string `json:"ifMatch,omitempty"`
	IfHash  string `json:"ifHash,omitempty"`
	Size    *int64 `json:"size"`
	Hash    string `json:"hash"`
	MTime   *int64 `json:"mtime"`
	Exec    *bool  `json:"exec,omitempty"`

	body []byte
}

// syncBatchResult is one item's outcome (22.2): the entry of a write that
// was done, or the refusal it would have been answered alone (1.8), with
// the seconds its own answer's Retry-After would have said.
type syncBatchResult struct {
	Status     int            `json:"status"`
	Entry      *changes.Entry `json:"entry,omitempty"`
	Code       string         `json:"code,omitempty"`
	Message    string         `json:"message,omitempty"`
	Errors     []fieldError   `json:"errors,omitempty"`
	Details    any            `json:"details,omitempty"`
	RetryAfter int            `json:"retryAfter,omitempty"`
}

type syncBatchUploadInput struct {
	SyncEpoch
	streamBody
}

type syncBatchUploadOutput struct {
	Body struct {
		Results []syncBatchResult `json:"results"`
	}
}

type syncBatchReadInput struct {
	Body struct {
		Files []struct {
			ID   string `json:"id" maxLength:"64"`
			Etag string `json:"etag" maxLength:"64"`
		} `json:"files" minItems:"1" maxItems:"256"`
	}
}

// parseSyncBatch reads an uploaded batch's framing (22.1): for each file
// one line of JSON ended by a line feed, then exactly `size` bytes. Any
// fault of the framing refuses the whole request, 400 (or 413 past a
// limit), before anything is written: unknown fields included, since a
// mistyped condition must never be dropped (0.3).
func parseSyncBatch(raw []byte) ([]syncBatchItem, error) {
	var items []syncBatchItem
	var sum int64
	for len(raw) > 0 {
		end := bytes.IndexByte(raw[:min(len(raw), syncBatchLineMax+1)], '\n')
		if end < 0 {
			return nil, errSyncBadRequest
		}
		var it syncBatchItem
		dec := json.NewDecoder(bytes.NewReader(raw[:end]))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&it); err != nil || dec.More() {
			return nil, errSyncBadRequest
		}
		raw = raw[end+1:]
		if it.Size == nil || *it.Size < 0 || (it.Op != "create" && it.Op != "replace") {
			return nil, errSyncBadRequest
		}
		if len(items) == syncBatchFilesMax {
			return nil, errSyncBatchTooLarge.With(map[string]int{"files": syncBatchFilesMax})
		}
		if sum += *it.Size; sum > syncBatchBytesMax {
			return nil, errSyncBatchTooLarge.With(map[string]int64{"bytes": syncBatchBytesMax})
		}
		if *it.Size > int64(len(raw)) {
			return nil, errSyncBadRequest
		}
		it.body, raw = raw[:*it.Size], raw[*it.Size:]
		items = append(items, it)
	}
	if len(items) == 0 {
		return nil, errSyncBadRequest
	}
	return items, nil
}

// options gives an item the options the same write has alone: its
// fields are read as the headers of 9.1 and 9.2 are, by the one function
// that reads those (SyncBody.options), so the two cannot differ.
func (it *syncBatchItem) options() (files.WriteOptions, error) {
	b := SyncBody{IfHash: it.IfHash, Hash: it.Hash}
	b.body, b.size = bytes.NewReader(it.body), int64(len(it.body))
	if it.IfMatch != "" {
		b.IfMatch = `"` + it.IfMatch + `"`
	}
	if it.MTime != nil {
		b.MTime = strconv.FormatInt(*it.MTime, 10)
	}
	if it.Exec != nil {
		b.Exec = "0"
		if *it.Exec {
			b.Exec = "1"
		}
	}
	create := it.Op == "create"
	if create {
		b.IfNoneMatch = "*"
		if it.ID != "" || it.IfMatch != "" || it.IfHash != "" {
			return files.WriteOptions{}, errSyncBadRequest
		}
	} else if it.Parent != "" || it.Name != "" {
		return files.WriteOptions{}, errSyncBadRequest
	}
	return b.options(create)
}

// syncBatchWrite does one item as its own write (9.1, 9.2) and gives its
// entry, or the refusal it would have been answered alone.
func (s *Server) syncBatchWrite(ctx context.Context, u files.User, it *syncBatchItem) (row *changes.Entry, status int, err error) {
	// A fault inside one write must not take the server down with the
	// other items' goroutines: it is this item's 500, logged as any is.
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("sync batch: an item's write panicked: %v", p)
		}
	}()
	opt, err := it.options()
	if err != nil {
		return nil, 0, err
	}
	var target files.Target
	status = http.StatusOK
	if it.Op == "create" {
		parent, err := syncID(it.Parent)
		if err != nil {
			return nil, 0, err
		}
		if err := syncName(it.Name); err != nil {
			return nil, 0, err
		}
		target, status = files.Target{Parent: parent, Name: it.Name}, http.StatusCreated
	} else {
		id, err := syncID(it.ID)
		if err != nil {
			return nil, 0, err
		}
		target = files.Target{File: id}
	}
	d, err := s.files.WriteTo(ctx, u, target, bytes.NewReader(it.body), int64(len(it.body)), opt)
	if err != nil {
		return nil, 0, s.syncRefusal(ctx, u, err)
	}
	ans, err := s.syncAnswer(ctx, u, d.Row, status)
	if err != nil {
		return nil, 0, err
	}
	return &ans.Body.Entry, status, nil
}

// refusalResult is an item's refusal in the shape of 1.8, and the
// Retry-After its own answer would carry as `retryAfter` (22.2): a 503
// naming a mount or a 429 inside a batch is waited for as Hearth says.
func (s *Server) refusalResult(ctx context.Context, err error) syncBatchResult {
	e := toAPI(ctx, s.log, err).(*apiError)
	r := syncBatchResult{Status: e.Status, Code: e.Code, Message: e.Message, Errors: e.Errors, Details: e.Details}
	if v := e.headers.Get("Retry-After"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			r.RetryAfter = n
		}
	}
	return r
}

func (s *Server) registerSyncBatches(op func(id, method, path, summary string) huma.Operation) {
	register(s, op("batch-upload", http.MethodPost, "/batch/files", "Create or replace many small files in one request, each as its own write"), Sync,
		func(ctx context.Context, in *syncBatchUploadInput) (*syncBatchUploadOutput, error) {
			u := syncFiles(ctx)
			ctx, err := s.syncEpochs(ctx, in.Epoch)
			if err != nil {
				return nil, err
			}
			if in.size < 0 {
				return nil, errSyncLengthRequired
			}
			const most = syncBatchBytesMax + syncBatchFilesMax*(syncBatchLineMax+1)
			if in.size > most {
				return nil, errSyncBatchTooLarge.With(map[string]int64{"bytes": syncBatchBytesMax})
			}
			select {
			case syncBatchBodies <- struct{}{}:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			defer func() { <-syncBatchBodies }()
			raw := make([]byte, in.size)
			if err := readSyncBatch(&in.streamBody, raw); err != nil {
				return nil, err
			}
			items, err := parseSyncBatch(raw)
			if err != nil {
				return nil, err
			}
			out := &syncBatchUploadOutput{}
			out.Body.Results = make([]syncBatchResult, len(items))
			var wg sync.WaitGroup
			next := make(chan int)
			for range min(syncBatchWorkers, len(items)) {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for i := range next {
						entry, status, err := s.syncBatchWrite(ctx, u, &items[i])
						if err != nil {
							out.Body.Results[i] = s.refusalResult(ctx, err)
							continue
						}
						out.Body.Results[i] = syncBatchResult{Status: status, Entry: entry}
					}
				}()
			}
			for i := range items {
				next <- i
			}
			close(next)
			wg.Wait()
			return out, nil
		})

	register(s, withBytes("The files, framed: a line of JSON and the bytes of each, then the end line", []string{syncBatchType},
		op("batch-content", http.MethodPost, "/batch/content", "Read many small files whole in one answer, each of the version its etag names")), Sync,
		func(ctx context.Context, in *syncBatchReadInput) (*huma.StreamResponse, error) {
			u := syncFiles(ctx)
			asked := in.Body.Files
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", syncBatchType)
				hctx.SetStatus(http.StatusOK)
				w := hctx.BodyWriter()
				ctx := hctx.Context()
				line := func(v any) bool {
					b, err := json.Marshal(v)
					if err != nil {
						return false
					}
					_, err = w.Write(append(b, '\n'))
					return err == nil
				}
				var sent int64
				for _, f := range asked {
					r, row, err := s.syncBatchOpen(ctx, u, f.ID, f.Etag, syncBatchBytesMax-sent)
					if err != nil {
						res := s.refusalResult(ctx, err)
						if !line(syncBatchReadLine{ID: f.ID, syncBatchResult: res}) {
							return
						}
						continue
					}
					head := syncBatchReadLine{ID: f.ID, syncBatchResult: syncBatchResult{Status: http.StatusOK}}
					size, mtime := row.Size, row.Mtime.UnixMicro()
					head.Etag, head.Size, head.MTime = row.Etag, &size, &mtime
					if row.ContentHash != nil {
						h := changes.HashText(row.ContentHash)
						head.Hash = &h
					}
					ok := line(head)
					if ok {
						// Exactly the announced bytes, or the answer ends
						// here without its end line: the client sees a cut
						// answer, never a short file.
						if n, err := io.CopyN(w, r, row.Size); err != nil {
							s.log.WarnContext(ctx, "sync: a batch read ended early", "file", row.ID, "sent", n, "of", row.Size, "err", err)
							ok = false
						}
					}
					r.Close()
					if !ok {
						return
					}
					sent += row.Size
					s.reads.File(ctx, u.ID, row.ID, row.Name, readaudit.Downloaded)
				}
				line(map[string]int{"end": len(asked)})
			}}, nil
		})
}

// syncBatchReadLine is the line before one file's bytes in a batch read
// (22.3): the file as section 7's headers give it, or its refusal.
type syncBatchReadLine struct {
	ID string `json:"id"`
	syncBatchResult
	Etag  string  `json:"etag,omitempty"`
	Size  *int64  `json:"size,omitempty"`
	Hash  *string `json:"hash,omitempty"`
	MTime *int64  `json:"mtime,omitempty"`
}

// syncBatchOpen opens one file of a batch read as section 7 does: the
// row of the etag asked for and its bytes, opened together. room is how
// many bytes the batch may still carry; a file larger than that is
// refused 413 `batch_full`, to be read alone.
func (s *Server) syncBatchOpen(ctx context.Context, u files.User, sid, etag string, room int64) (io.ReadCloser, store.FsEntry, error) {
	var none store.FsEntry
	id, err := syncID(sid)
	if err != nil {
		return nil, none, err
	}
	if etag == "" {
		return nil, none, errSyncPrecondRequired
	}
	_, row, err := s.files.PathOfID(ctx, u, id)
	if err != nil {
		return nil, none, err
	}
	if row.IsDir {
		return nil, none, s.syncRefusal(ctx, u, files.ErrIsDir.With(files.Refused{Entry: &row}))
	}
	if row.Etag != etag {
		return nil, none, s.syncRefusal(ctx, u, files.ErrPrecondition.With(files.Refused{Failed: files.FailedIfMatch, Entry: &row}))
	}
	if row.Size > room {
		return nil, none, errSyncBatchFull.With(map[string]int64{"limit": syncBatchBytesMax})
	}
	r, d, err := s.files.ReadEntry(ctx, u, id, etag, 0, -1)
	if err != nil {
		return nil, none, s.syncRefusal(ctx, u, err)
	}
	if d.Row.Size > room {
		r.Close()
		return nil, none, errSyncBatchFull.With(map[string]int64{"limit": syncBatchBytesMax})
	}
	return r, d.Row, nil
}
