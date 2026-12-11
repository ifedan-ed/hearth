package httpapi

// The sync API (docs/sync-api.md): what Hearth's own sync engine asks
// the server. Every handler is thin: the feed (internal/changes) answers
// the reads, the files service (internal/files) does the writes, and
// internal/auth keeps the devices. Who may call what is decided once, in
// syncaccess.go. The answers carry the contract's JSON names exactly;
// docs/sync-api.md is the one text both this server and the engine are
// built from, so a change here starts with a change there.

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/auth"
	"hearth/internal/blocks"
	"hearth/internal/changes"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/theming"
)

// syncFeatures are the named features this server offers (section 2).
// A feature is listed only once everything it names is built and live:
// a client never calls an operation of a feature that is not listed.
var syncFeatures = []string{"feed", "wait", "uploads", "hashes", "copy", "exec", "blocks", "grant-browser", "epoch-writes", "policy-events", "batch"}

// syncLimits are the limits a client reads from hello and keeps none of
// its own (section 2). Sizes in bytes, times in seconds.
type syncLimits struct {
	PageMax         int   `json:"pageMax"`
	WaitMax         int   `json:"waitMax"`
	BodyMax         int64 `json:"bodyMax"`
	ChunkMin        int64 `json:"chunkMin"`
	ChunkMax        int64 `json:"chunkMax"`
	ChunksMax       int   `json:"chunksMax"`
	UploadTTL       int   `json:"uploadTtl"`
	NameBytesMax    int   `json:"nameBytesMax"`
	HashesMax       int   `json:"hashesMax"`
	GoneDays        int   `json:"goneDays"`
	TokenRotateDays int   `json:"tokenRotateDays"`
	// Block transfer's (section 21.2): the one chunker spoken, the least
	// size of a file that travels by blocks, the most chunks of a
	// manifest, the most other mounts an upload may name.
	BlocksChunker    string `json:"blocksChunker"`
	BlocksMinFile    int64  `json:"blocksMinFile"`
	BlocksChunksMax  int    `json:"blocksChunksMax"`
	BlocksSourcesMax int    `json:"blocksSourcesMax"`
	// Batches of small files (section 22): the most files in one batch,
	// and the most bytes of file content in one, either way.
	BatchFilesMax int   `json:"batchFilesMax"`
	BatchBytesMax int64 `json:"batchBytesMax"`
}

// The fixed limits of version 1 (bodyMax is also the proxy's body limit:
// deploy/caddy, docs/sync-api.md section 20). An upload session's are
// internal/files' own, which keeps the sessions.
const (
	syncBodyMax   = files.SessionChunkMax
	syncChunkMin  = files.SessionChunkMin
	syncChunksMax = files.SessionChunksMax
	syncUploadTTL = int(files.SessionTTL / time.Second)
	syncNameMax   = 250
	syncHashesMax = files.HashesMax
)

type syncHelloOutput struct {
	Body struct {
		InstanceID string     `json:"instanceId"`
		Name       string     `json:"name"`
		API        syncRange  `json:"api"`
		Features   []string   `json:"features"`
		Limits     syncLimits `json:"limits"`
		Time       int64      `json:"time" doc:"The server's clock, microseconds since 1970"`
	}
}

type syncRange struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

// syncDeviceBrief is a device as the device's own answers show it (3.3).
type syncDeviceBrief struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Client   string `json:"client"`
	Created  int64  `json:"created"`
}

func briefOf(d auth.SyncDevice) syncDeviceBrief {
	return syncDeviceBrief{ID: d.APIID(), Name: d.Name, Platform: d.Platform, Client: d.Client, Created: d.Created.UnixMicro()}
}

type syncGrantInput struct {
	Body struct {
		Name      string `json:"name" minLength:"1" maxLength:"200"`
		Platform  string `json:"platform" enum:"linux,macos,windows,ios,android"`
		Client    string `json:"client" minLength:"1" maxLength:"100"`
		Challenge string `json:"challenge" minLength:"43" maxLength:"43" doc:"base64url SHA-256 of the client's verifier"`
		Approval  string `json:"approval,omitempty" enum:"browser,code" doc:"how the person approves: Allow in the browser, or the code the device shows (the default)"`
	}
}

type syncGrantOutput struct {
	Body struct {
		Grant     string `json:"grant"`
		Code      string `json:"code,omitempty" doc:"what a code grant's device shows; a browser grant has none"`
		VerifyURL string `json:"verifyUrl"`
		ExpiresIn int    `json:"expiresIn"`
		Interval  int    `json:"interval"`
	}
}

type syncTokenInput struct {
	Body struct {
		Grant    string `json:"grant" maxLength:"64"`
		Verifier string `json:"verifier" maxLength:"128"`
	}
}

