package pictures

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/imageops"
	"hearth/internal/jobs"
)

// Batch actions run one picture after another as a job of the scheduler
// (internal/jobs), so they survive a restart and any instance may take
// them; their progress lives in Valkey for a day, where the page that
// started them reads it.

// BatchKind is the scheduler's name for a batch.
const BatchKind = "pictures.batch"

// batchTTL is how long a batch's progress is kept after its last change.
const batchTTL = 24 * time.Hour

// BatchRequest is what to do to a selection of pictures.
type BatchRequest struct {
	Files []int64 `json:"files" minItems:"1" maxItems:"500"`
	// Ops are applied to each picture: rotate, flip, resize, adjust and
	// watermark make sense for many pictures at once.
	Ops []imageops.Op `json:"ops" maxItems:"20"`
	// Format converts ("" keeps each file's own).
	Format string `json:"format,omitempty" enum:"jpeg,png,webp,avif,gif,bmp,tiff,ico,"`
	// Quality for JPEG, WebP and AVIF (0: 85).
	Quality int `json:"quality,omitempty" minimum:"0" maximum:"100"`
	// Metadata: what of the details to keep (all, no_location, none).
	Metadata string `json:"metadata,omitempty" enum:"all,no_location,none,"`
	// SRGB converts colours to sRGB (imageops.Output.SRGB).
	SRGB bool `json:"srgb,omitempty"`
	// MaxBytes is the most each result may weigh (imageops.Output.MaxBytes).
	MaxBytes int64 `json:"maxBytes,omitempty" minimum:"0" maximum:"1073741824"`
	// Copy saves results beside the originals; otherwise each is a new
	// version of its file (only when the format stays).
	Copy bool `json:"copy"`
}

// BatchItem is one picture's outcome.
type BatchItem struct {
	File  int64  `json:"file"`
	Name  string `json:"name"`
	Done  bool   `json:"done"`
	Error string `json:"error,omitempty"`
	// Result is the file written (the same id for a new version).
	Result int64 `json:"result,omitempty"`
}

// BatchState is a batch's progress.
type BatchState struct {
	ID       string      `json:"id"`
	Total    int         `json:"total"`
	Done     int         `json:"done"`
	Failed   int         `json:"failed"`
	Finished bool        `json:"finished"`
	Items    []BatchItem `json:"items"`
}

// stored is the state as kept, with its owner.
type stored struct {
	BatchState
	Owner int64 `json:"owner"`
}

type batchPayload struct {
	ID   string       `json:"id"`
	User files.User   `json:"user"`
	Req  BatchRequest `json:"req"`
}

func batchKey(id string) string { return "pictures:batch:" + id }

// allowedInBatch are the operations a batch may run; the rest need a
// person looking at one picture (crops, redaction, drawing).
var allowedInBatch = map[string]bool{imageops.OpRotate: true, imageops.OpFlip: true, imageops.OpResize: true, imageops.OpAdjust: true, imageops.OpWatermark: true,
	imageops.OpPad: true, imageops.OpBorder: true}

// validate checks a batch before it starts.
func (r BatchRequest) validate() error {
	for i, o := range r.Ops {
		if !allowedInBatch[o.Op] {
			return fault.Invalid("bad_batch", fmt.Sprintf("operation %d: %s is not a batch action", i+1, o.Op))
		}
		if err := o.Validate(); err != nil {
			return fault.Invalid("bad_batch", fmt.Sprintf("operation %d: %v", i+1, err))
		}
	}
	if r.MaxBytes != 0 && r.MaxBytes < 1024 {
		return fault.Invalid("bad_batch", "The size limit is at least 1 KB")
	}
	if len(r.Ops) == 0 && r.Format == "" && r.Quality == 0 && !r.SRGB && r.MaxBytes == 0 && (r.Metadata == "" || r.Metadata == imageops.KeepAll) {
		return fault.Invalid("bad_batch", "Nothing to do")
	}
	if r.Format != "" && !r.Copy {
		return fault.Invalid("bad_batch", "Converting saves copies")
	}
	return nil
}

