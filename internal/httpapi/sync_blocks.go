package httpapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/blocks"
	"hearth/internal/changes"
	"hearth/internal/files"
)

// The sync API's block transfer (docs/sync-api.md section 21, feature
// `blocks`): thin handlers over internal/files (blocks.go,
// blocksession.go, blockbuild.go, blockcut.go). The rules (which chunks
// the server has, the build, the commit) live there; this file reads the
// contract's fields, refuses what is malformed before anything is read,
// and gives the answers their shape.
//
// A block upload is an upload session of another kind: its finish and
// abort answer exactly as section 10's (sync_uploads.go), and each door
// knows only its own kind of session.

// syncManifestMax bounds a start's body, as sent and as unpacked: a
// manifest of blocksChunksMax chunks is about 9 MB of JSON (21.4), and a
// compressed body must not unpack to more than a manifest can be.
const syncManifestMax = 16 << 20

// syncManifest is a manifest as the contract writes it (21.4).
type syncManifest struct {
	Chunker string            `json:"chunker"`
	Size    int64             `json:"size"`
	Hash    string            `json:"hash"`
	Hashes  chunkList[string] `json:"hashes"`
	Sizes   chunkList[int64]  `json:"sizes"`
}

// chunkList is one of a manifest's two lists and sourceList the start's
// list of mounts, each read with its limit: a request's list is never
// held longer than it may be (blocksChunksMax, blocksSourcesMax), however
// many elements the body names. Without this a few kilobytes of
// compressed body could unpack into millions of empty elements before
// anything counted them.
type (
	chunkList[T string | int64] []T
	sourceList                  []string
)

// errManifestTooLong and errSourcesTooMany are lists with more elements
// than they may hold.
var (
	errManifestTooLong = errors.New("sync: a manifest's list is longer than blocksChunksMax")
	errSourcesTooMany  = errors.New("sync: more sources than blocksSourcesMax")
)

func (l *chunkList[T]) UnmarshalJSON(raw []byte) error {
	out, err := readList[T](raw, blocks.ChunksMax, errManifestTooLong)
	if err == nil {
		*l = out
	}
	return err
}

func (l *sourceList) UnmarshalJSON(raw []byte) error {
	out, err := readList[string](raw, blocks.SourcesMax, errSourcesTooMany)
	if err == nil {
		*l = out
	}
	return err
}

