package httpapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/changes"
	"hearth/internal/files"
)

// The sync API's upload sessions (docs/sync-api.md section 10) and the
// hash check (section 12): thin handlers over internal/files (sessions.go,
// sessionfinish.go, hashes.go) and the feed's view of the mounts. The
// session's rules (fixed chunk sizes, a hash per chunk and for the whole,
// a finish that can be asked again) live there; this file reads the
// contract's fields, refuses what is malformed before anything is read,
// and gives the answers their shape.

// syncUploadTarget is where a session's file goes: a new file (parent and
// name) or a file's content (file).
type syncUploadTarget struct {
	Parent string `json:"parent,omitempty" maxLength:"64"`
	Name   string `json:"name,omitempty" maxLength:"1024"`
	File   string `json:"file,omitempty" maxLength:"64"`
}

type syncUploadChunk struct {
	N    int    `json:"n"`
	Size int64  `json:"size"`
	Hash string `json:"hash"`
}

// syncUpload is a session as the API shows it (10.1, 10.3).
type syncUpload struct {
	ID        string            `json:"id"`
	State     string            `json:"state" enum:"open,finishing,finished"`
	Target    syncUploadTarget  `json:"target"`
	Size      int64             `json:"size"`
	Hash      string            `json:"hash"`
	ChunkSize int64             `json:"chunkSize"`
	Chunks    []syncUploadChunk `json:"chunks"`
	Expires   int64             `json:"expires" doc:"Microseconds since 1970"`
	Entry     *changes.Entry    `json:"entry,omitempty" doc:"The file a finished session made"`
}

type syncUploadStartInput struct {
	SyncEpoch
	Body struct {
		ID          string           `json:"id" minLength:"8" maxLength:"64" pattern:"^[A-Za-z0-9_-]+$"`
		Target      syncUploadTarget `json:"target"`
		Size        int64            `json:"size" minimum:"0"`
		Hash        string           `json:"hash" maxLength:"100"`
		ChunkSize   int64            `json:"chunkSize"`
		MTime       int64            `json:"mtime" minimum:"1"`
		Exec        *bool            `json:"exec,omitempty"`
		IfNoneMatch string           `json:"ifNoneMatch,omitempty" maxLength:"1"`
		IfMatch     string           `json:"ifMatch,omitempty" maxLength:"64"`
		IfHash      string           `json:"ifHash,omitempty" maxLength:"100"`
	}
}

type syncUploadOutput struct {
	Status int
	Body   struct {
		Upload syncUpload `json:"upload"`
	}
}

type syncUploadIDInput struct {
	ID string `path:"id" maxLength:"64"`
}

// syncFinishInput is a finish (10.5, 21.7): the session, and the
// device's epochs, judged with the ones the session was started with.
type syncFinishInput struct {
	SyncEpoch
	ID string `path:"id" maxLength:"64"`
}

type syncUploadChunkInput struct {
	ID   string `path:"id" maxLength:"64"`
	N    int    `path:"n"`
	Hash string `header:"X-Hearth-Hash" maxLength:"100"`
	streamBody
}

type syncUploadChunkOutput struct {
	Body struct {
		Chunk syncUploadChunk `json:"chunk"`
	}
}

// syncFinishOutput is a finish's answer: the entry (201 made, 200
// replaced), or 202 with the state while the join goes on.
type syncFinishOutput struct {
	Status     int
	RetryAfter string `header:"Retry-After"`
	ETag       string `header:"ETag"`
	FileID     string `header:"X-Hearth-File-Id"`
	Hash       string `header:"X-Hearth-Hash"`
	Seq        string `header:"X-Hearth-Seq"`
	Body       struct {
		Entry *changes.Entry `json:"entry,omitempty"`
		State string         `json:"state,omitempty"`
	}
}

type syncHashesInput struct {
	Body struct {
		Mount  string   `json:"mount" maxLength:"200"`
		Hashes []string `json:"hashes" maxItems:"1000"`
	}
}

type syncHave struct {
	Hash string `json:"hash"`
	ID   string `json:"id"`
	Size int64  `json:"size"`
}

type syncHashesOutput struct {
	Body struct {
		Have []syncHave `json:"have"`
	}
}