type syncUserBrief struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
}

type syncTokenOutput struct {
	Status int
	Body   struct {
		State      string           `json:"state,omitempty" doc:"pending, while nobody decided (202)"`
		Token      string           `json:"token,omitempty"`
		Device     *syncDeviceBrief `json:"device,omitempty"`
		User       *syncUserBrief   `json:"user,omitempty"`
		Scopes     []string         `json:"scopes,omitempty"`
		InstanceID string           `json:"instanceId,omitempty"`
	}
}

type syncRotateOutput struct {
	Body struct {
		Token string `json:"token"`
	}
}

type syncRegisterInput struct {
	Body struct {
		Name     string `json:"name" minLength:"1" maxLength:"200"`
		Platform string `json:"platform" enum:"linux,macos,windows,ios,android"`
		Client   string `json:"client" minLength:"1" maxLength:"100"`
	}
}

type syncDeviceOutput struct {
	Body struct {
		Device syncDeviceBrief `json:"device"`
	}
}

type syncRenameInput struct {
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"200"`
	}
}

type syncMountsOutput struct{ Body changes.Mounts }

type syncChangesInput struct {
	Mount  string `query:"mount" required:"true" maxLength:"100"`
	Cursor string `query:"cursor" required:"true" maxLength:"512"`
	Limit  int    `query:"limit" minimum:"1" maximum:"1000"`
}

type syncChangesOutput struct{ Body changes.ChangesPage }

type syncTreeInput struct {
	Mount string `query:"mount" required:"true" maxLength:"100"`
	Root  string `query:"root" maxLength:"64"`
	Page  string `query:"page" maxLength:"512"`
	Limit int    `query:"limit" minimum:"1" maximum:"1000"`
}

type syncTreeOutput struct{ Body changes.TreePage }

type syncEntryInput struct {
	ID string `path:"id" maxLength:"64"`
}

// syncLock is a lock on an entry as the sync API shows it (6.5).
type syncLock struct {
	Kind  string `json:"kind" enum:"webdav,office,checkout"`
	By    string `json:"by"`
	Until *int64 `json:"until"`
}

type syncEntryOutput struct {
	Body struct {
		Mount string        `json:"mount"`
		Entry changes.Entry `json:"entry"`
		Lock  *syncLock     `json:"lock"`
	}
}

type syncWaitInput struct {
	Body struct {
		Cursors   map[string]string `json:"cursors" minProperties:"1" maxProperties:"200"`
		MountsTag string            `json:"mountsTag" maxLength:"100"`
		Wait      int               `json:"wait" minimum:"0" maximum:"55"`
	}
}

type syncWaitOutput struct{ Body changes.WaitResult }

type syncAckInput struct {
	Body struct {
		Cursors map[string]string `json:"cursors" maxProperties:"200"`
	}
}

// syncFiles is the files service's user for a sync principal.
func syncFiles(ctx context.Context) files.User {
	p := principal(ctx)
	return files.User{ID: p.User.ID, Username: p.User.Username, Guest: p.User.Kind == "guest"}
}

// feedErr turns the feed's expiry into the contract's 410 with its
// details (14.3); anything else passes.
func feedErr(err error) error {
	var exp *changes.ExpiredError
	if errors.As(err, &exp) {
		return exp.Fault().With(map[string]string{"reason": exp.Reason, "epoch": exp.Epoch})
	}
	return err
}

func (s *Server) registerSync() {
	tags := []string{"Sync"}
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: "sync-" + id, Method: method, Path: "/sync" + path, Tags: tags, Summary: summary}
	}

	register(s, op("hello", http.MethodGet, "/hello", "Discovery: the instance, the versions and features spoken, the limits"), syncHello,
		func(ctx context.Context, _ *empty) (*syncHelloOutput, error) {
			out := &syncHelloOutput{}
			id, err := s.instance(ctx)
			if err != nil {
				return nil, err
			}
			name := theming.DefaultName
			if s.theming != nil {
				if in, err := s.theming.Instance(ctx); err == nil && in.Name != "" {
					name = in.Name
				}
			}
			out.Body.InstanceID, out.Body.Name = id, name
			out.Body.API = syncRange{Min: SyncAPIVersion, Max: SyncAPIVersion}
			out.Body.Features = syncFeatures
			out.Body.Limits = syncLimits{PageMax: changes.PageMax, WaitMax: changes.WaitMax, BodyMax: syncBodyMax, ChunkMin: syncChunkMin,
				ChunkMax: syncBodyMax, ChunksMax: syncChunksMax, UploadTTL: syncUploadTTL, NameBytesMax: syncNameMax,
				HashesMax: syncHashesMax, GoneDays: s.cfg.Files.SyncGoneDays, TokenRotateDays: auth.SyncTokenRotateDays,
				BlocksChunker: blocks.Name, BlocksMinFile: blocks.MinFile, BlocksChunksMax: blocks.ChunksMax, BlocksSourcesMax: blocks.SourcesMax,
				BatchFilesMax: syncBatchFilesMax, BatchBytesMax: syncBatchBytesMax}
			out.Body.Time = time.Now().UnixMicro()
			return out, nil
		})

	grant := op("grant", http.MethodPost, "/device/grants", "Start connecting a device: the person confirms it in their browser")
	grant.DefaultStatus = http.StatusCreated
	grant.MaxBodyBytes = 4 << 10
	register(s, grant, SyncOpen, func(ctx context.Context, in *syncGrantInput) (*syncGrantOutput, error) {
		g, err := s.auth.StartGrant(ctx, clientOf(ctx), auth.GrantRequest{Name: in.Body.Name, Platform: in.Body.Platform,
			Client: in.Body.Client, Challenge: in.Body.Challenge, Approval: in.Body.Approval})
		if err != nil {
			return nil, err
		}
		out := &syncGrantOutput{}
		out.Body.Grant, out.Body.Code, out.Body.VerifyURL = g.ID, g.Code, s.cfg.Origin()+"/connect/"+g.ID
		out.Body.ExpiresIn, out.Body.Interval = g.ExpiresIn, g.Interval
		return out, nil
	})

	token := op("token", http.MethodPost, "/device/token", "Collect a connected device's token (polled every interval)")
	token.MaxBodyBytes = 4 << 10
	register(s, token, SyncOpen, func(ctx context.Context, in *syncTokenInput) (*syncTokenOutput, error) {
		got, err := s.auth.CollectToken(ctx, in.Body.Grant, in.Body.Verifier)
		out := &syncTokenOutput{Status: http.StatusOK}
		if errors.Is(err, auth.ErrGrantPending) {
			out.Status, out.Body.State = http.StatusAccepted, "pending"
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		id, err := s.instance(ctx)
		if err != nil {
			return nil, err
		}
		dev := briefOf(got.Device)
		out.Body.Token, out.Body.Device, out.Body.Scopes, out.Body.InstanceID = got.Token, &dev, []string{"sync"}, id
		out.Body.User = &syncUserBrief{ID: changes.EntryID(got.User.ID), Username: got.User.Username, DisplayName: got.User.DisplayName}
		return out, nil
	})

	register(s, op("rotate", http.MethodPost, "/device/token/rotate", "A new token for this device; the old one works until the new one is used"), Sync,
		func(ctx context.Context, _ *empty) (*syncRotateOutput, error) {
			t, err := s.auth.RotateSyncToken(ctx, syncDevice(ctx))
			if err != nil {
				return nil, err
			}
			out := &syncRotateOutput{}
			out.Body.Token = t
			return out, nil
		})

	devices := op("register", http.MethodPost, "/devices", "Register the device a phone app session or an app password speaks for")
	devices.DefaultStatus = http.StatusCreated
	devices.MaxBodyBytes = 4 << 10
	register(s, devices, SyncRegister, func(ctx context.Context, in *syncRegisterInput) (*syncDeviceOutput, error) {
		p := principal(ctx)
		kind, sessID := auth.DevicePassword, ""
		if p.Session != nil {
			kind, sessID = auth.DeviceApp, p.Session.ID
		}
		d, err := s.auth.RegisterSyncDevice(ctx, p.User.ID, kind, p.AppPasswordID, sessID, in.Body.Name, in.Body.Platform, in.Body.Client)
		if err != nil {
			return nil, err
		}
		out := &syncDeviceOutput{}
		out.Body.Device = briefOf(d)
		return out, nil
	})

	register(s, op("device", http.MethodGet, "/device", "This device"), Sync,
		func(ctx context.Context, _ *empty) (*syncDeviceOutput, error) {
			out := &syncDeviceOutput{}
			out.Body.Device = briefOf(syncDevice(ctx))
			return out, nil
		})
	register(s, op("device-rename", http.MethodPatch, "/device", "Rename this device"), Sync,
		func(ctx context.Context, in *syncRenameInput) (*syncDeviceOutput, error) {
			d, err := s.auth.RenameSyncDevice(ctx, syncDevice(ctx), in.Body.Name)
			if err != nil {
				return nil, err
			}
			out := &syncDeviceOutput{}
			out.Body.Device = briefOf(d)
			return out, nil
		})
	disconnect := op("device-disconnect", http.MethodDelete, "/device", "Disconnect this device")
	disconnect.DefaultStatus = http.StatusNoContent
	register(s, disconnect, Sync, func(ctx context.Context, _ *empty) (*empty, error) {
		d := syncDevice(ctx)
		return &empty{}, s.auth.RemoveSyncDevice(ctx, d.UserID, d.ID)
	})

	register(s, op("mounts", http.MethodGet, "/mounts", "The person's mounts: the parts of their tree, each synced on its own"), Sync,
		func(ctx context.Context, _ *empty) (*syncMountsOutput, error) {
			m, err := s.feed.Mounts(ctx, syncFiles(ctx))
			if _, refused := fault.As(err); err != nil && !refused && ctx.Err() == nil {
				// The list could not be read whole (the database): 503 and
				// nothing else, never a list with a mount left out (R31).
				s.log.ErrorContext(ctx, "sync: mounts unreadable", "err", err)
				return nil, files.ErrUnavailable
			}
			if err != nil {
				return nil, err
			}
			return &syncMountsOutput{Body: m}, nil
		})

	register(s, op("changes", http.MethodGet, "/changes", "What changed in a mount since a cursor"), Sync,
		func(ctx context.Context, in *syncChangesInput) (*syncChangesOutput, error) {
			p, err := s.feed.Changes(ctx, syncFiles(ctx), in.Mount, in.Cursor, in.Limit)
			if err != nil {
				return nil, feedErr(err)
			}
			return &syncChangesOutput{Body: p}, nil
		})

	register(s, op("tree", http.MethodGet, "/tree", "A mount, or a folder in it, listed in pages, with the cursor to follow it from"), Sync,
		func(ctx context.Context, in *syncTreeInput) (*syncTreeOutput, error) {
			p, err := s.feed.Tree(ctx, syncFiles(ctx), in.Mount, in.Root, in.Page, in.Limit)
			if err != nil {
				return nil, feedErr(err)
			}
			return &syncTreeOutput{Body: p}, nil
		})

	register(s, op("entry", http.MethodGet, "/files/{id}", "One entry as it is now, and the lock on it"), Sync,
		func(ctx context.Context, in *syncEntryInput) (*syncEntryOutput, error) {
			u := syncFiles(ctx)
			loc, err := s.feed.Locate(ctx, u, in.ID)
			if err != nil {
				return nil, err
			}
			out := &syncEntryOutput{}
			out.Body.Mount, out.Body.Entry = loc.Mount, loc.Entry
			if out.Body.Lock, err = s.syncLockOf(ctx, u, in.ID); err != nil {
				return nil, err
			}
			return out, nil
		})

	register(s, op("wait", http.MethodPost, "/wait", "Wait for a change in any of the named mounts (one long poll for all)"), Sync,
		func(ctx context.Context, in *syncWaitInput) (*syncWaitOutput, error) {
			d := syncDevice(ctx)
			live := func(ctx context.Context) error { return s.auth.SyncDeviceLive(ctx, d) }
			r, err := s.feed.Wait(ctx, syncFiles(ctx), in.Body.Cursors, in.Body.MountsTag, time.Duration(in.Body.Wait)*time.Second, live)
			if err != nil {
				return nil, err
			}
			return &syncWaitOutput{Body: r}, nil
		})

	s.registerSyncReads(op)
	s.registerSyncWrites(op)
	s.registerSyncUploads(op)
	s.registerSyncBlocks(op)
	s.registerSyncBatches(op)

	ack := op("ack", http.MethodPost, "/ack", "How far this device has durably applied each mount (advice)")
	ack.DefaultStatus = http.StatusNoContent
	register(s, ack, Sync, func(ctx context.Context, in *syncAckInput) (*empty, error) {
		return &empty{}, s.feed.Ack(ctx, syncFiles(ctx), syncDevice(ctx).ID, in.Body.Cursors)
	})
}

// syncLockOf is the lock standing on an entry for a person (6.5): a
// WebDAV lock (the Office editors take theirs through the same lock
// manager), or nil.
func (s *Server) syncLockOf(ctx context.Context, u files.User, id string) (*syncLock, error) {
	n, ok := changes.ParseEntryID(id)
	if !ok {
		return nil, fault.NotFound
	}
	p, _, err := s.files.PathOfID(ctx, u, n)
	if err != nil {
		return nil, err
	}
	lk, err := s.files.LockOf(ctx, u, p)
	if err != nil || lk == nil {
		return nil, err
	}
	out := &syncLock{Kind: "webdav", By: ""}
	if row, err := s.users.Row(ctx, lk.UserID); err == nil && row != nil {
		out.By = row.Username
	}
	if !lk.Expires.IsZero() {
		t := lk.Expires.UnixMicro()
		out.Until = &t
	}
	return out, nil
}