// readList reads a JSON list of at most limit elements, one element at a
// time (null is an empty list, as for any list field); tooMany is the
// error of a longer one, answered before the rest is read.
func readList[T any](raw []byte, limit int, tooMany error) ([]T, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	switch tok, err := dec.Token(); {
	case err != nil:
		return nil, err
	case tok == nil:
		return nil, nil
	case tok != json.Delim('['):
		return nil, errors.New("sync: not a list")
	}
	out := make([]T, 0, min(limit, 1024))
	for dec.More() {
		if len(out) == limit {
			return nil, tooMany
		}
		var v T
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// syncBlockStartBody is the body of a start (21.5).
type syncBlockStartBody struct {
	ID          string           `json:"id"`
	Target      syncUploadTarget `json:"target"`
	Manifest    syncManifest     `json:"manifest"`
	MTime       int64            `json:"mtime"`
	Exec        *bool            `json:"exec,omitempty"`
	IfNoneMatch string           `json:"ifNoneMatch,omitempty"`
	IfMatch     string           `json:"ifMatch,omitempty"`
	IfHash      string           `json:"ifHash,omitempty"`
	Sources     sourceList       `json:"sources,omitempty"`
}

// syncBlockStartInput reads the start's body itself: it is the one
// request of this API that may come compressed (21.4), and it may be
// larger than the bodies Huma buffers.
type syncBlockStartInput struct {
	SyncEpoch
	Encoding string `header:"Content-Encoding" maxLength:"20" enum:"gzip,identity,"`
	streamBody
}

// syncBlockUpload is a block upload as the API shows it (21.5, 21.7).
type syncBlockUpload struct {
	ID      string         `json:"id"`
	State   string         `json:"state" enum:"open,finishing,finished"`
	Kind    string         `json:"kind" enum:"blocks"`
	Need    []int          `json:"need" doc:"Indexes into the manifest of the chunks still to send"`
	Expires int64          `json:"expires" doc:"Microseconds since 1970"`
	Entry   *changes.Entry `json:"entry,omitempty" doc:"The file a finished session made"`
}

type syncBlockUploadOutput struct {
	Status int
	Body   struct {
		Upload syncBlockUpload `json:"upload"`
	}
}

type syncBlockChunkInput struct {
	ID    string `path:"id" maxLength:"64"`
	Index int    `path:"index"`
	Hash  string `header:"X-Hearth-Hash" maxLength:"100"`
	streamBody
}

type syncBlockChunk struct {
	Index int    `json:"index"`
	Size  int64  `json:"size"`
	Hash  string `json:"hash"`
}

type syncBlockChunkOutput struct {
	Body struct {
		Chunk syncBlockChunk `json:"chunk"`
	}
}

type syncManifestInput struct {
	ID      string `path:"id" maxLength:"64"`
	IfMatch string `header:"If-Match" maxLength:"200"`
}

// syncManifestOutput is a manifest request's answer (21.8): the manifest
// (200), or 202 with the state while the server cuts the file.
type syncManifestOutput struct {
	Status     int
	RetryAfter string `header:"Retry-After"`
	ETag       string `header:"ETag"`
	Body       struct {
		ID       string        `json:"id,omitempty"`
		ETag     string        `json:"etag,omitempty"`
		Manifest *syncManifest `json:"manifest,omitempty"`
		State    string        `json:"state,omitempty" enum:"computing"`
	}
}

// syncManifestRetry is the Retry-After of a manifest being computed, in
// seconds: cutting reads the file once, some hundred megabytes a second.
const syncManifestRetry = 5

// manifestInvalid is 422 `manifest_invalid` with the rule broken.
func manifestInvalid(reason string) error {
	return files.ErrManifestInvalid.With(map[string]string{"reason": reason})
}

// readManifest turns the contract's manifest into the chunker's, refusing
// one of another chunker or with a malformed hash. The rules of 21.4
// themselves are checked by internal/files with the start.
func readManifest(in syncManifest) (blocks.Manifest, error) {
	var m blocks.Manifest
	if in.Chunker != blocks.Name {
		return m, manifestInvalid("chunker")
	}
	whole, err := syncHash(in.Hash)
	if err != nil || whole == nil {
		return m, manifestInvalid("hash")
	}
	if len(in.Hashes) != len(in.Sizes) {
		return m, manifestInvalid("lengths")
	}
	// A backstop: a list read from JSON is held to this already
	// (chunkList), and this keeps any other maker of a syncManifest to it.
	if len(in.Hashes) > blocks.ChunksMax {
		return m, manifestInvalid("chunks")
	}
	m.Size = in.Size
	copy(m.Hash[:], whole)
	m.Hashes, m.Sizes = make([][blocks.HashSize]byte, len(in.Hashes)), make([]uint32, len(in.Sizes))
	for i, h := range in.Hashes {
		sum, err := syncHash(h)
		if err != nil || sum == nil {
			return m, manifestInvalid("hash")
		}
		copy(m.Hashes[i][:], sum)
		if in.Sizes[i] < 1 || in.Sizes[i] > blocks.Max {
			return m, manifestInvalid("size")
		}
		m.Sizes[i] = uint32(in.Sizes[i])
	}
	return m, nil
}

// writeManifest is the chunker's manifest as the contract writes it.
func writeManifest(m blocks.Manifest) *syncManifest {
	out := &syncManifest{Chunker: blocks.Name, Size: m.Size, Hash: changes.HashText(m.Hash[:]),
		Hashes: make(chunkList[string], len(m.Hashes)), Sizes: make(chunkList[int64], len(m.Sizes))}
	for i := range m.Hashes {
		out.Hashes[i], out.Sizes[i] = changes.HashText(m.Hashes[i][:]), int64(m.Sizes[i])
	}
	return out
}

// readBlockStart reads a start's body: JSON, plain or gzip (21.4), at
// most syncManifestMax bytes either way, with no field this server does
// not know (0.3: a server ignores nothing).
func readBlockStart(in *syncBlockStartInput) (syncBlockStartBody, error) {
	var b syncBlockStartBody
	if in.size > syncManifestMax {
		return b, errSyncTooLarge.With(map[string]int64{"limit": syncManifestMax})
	}
	var r io.Reader = io.LimitReader(in.body, syncManifestMax+1)
	if in.Encoding == "gzip" {
		zr, err := gzip.NewReader(r)
		if err != nil {
			return b, errSyncBadRequest
		}
		defer zr.Close()
		r = zr
	}
	raw, err := io.ReadAll(io.LimitReader(r, syncManifestMax+1))
	if err != nil {
		return b, errSyncBadRequest
	}
	if len(raw) > syncManifestMax {
		return b, errSyncTooLarge.With(map[string]int64{"limit": syncManifestMax})
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); errors.Is(err, errManifestTooLong) {
		return b, manifestInvalid("chunks")
	} else if err != nil {
		// Any other decoding error: a wrong type, an unknown field, bad
		// syntax, or more sources than blocksSourcesMax (sourceList).
		return b, errSyncInvalid
	}
	if dec.More() {
		return b, errSyncInvalid
	}
	return b, nil
}

// syncBlockStart reads a start into what internal/files takes, refusing
// what is malformed (422) or lacks its condition (428), by the same rules
// as section 10's start for everything the two share.
func syncBlockStart(in *syncBlockStartInput) (files.BlockStart, error) {
	var out files.BlockStart
	b, err := readBlockStart(in)
	if err != nil {
		return out, err
	}
	// The shared fields through section 10's own reader: one set of rules
	// for the id, the target and the conditions. Its size, hash and chunk
	// size are the manifest's here and are not read from it.
	shared := &syncUploadStartInput{}
	shared.Body.ID, shared.Body.Target, shared.Body.MTime, shared.Body.Exec = b.ID, b.Target, b.MTime, b.Exec
	shared.Body.IfNoneMatch, shared.Body.IfMatch, shared.Body.IfHash = b.IfNoneMatch, b.IfMatch, b.IfHash
	shared.Body.Hash = b.Manifest.Hash
	if out.Manifest, err = readManifest(b.Manifest); err != nil {
		return out, err
	}
	// The sources' count is a backstop: readBlockStart's sourceList has
	// refused a longer list already.
	if b.MTime < 1 || len(b.ID) > 64 || len(b.Sources) > blocks.SourcesMax {
		return out, errSyncInvalid
	}
	st, err := syncUploadStart(shared)
	if err != nil {
		return out, err
	}
	out.ID, out.Target, out.MTime, out.Exec = st.ID, st.Target, st.MTime, st.Exec
	out.IfNoneMatch, out.IfMatch, out.IfHash, out.Sources = st.IfNoneMatch, st.IfMatch, st.IfHash, b.Sources
	return out, nil
}

// syncBlockUploadOf gives a block upload its shape, the entry of a
// finished one shaped for the person as a write's answer is.
func (s *Server) syncBlockUploadOf(ctx context.Context, u files.User, se files.BlockSession) (syncBlockUpload, error) {
	out := syncBlockUpload{ID: se.ID, State: se.State, Kind: "blocks", Need: se.Need, Expires: se.Expires.UnixMicro()}
	if out.Need == nil {
		out.Need = []int{}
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

func (s *Server) registerSyncBlocks(op func(id, method, path, summary string) huma.Operation) {
	start := op("blocks-start", http.MethodPost, "/blocks/uploads", "Start a block upload with the file's manifest, or find the one started with this id")
	start.DefaultStatus = http.StatusCreated
	register(s, start, Sync, func(ctx context.Context, in *syncBlockStartInput) (*syncBlockUploadOutput, error) {
		u := syncFiles(ctx)
		ctx, err := s.syncEpochs(ctx, in.Epoch)
		if err != nil {
			return nil, err
		}
		st, err := syncBlockStart(in)
		if err != nil {
			return nil, err
		}
		se, created, err := s.files.StartBlockSession(ctx, u, st)
		if err != nil {
			return nil, s.syncRefusal(ctx, u, err)
		}
		out := &syncBlockUploadOutput{Status: http.StatusOK}
		if created {
			out.Status = http.StatusCreated
		}
		out.Body.Upload, err = s.syncBlockUploadOf(ctx, u, se)
		return out, err
	})

	register(s, op("blocks-chunk", http.MethodPut, "/blocks/uploads/{id}/chunks/{index}", "Send the chunk at an index of a block upload's manifest"), Sync,
		func(ctx context.Context, in *syncBlockChunkInput) (*syncBlockChunkOutput, error) {
			if in.size < 0 {
				return nil, errSyncLengthRequired
			}
			if in.size > blocks.Max {
				return nil, errSyncTooLarge.With(map[string]int64{"limit": blocks.Max})
			}
			sum, err := syncHash(in.Hash)
			if err != nil || sum == nil {
				return nil, errSyncInvalid
			}
			c, err := s.files.PutBlockChunk(ctx, syncFiles(ctx), in.ID, in.Index, in.body, in.size, sum)
			if err != nil {
				return nil, err
			}
			out := &syncBlockChunkOutput{}
			out.Body.Chunk = syncBlockChunk{Index: c.Index, Size: c.Size, Hash: changes.HashText(c.Hash)}
			return out, nil
		})

	register(s, op("blocks-status", http.MethodGet, "/blocks/uploads/{id}", "A block upload: its state and the chunks still to send"), Sync,
		func(ctx context.Context, in *syncUploadIDInput) (*syncBlockUploadOutput, error) {
			u := syncFiles(ctx)
			se, err := s.files.BlockSessionStatus(ctx, u, in.ID)
			if err != nil {
				return nil, err
			}
			out := &syncBlockUploadOutput{Status: http.StatusOK}
			out.Body.Upload, err = s.syncBlockUploadOf(ctx, u, se)
			return out, err
		})

	register(s, op("blocks-finish", http.MethodPost, "/blocks/uploads/{id}/finish", "Build a block upload's file from its chunks and commit it; safe to ask again"), Sync,
		func(ctx context.Context, in *syncFinishInput) (*syncFinishOutput, error) {
			u := syncFiles(ctx)
			ctx, err := s.syncEpochs(ctx, in.Epoch)
			if err != nil {
				return nil, err
			}
			f, err := s.files.FinishBlockSession(ctx, u, in.ID)
			if err != nil {
				return nil, s.syncRefusal(ctx, u, err)
			}
			return s.syncFinished(ctx, u, f)
		})

	abort := op("blocks-abort", http.MethodDelete, "/blocks/uploads/{id}", "Abort a block upload and drop its chunks")
	abort.DefaultStatus = http.StatusNoContent
	register(s, abort, Sync, func(ctx context.Context, in *syncUploadIDInput) (*empty, error) {
		return &empty{}, s.files.AbortBlockSession(ctx, syncFiles(ctx), in.ID)
	})

	register(s, op("manifest", http.MethodGet, "/files/{id}/manifest", "A file's manifest (its chunks by content), of the version named by If-Match"), Sync,
		func(ctx context.Context, in *syncManifestInput) (*syncManifestOutput, error) {
			u := syncFiles(ctx)
			id, err := syncID(in.ID)
			if err != nil {
				return nil, err
			}
			etag, err := syncEtag(in.IfMatch)
			if err != nil {
				return nil, err
			}
			if etag == "" {
				return nil, errSyncPrecondRequired
			}
			fm, err := s.files.ManifestOf(ctx, u, id, etag)
			if err != nil {
				return nil, s.syncRefusal(ctx, u, err)
			}
			out := &syncManifestOutput{Status: http.StatusOK}
			if fm.Computing {
				out.Status, out.RetryAfter, out.Body.State = http.StatusAccepted, strconv.Itoa(syncManifestRetry), "computing"
				return out, nil
			}
			out.ETag = `"` + fm.Row.Etag + `"`
			out.Body.ID, out.Body.ETag, out.Body.Manifest = changes.EntryID(fm.Row.ID), fm.Row.Etag, writeManifest(fm.Manifest)
			return out, nil
		})
}