// syncUploadOf gives a session its shape, the entry of a finished one
// shaped for the person as a write's answer is.
func (s *Server) syncUploadOf(ctx context.Context, u files.User, se files.Session) (syncUpload, error) {
	out := syncUpload{ID: se.ID, State: se.State, Size: se.Size, Hash: changes.HashText(se.Hash), ChunkSize: se.ChunkSize,
		Chunks: make([]syncUploadChunk, 0, len(se.Chunks)), Expires: se.Expires.UnixMicro()}
	if se.Target.File != 0 {
		out.Target.File = changes.EntryID(se.Target.File)
	} else {
		out.Target.Parent, out.Target.Name = changes.EntryID(se.Target.Parent), se.Target.Name
	}
	for _, c := range se.Chunks {
		out.Chunks = append(out.Chunks, syncUploadChunk{N: c.N, Size: c.Size, Hash: changes.HashText(c.Hash)})
	}
	if se.Result != nil {
		loc, ok, err := s.feed.Shape(ctx, u, *se.Result)
		if err != nil {
			return out, err
		}
		if ok {
			out.Entry = &loc.Entry
		}
	}
	return out, nil
}

// syncUploadStart reads a start's body into what internal/files takes,
// refusing what is malformed (422) or lacks its condition (428).
func syncUploadStart(in *syncUploadStartInput) (files.SessionStart, error) {
	b := in.Body
	out := files.SessionStart{ID: b.ID, Size: b.Size, ChunkSize: b.ChunkSize, MTime: syncTime(b.MTime), Exec: b.Exec}
	if !syncTimeOK(b.MTime) {
		return out, errSyncInvalid
	}
	var err error
	if out.Hash, err = syncHash(b.Hash); err != nil || out.Hash == nil {
		return out, errSyncInvalid
	}
	if out.IfHash, err = syncHash(b.IfHash); err != nil {
		return out, err
	}
	create := b.Target.File == ""
	switch {
	case create && (b.Target.Parent == "" || b.Target.Name == ""), !create && (b.Target.Parent != "" || b.Target.Name != ""):
		return out, errSyncInvalid
	case create && b.IfNoneMatch == "":
		return out, errSyncPrecondRequired
	case create && (b.IfNoneMatch != "*" || b.IfMatch != "" || out.IfHash != nil):
		return out, errSyncInvalid
	case !create && b.IfMatch == "" && out.IfHash == nil:
		return out, errSyncPrecondRequired
	case !create && b.IfNoneMatch != "":
		return out, errSyncInvalid
	}
	if create {
		if out.Target.Parent, err = syncID(b.Target.Parent); err != nil {
			return out, err
		}
		if err := syncName(b.Target.Name); err != nil {
			return out, err
		}
		out.Target.Name, out.IfNoneMatch = b.Target.Name, true
	} else {
		if out.Target.File, err = syncID(b.Target.File); err != nil {
			return out, err
		}
		out.IfMatch = b.IfMatch
	}
	return out, nil
}

// syncFinished is a finish's answer, of an upload session of either kind
// (10.5, 21.7): 202 while the join goes on, else the entry made (201) or
// replaced (200) as a one-request write answers it.
func (s *Server) syncFinished(ctx context.Context, u files.User, f files.SessionFinish) (*syncFinishOutput, error) {
	out := &syncFinishOutput{}
	if f.Pending {
		out.Status, out.RetryAfter, out.Body.State = http.StatusAccepted, strconv.Itoa(int(f.Retry.Seconds())), "finishing"
		return out, nil
	}
	status := http.StatusOK
	if f.Done.Created {
		status = http.StatusCreated
	}
	a, err := s.syncAnswer(ctx, u, f.Done.Row, status)
	if err != nil {
		return nil, err
	}
	out.Status, out.ETag, out.FileID, out.Hash, out.Seq = a.Status, a.ETag, a.FileID, a.Hash, a.Seq
	out.Body.Entry = &a.Body.Entry
	return out, nil
}