// StartBatch checks the selection and starts the batch.
func (s *Service) StartBatch(ctx context.Context, u files.User, req BatchRequest) (BatchState, error) {
	if !s.Enabled() {
		return BatchState{}, imageops.ErrOff
	}
	if err := req.validate(); err != nil {
		return BatchState{}, err
	}
	nodes, err := s.files.ByIDs(ctx, u, req.Files)
	if err != nil {
		return BatchState{}, err
	}
	byID := map[int64]files.Node{}
	for _, n := range nodes {
		byID[n.ID] = n
	}
	var id [12]byte
	_, _ = rand.Read(id[:])
	st := stored{Owner: u.ID, BatchState: BatchState{ID: hex.EncodeToString(id[:]), Total: len(req.Files)}}
	for _, f := range req.Files {
		n, ok := byID[f]
		if !ok {
			return BatchState{}, files.ErrNotFound
		}
		if !IsPicture(n) {
			return BatchState{}, fault.Invalid("not_picture", n.Name+" is not a picture")
		}
		st.Items = append(st.Items, BatchItem{File: f, Name: n.Name})
	}
	if err := s.save(ctx, &st); err != nil {
		return BatchState{}, err
	}
	if _, err := s.jobs.Enqueue(ctx, BatchKind, st.ID, batchPayload{ID: st.ID, User: u, Req: req}, time.Now()); err != nil {
		return BatchState{}, err
	}
	return st.BatchState, nil
}

// Batch reads a batch's progress (only its owner may).
func (s *Service) Batch(ctx context.Context, u files.User, id string) (BatchState, error) {
	st, err := s.load(ctx, id)
	if err != nil || st.Owner != u.ID {
		return BatchState{}, files.ErrNotFound
	}
	return st.BatchState, nil
}

func (s *Service) save(ctx context.Context, st *stored) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return s.kv.Do(ctx, s.kv.B().Set().Key(batchKey(st.ID)).Value(string(b)).Ex(batchTTL).Build()).Error()
}

func (s *Service) load(ctx context.Context, id string) (stored, error) {
	var st stored
	b, err := s.kv.Do(ctx, s.kv.B().Get().Key(batchKey(id)).Build()).AsBytes()
	if err != nil {
		return st, err
	}
	err = json.Unmarshal(b, &st)
	return st, err
}

// BatchLane is the batches' job lane: two at once across instances, so
// one person's long batch does not hold up another's short one, and their
// pictures take turns at the engine's one batch slot (Service.bulk).
var BatchLane = jobs.Lane{Name: "pictures-batch", Width: 2}

// BatchJob is the scheduler's kind for batches (registered by the app
// with BatchLane).
func (s *Service) BatchJob() jobs.Kind {
	return jobs.Kind{Name: BatchKind, Lane: BatchLane.Name, Timeout: 3 * time.Hour, MaxAttempts: 2, Handler: s.runBatch, OnFail: s.batchFailed}
}

// onBulk is the service working through the batch engine.
func (s *Service) onBulk() *Service {
	b := *s
	if s.bulk != nil {
		b.engine = s.bulk
	}
	return &b
}

// runBatch works through a batch, skipping pictures already done (a
// batch taken over after a restart carries on where it was).
func (s *Service) runBatch(ctx context.Context, raw json.RawMessage) error {
	var p batchPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return jobs.Permanent(err)
	}
	st, err := s.load(ctx, p.ID)
	if err != nil && !valkey.IsValkeyNil(err) {
		return fmt.Errorf("pictures: batch %s: %w", p.ID, err) // tried again
	}
	if err != nil {
		return jobs.Permanent(fmt.Errorf("pictures: batch %s is gone: %w", p.ID, err))
	}
	bulk := s.onBulk()
	for i := range st.Items {
		it := &st.Items[i]
		if it.Done || it.Error != "" {
			continue
		}
		res, err := bulk.batchOne(ctx, p.User, it.File, p.Req)
		if err != nil && ctx.Err() != nil {
			return err // the batch's own end, not a slow store's
		}
		if err != nil {
			it.Error = s.message(err)
			st.Failed++
		} else {
			it.Done, it.Result = true, res.ID
			st.Done++
		}
		if err := s.save(ctx, &st); err != nil {
			return err
		}
	}
	st.Finished = true
	return s.save(ctx, &st)
}