func (s *Server) registerSyncUploads(op func(id, method, path, summary string) huma.Operation) {
	start := op("upload-start", http.MethodPost, "/uploads", "Start an upload session, or find the one started with this id")
	start.DefaultStatus = http.StatusCreated
	register(s, start, Sync, func(ctx context.Context, in *syncUploadStartInput) (*syncUploadOutput, error) {
		u := syncFiles(ctx)
		ctx, err := s.syncEpochs(ctx, in.Epoch)
		if err != nil {
			return nil, err
		}
		st, err := syncUploadStart(in)
		if err != nil {
			return nil, err
		}
		se, created, err := s.files.StartSession(ctx, u, st)
		if err != nil {
			return nil, s.syncRefusal(ctx, u, err)
		}
		out := &syncUploadOutput{Status: http.StatusOK}
		if created {
			out.Status = http.StatusCreated
		}
		out.Body.Upload, err = s.syncUploadOf(ctx, u, se)
		return out, err
	})

	register(s, op("upload-chunk", http.MethodPut, "/uploads/{id}/{n}", "Send chunk n of an upload session"), Sync,
		func(ctx context.Context, in *syncUploadChunkInput) (*syncUploadChunkOutput, error) {
			if in.size < 0 {
				return nil, errSyncLengthRequired
			}
			if in.size > files.SessionChunkMax {
				return nil, errSyncTooLarge.With(map[string]int64{"limit": files.SessionChunkMax})
			}
			sum, err := syncHash(in.Hash)
			if err != nil || sum == nil {
				return nil, errSyncInvalid
			}
			c, err := s.files.PutSessionChunk(ctx, syncFiles(ctx), in.ID, in.N, in.body, in.size, sum)
			if err != nil {
				return nil, err
			}
			out := &syncUploadChunkOutput{}
			out.Body.Chunk = syncUploadChunk{N: c.N, Size: c.Size, Hash: changes.HashText(c.Hash)}
			return out, nil
		})

	register(s, op("upload-status", http.MethodGet, "/uploads/{id}", "An upload session: its state and the chunks stored"), Sync,
		func(ctx context.Context, in *syncUploadIDInput) (*syncUploadOutput, error) {
			u := syncFiles(ctx)
			se, err := s.files.SessionStatus(ctx, u, in.ID)
			if err != nil {
				return nil, err
			}
			out := &syncUploadOutput{Status: http.StatusOK}
			out.Body.Upload, err = s.syncUploadOf(ctx, u, se)
			return out, err
		})

	register(s, op("upload-finish", http.MethodPost, "/uploads/{id}/finish", "Join an upload session's chunks into its file; safe to ask again"), Sync,
		func(ctx context.Context, in *syncFinishInput) (*syncFinishOutput, error) {
			u := syncFiles(ctx)
			ctx, err := s.syncEpochs(ctx, in.Epoch)
			if err != nil {
				return nil, err
			}
			f, err := s.files.FinishSession(ctx, u, in.ID)
			if err != nil {
				return nil, s.syncRefusal(ctx, u, err)
			}
			return s.syncFinished(ctx, u, f)
		})

	abort := op("upload-abort", http.MethodDelete, "/uploads/{id}", "Abort an upload session and drop its chunks")
	abort.DefaultStatus = http.StatusNoContent
	register(s, abort, Sync, func(ctx context.Context, in *syncUploadIDInput) (*empty, error) {
		return &empty{}, s.files.AbortSession(ctx, syncFiles(ctx), in.ID)
	})

	register(s, op("hashes-have", http.MethodPost, "/hashes/have", "Which of these contents a mount has now, one file each"), Sync,
		func(ctx context.Context, in *syncHashesInput) (*syncHashesOutput, error) {
			if len(in.Body.Hashes) > files.HashesMax {
				return nil, errSyncInvalid
			}
			sums := make([][]byte, 0, len(in.Body.Hashes))
			for _, h := range in.Body.Hashes {
				sum, err := syncHash(h)
				if err != nil || sum == nil {
					return nil, errSyncInvalid
				}
				sums = append(sums, sum)
			}
			have, err := s.feed.HaveHashes(ctx, syncFiles(ctx), in.Body.Mount, sums)
			if err != nil {
				return nil, err
			}
			out := &syncHashesOutput{}
			out.Body.Have = make([]syncHave, 0, len(have))
			for _, h := range have {
				out.Body.Have = append(out.Body.Have, syncHave{Hash: changes.HashText(h.Hash), ID: changes.EntryID(h.ID), Size: h.Size})
			}
			return out, nil
		})
}