// batchFailed ends a batch whose job failed for good: the pictures it did
// not come to have failed, so the page that waits for it is told.
func (s *Service) batchFailed(ctx context.Context, raw json.RawMessage, _ error) {
	ctx = context.WithoutCancel(ctx)
	var p batchPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return
	}
	st, err := s.load(ctx, p.ID)
	if err == nil {
		for i := range st.Items {
			if it := &st.Items[i]; !it.Done && it.Error == "" {
				it.Error = notProcessed
				st.Failed++
			}
		}
		st.Finished = true
		err = s.save(ctx, &st)
	}
	if err != nil && !valkey.IsValkeyNil(err) {
		s.log.ErrorContext(ctx, "pictures: a failed batch not ended", "err", err)
	}
}

// notProcessed is said of a picture that failed for no reason of its own.
const notProcessed = "This picture could not be processed"

// message is what a person is told about a failed picture: the refusal's
// own words, or a plain line for anything unexpected (logged).
func (s *Service) message(err error) string {
	var f *fault.Error
	if errors.As(err, &f) {
		return f.Message
	}
	s.log.Warn("pictures: batch item failed", "err", err)
	return notProcessed
}

// batchOne does the batch to one picture.
func (s *Service) batchOne(ctx context.Context, u files.User, id int64, req BatchRequest) (files.Node, error) {
	n, err := s.picture(ctx, u, id)
	if err != nil {
		return n, err
	}
	if !req.Copy && !n.Perm.Has(files.PermUpdate) {
		return n, ErrReadOnly
	}
	if isSVG(n) && len(req.Ops) > 0 && req.Format == "" {
		return n, fault.Invalid("svg", "SVG drawings are changed in their code; convert them to apply this")
	}
	// Animated pictures would lose their frames: they are left alone.
	if in, err := s.Info(ctx, u, id); err != nil {
		return n, err
	} else if in.Animated {
		return n, fault.Invalid("animated", "Animated pictures are left as they are")
	}
	own := imageops.FormatOf(n.Mime)
	keepOnly := len(req.Ops) == 0 && req.Format == "" && req.Quality == 0 && !req.SRGB && req.MaxBytes == 0
	if keepOnly && (own == imageops.JPEG || own == imageops.PNG || own == imageops.WebP) {
		// Only details go: removed in place, the pixels untouched.
		what := "all"
		if req.Metadata == imageops.KeepNoLocation {
			what = "location"
		}
		r, err := s.open(ctx, u, n)
		if err != nil {
			return n, err
		}
		defer r.Close()
		res, err := s.engine.Strip(ctx, r, what)
		if err != nil {
			return n, engineErr(err)
		}
		defer res.Close()
		return s.store(ctx, u, n, res, Save{Copy: req.Copy, Name: base(n.Name) + " (edited)" + imageops.Extension(own)}, own)
	}
	format := req.Format
	if format == "" {
		format = own
	}
	if format == "" {
		return n, ErrNoWrite
	}
	rec := imageops.Recipe{Ops: req.Ops, Output: imageops.Output{Format: format, Quality: req.Quality, Metadata: req.Metadata, SRGB: req.SRGB, MaxBytes: req.MaxBytes}}
	res, err := s.render(ctx, u, n, rec, 0)
	if err != nil {
		return n, err
	}
	defer res.Close()
	save := Save{Copy: req.Copy}
	if req.Copy && format != own {
		save.Name = base(n.Name) + imageops.Extension(format) // photo.heic becomes photo.jpg
	}
	return s.store(ctx, u, n, res, save, format)
}
