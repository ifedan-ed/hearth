package linkfetch

// Save: a download into a file of the caller's that survives what the
// network and the server do to it, as aria2c's do, under every rule of
// Open (decisions.md, "From a link: retries, resume and parts").
//
//   - A connection that breaks, falls silent for the idle time, or meets
//     a 5xx, 408 or 429 is tried again after a growing wait (Backoff,
//     doubled each time, up to Retries attempts in a row that bring no
//     byte), from the byte it reached: a Range request with If-Range
//     carrying the file's validator (a strong ETag, else Last-Modified),
//     so the server sends the rest of the same version or, if the file
//     changed, all of it with 200, and then the download starts again
//     from byte zero. A file with no validator, or sent compressed, can
//     only start again from zero.
//   - A file larger than SplitOver whose server says it takes ranges is
//     fetched in parts over up to Connections connections at once, each
//     part tried again on its own; a connection whose part is done takes
//     half of the largest part still running (as aria2c does), so a slow
//     connection does not hold the end back. Parts are written where they
//     belong in the file (WriteAt), so the file is in order when the last
//     one ends.
//   - The caller keeps State (at a moment of its choosing, after making
//     the file's bytes durable): a Saver given it again, after a restart
//     of the process, goes on from those bytes instead of byte zero.
//
// Every attempt and every part goes through one session: the first host
// resolved once and judged, each redirect judged before it is followed,
// each connection judged again as it is made. No outside program (aria2c,
// curl) is used: none would keep these rules.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hearth/internal/fault"
)

// Save's defaults.
const (
	// Connections is the most connections one file is fetched over.
	Connections = 4
	// SplitOver is the size above which a file is fetched in parts.
	SplitOver = 20 << 20
	// MinPiece is the smallest part made (by the first split, or by a
	// free connection taking half of a running part).
	MinPiece = 5 << 20
	// Retries is how many attempts in a row that bring no byte a part
	// is given, and how often a whole download starts again from zero.
	Retries = 5
	// Backoff is the first wait before an attempt again, doubled each
	// time up to maxBackoff, with a fifth either way at random.
	Backoff    = time.Second
	maxBackoff = 30 * time.Second
	// chunk is one connection's read buffer: Connections of them are a
	// download's memory, whatever the file's size.
	chunk = 256 << 10
)

// ErrChanged: the file was replaced on its server while it downloaded,
// more times than a download starts again.
var ErrChanged = fault.Invalid("link_changed", "The file kept changing on its server while it downloaded")

// errNoHost: the name has no address (a typo, a domain gone). Not tried
// again: no wait would change it.
var errNoHost = fmt.Errorf("%w", ErrUnreachable)

// restart says the download must start again from byte zero: the file
// changed (a range answered with the whole file, another ETag), or a
// connection broke on a file that cannot be resumed. cause is what the
// person is told if starting again is given up.
type restart struct{ cause error }

func (r *restart) Error() string { return r.cause.Error() }
func (r *restart) Unwrap() error { return r.cause }

// passing: an error a later attempt may not meet (a broken or silent
// connection, a server down or overloaded).
func passing(err error) bool {
	if errors.Is(err, errNoHost) {
		return false
	}
	var se *statusError
	if errors.As(err, &se) {
		return se.passing()
	}
	return errors.Is(err, ErrBroken) || errors.Is(err, ErrSlow) || errors.Is(err, ErrUnreachable) || errors.Is(err, ErrNoAnswer)
}

// Options are one Save's limits; zero values take the defaults above.
type Options struct {
	// Max is the most the file may be, Over the refusal when it is more.
	Max  int64
	Over error
	// Connections, SplitOver, MinPiece, Retries and Backoff: as the
	// constants of the same names (tests shrink them).
	Connections int
	SplitOver   int64
	MinPiece    int64
	Retries     int
	Backoff     time.Duration
}

func (o *Options) defaults() {
	if o.Connections <= 0 {
		o.Connections = Connections
	}
	if o.SplitOver <= 0 {
		o.SplitOver = SplitOver
	}
	if o.MinPiece <= 0 {
		o.MinPiece = MinPiece
	}
	if o.MinPiece < chunk {
		// A part is never split closer than one read to where its
		// connection writes (see claim).
		o.MinPiece = chunk
	}
	if o.Retries <= 0 {
		o.Retries = Retries
	}
	if o.Backoff <= 0 {
		o.Backoff = Backoff
	}
}

// Part is one range of the file: Start, End (exclusive; -1 while the
// size is unknown) and how much of it is in the file.
type Part struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
	Done  int64 `json:"done"`
}

// at is the next byte the part needs.
func (p Part) at() int64 { return p.Start + p.Done }

// complete: every byte of the part is in the file.
func (p Part) complete() bool { return p.End >= 0 && p.at() >= p.End }

// State is a download as far as it went: what the caller keeps so a
// Saver can go on after a restart, and what Run answers when done.
type State struct {
	// URL is the file's address after redirects and pages; Name and
	// Type as Open gave them, from the first answer's bytes.
	URL  string `json:"url"`
	Name string `json:"name"`
	Type string `json:"type"`
	// Size is the file's size, -1 while it is not known.
	Size int64 `json:"size"`
	// Validator is the version's If-Range value ("": cannot resume).
	Validator string `json:"validator,omitempty"`
	// Ranges: the server said it takes ranges (the file may be split).
	Ranges bool   `json:"ranges,omitempty"`
	Parts  []Part `json:"parts,omitempty"`
}

// Received is the bytes of the file in the file so far.
func (st State) Received() int64 {
	var n int64
	for _, p := range st.Parts {
		n += p.Done
	}
	return n
}

// resumable: a download that may go on from its bytes: its address and
// validator known, so a range asked with If-Range is of the same
// version or is not sent.
func (st State) resumable() bool { return st.URL != "" && st.Validator != "" && len(st.Parts) > 0 }

// File is where a Save writes: an *os.File.
type File interface {
	io.WriterAt
	Truncate(size int64) error
}

// Saver is one download into a file. Run it once; State, Received and
// Size may be asked from another goroutine meanwhile.
type Saver struct {
	f   *Fetcher
	raw string
	out File
	opt Options

	mu sync.Mutex
	st State
	// claimed marks the parts a connection is working on (not kept: a
	// new run claims again).
	claimed []bool
	got     atomic.Int64
}

// NewSaver is a download of raw into out, going on from prior when it
// is a download of the same address that may be resumed (nil: from the
// start). out must hold prior's bytes as prior counts them.
func (f *Fetcher) NewSaver(raw string, out File, prior *State, opt Options) *Saver {
	opt.defaults()
	s := &Saver{f: f, raw: raw, out: out, opt: opt}
	if prior != nil && prior.resumable() {
		s.st = prior.copy()
		s.got.Store(s.st.Received())
	}
	return s
}

func (st State) copy() State {
	st.Parts = append([]Part(nil), st.Parts...)
	return st
}

// State is the download as far as it went (a copy). Bytes it counts were
// written to the file before it was taken: sync the file after taking
// it, then keep it.
func (s *Saver) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.copy()
}

// Received is the bytes in the file so far.
func (s *Saver) Received() int64 { return s.got.Load() }

// Size is the file's size, -1 while not known.
func (s *Saver) Size() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.URL == "" {
		return -1
	}
	return s.st.Size
}

// Name is the file's name once the first answer gave it, else "".
func (s *Saver) Name() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.Name
}

// Run downloads the file into out, all of it, and answers its State.
// Errors are Open's refusals, the last attempt's when retrying is given
// up, ErrChanged, out's own, or ctx's when it ends first (the bytes so
// far stay in out and in State, for the next run).
func (s *Saver) Run(ctx context.Context) (State, error) {
	if _, err := s.f.Check(s.raw); err != nil {
		return State{}, err
	}
	starts := 0
	for {
		err := s.attempt(ctx)
		if err == nil {
			return s.State(), nil
		}
		if ctx.Err() != nil {
			return s.State(), err
		}
		var r *restart
		if !errors.As(err, &r) && (!passing(err) || s.State().resumable()) {
			// Refused for good; or a resumable download whose parts used
			// their own attempts already.
			return s.State(), err
		}
		if starts >= s.opt.Retries {
			if r != nil {
				err = r.cause
			}
			return s.State(), err
		}
		starts++
		if r != nil || !s.State().resumable() {
			if err := s.reset(); err != nil {
				return s.State(), err
			}
		}
		if err := s.wait(ctx, starts); err != nil {
			return s.State(), err
		}
	}
}

// attempt is one go at the whole file: from its first answer (Open,
// which judges the address, follows pages and reads the name and kind),
// or, for a download resumed after a restart, straight to its parts.
func (s *Saver) attempt(ctx context.Context) error {
	st := s.State()
	if st.resumable() {
		if st.Size > s.opt.Max {
			return s.opt.Over
		}
		if _, err := s.f.Check(st.URL); err != nil {
			return err
		}
		sess, err := s.f.session()
		if err != nil {
			return err
		}
		return s.parts(ctx, sess, nil)
	}
	dl, err := s.f.Open(ctx, s.raw, s.opt.Max, s.opt.Over)
	if err != nil {
		return err
	}
	st = State{URL: dl.URL, Name: dl.Name, Type: dl.Type, Size: dl.Size, Validator: dl.Validator,
		Ranges: dl.Ranges && dl.Validator != ""}
	st.Parts = s.plan(st)
	s.mu.Lock()
	s.st = st
	s.mu.Unlock()
	err = s.parts(ctx, dl.sess, dl.Body)
	dl.Body.Close()
	return err
}

// plan splits a new download: one part, or n of at least MinPiece when
// the file is over SplitOver and its server takes ranges.
func (s *Saver) plan(st State) []Part {
	if st.Size < 0 {
		return []Part{{Start: 0, End: -1}}
	}
	n := int64(1)
	if st.Ranges && st.Size > s.opt.SplitOver {
		n = min(int64(s.opt.Connections), max(1, st.Size/s.opt.MinPiece))
	}
	parts := make([]Part, n)
	for i := range n {
		parts[i] = Part{Start: st.Size * i / n, End: st.Size * (i + 1) / n}
	}
	return parts
}

// reset empties the file and the state, for a start from byte zero.
func (s *Saver) reset() error {
	s.mu.Lock()
	s.st = State{}
	s.claimed = nil
	s.mu.Unlock()
	s.got.Store(0)
	return s.out.Truncate(0)
}

// wait is the pause before attempt n (1, 2, ...): Backoff doubled n-1
// times, at most maxBackoff, a fifth longer or shorter at random (so
// many downloads broken at once do not come back at once).
func (s *Saver) wait(ctx context.Context, n int) error {
	d := s.opt.Backoff << min(n-1, 16)
	if d > maxBackoff || d <= 0 {
		d = maxBackoff
	}
	d = time.Duration(float64(d) * (0.8 + 0.4*rand.Float64()))
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-t.C:
		return nil
	}
}

// parts fetches every part not yet complete over as many connections as
// the file allows. first is the first answer's body (part 0 from byte
// zero), nil when resuming. The first part to fail for good stops the
// others.
func (s *Saver) parts(ctx context.Context, sess *session, first io.ReadCloser) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	s.mu.Lock()
	s.claimed = make([]bool, len(s.st.Parts))
	if first != nil {
		// Part 0 is the first answer's, before any connection looks.
		s.claimed[0] = true
	}
	workers := 1
	if s.st.Ranges && s.st.Size > s.opt.SplitOver {
		workers = s.opt.Connections
	}
	s.mu.Unlock()
	if first != nil {
		// The first answer's body reads under the caller's context: a
		// part failing for good ends its read too.
		defer context.AfterFunc(ctx, func() { first.Close() })()
	}
	var (
		wg   sync.WaitGroup
		once sync.Once
		fail error
	)
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, chunk)
			var body io.ReadCloser
			if w == 0 {
				body = first
			}
			for {
				i, ok := 0, true
				if body == nil {
					i, ok = s.claim()
				}
				if !ok {
					return
				}
				if err := s.part(ctx, sess, i, body, buf); err != nil {
					once.Do(func() { fail = err; cancel(err) })
					return
				}
				body = nil
			}
		}()
	}
	wg.Wait()
	if fail != nil {
		return fail
	}
	if err := context.Cause(ctx); err != nil && ctx.Err() != nil {
		return err
	}
	st := s.State()
	for _, p := range st.Parts {
		if !p.complete() {
			return ErrBroken
		}
	}
	return nil
}

// claim gives a connection a part: the next one nobody works on; else, once all are
// taken, the second half of the running part with the most left (if
// that is at least two MinPieces). The split point is at least a chunk
// past where that part's connection writes, so no write in flight
// crosses it.
func (s *Saver) claim() (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, p := range s.st.Parts {
		if !s.claimed[i] && !p.complete() {
			s.claimed[i] = true
			return i, true
		}
	}
	if !s.st.Ranges || s.st.Size <= 0 {
		return 0, false
	}
	big, left := -1, int64(0)
	for i, p := range s.st.Parts {
		if s.claimed[i] && !p.complete() && p.End-p.at() > left {
			big, left = i, p.End-p.at()
		}
	}
	if big < 0 || left < 2*s.opt.MinPiece {
		return 0, false
	}
	p := s.st.Parts[big]
	mid := p.at() + max(left/2, chunk)
	// The running part is shortened by index after the append: append
	// may move the slice (the plan's parts fill it exactly), and a
	// pointer taken before would shorten the old copy, leaving the two
	// parts overlapping (the second half fetched twice, counted twice).
	s.st.Parts = append(s.st.Parts, Part{Start: mid, End: p.End})
	s.st.Parts[big].End = mid
	s.claimed = append(s.claimed, true)
	return len(s.st.Parts) - 1, true
}

// part fetches part i to its end: from body when given (the first
// answer's), then with range requests, each failure that may pass tried
// again after a wait, up to Retries in a row that bring nothing.
func (s *Saver) part(ctx context.Context, sess *session, i int, body io.ReadCloser, buf []byte) error {
	fails := 0
	for {
		n, err := s.fetchPart(ctx, sess, i, body, buf)
		body = nil
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		var r *restart
		if errors.As(err, &r) || !passing(err) {
			return err
		}
		if !s.State().resumable() {
			// Nothing tells this version's bytes from another's: only a
			// new start from zero is safe.
			return &restart{cause: err}
		}
		if n > 0 {
			fails = 0
		}
		fails++
		if fails > s.opt.Retries {
			return err
		}
		if err := s.wait(ctx, fails); err != nil {
			return err
		}
	}
}

// fetchPart is one attempt at part i: body, or a range request for what
// the part still needs. n is the bytes it brought.
func (s *Saver) fetchPart(ctx context.Context, sess *session, i int, body io.ReadCloser, buf []byte) (int64, error) {
	if body == nil {
		s.mu.Lock()
		p := s.st.Parts[i]
		s.mu.Unlock()
		if p.complete() {
			return 0, nil
		}
		var err error
		if body, err = s.ranged(ctx, sess, p); err != nil {
			return 0, err
		}
	}
	defer body.Close()
	return s.copy(i, body, buf)
}

// ranged asks for part p's missing bytes of the same version: Range and
// If-Range. A 206 must start where asked and be of a file of the known
// size (and, when the server names it, of the same ETag); anything else
// that is not an error means the file changed or its server stopped
// taking ranges, and the download starts again from zero.
//
// A site may send the link on to an address that is good only for a while
// (a signed one of its storage). One that no longer answers is asked for
// again through the link itself, and the new one kept.
func (s *Saver) ranged(ctx context.Context, sess *session, p Part) (io.ReadCloser, error) {
	st := s.State()
	h := http.Header{}
	r := "bytes=" + strconv.FormatInt(p.at(), 10) + "-"
	if p.End >= 0 {
		r += strconv.FormatInt(p.End-1, 10)
	}
	h.Set("Range", r)
	h.Set("If-Range", st.Validator)
	ctx, cancel := context.WithCancelCause(ctx)
	res, err := sess.do(ctx, st.URL, h)
	if err != nil {
		cancel(nil)
		return nil, err
	}
	bad := func(err error) (io.ReadCloser, error) {
		res.Body.Close()
		cancel(nil)
		return nil, err
	}
	again := st.URL != s.raw && lapsed(res.StatusCode)
	if again {
		refused := errStatus(res.StatusCode)
		res.Body.Close()
		if res, err = sess.do(ctx, s.raw, h); err != nil {
			cancel(nil)
			return nil, err
		}
		if res.StatusCode == http.StatusOK {
			return bad(refused) // a page, or another file: not this one
		}
	}
	switch res.StatusCode {
	case http.StatusPartialContent:
	case http.StatusOK, http.StatusRequestedRangeNotSatisfiable:
		return bad(&restart{cause: ErrChanged})
	default:
		return bad(errStatus(res.StatusCode))
	}
	start, total, ok := contentRange(res.Header.Get("Content-Range"))
	switch {
	case !ok || start != p.at():
		return bad(&restart{cause: ErrChanged})
	case st.Size >= 0 && total != st.Size:
		return bad(&restart{cause: ErrChanged})
	case strings.HasPrefix(st.Validator, `"`) && validatorOf(res.Header) != "" && validatorOf(res.Header) != st.Validator:
		return bad(&restart{cause: ErrChanged})
	case res.Header.Get("Content-Encoding") != "" && !strings.EqualFold(res.Header.Get("Content-Encoding"), "identity"):
		return bad(&restart{cause: ErrChanged})
	}
	if again {
		s.mu.Lock()
		s.st.URL = res.Request.URL.String()
		s.mu.Unlock()
	}
	return watch(ctx, cancel, res.Body, res.Body, math.MaxInt64, nil, s.f.idle), nil
}

// lapsed: what an address answers once it is no longer good.
func lapsed(status int) bool {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return true
	}
	return false
}

// contentRange reads "bytes START-END/TOTAL" (TOTAL -1 for "*").
func contentRange(v string) (start, total int64, ok bool) {
	v, found := strings.CutPrefix(strings.TrimSpace(v), "bytes ")
	if !found {
		return 0, 0, false
	}
	span, size, found := strings.Cut(v, "/")
	from, _, found2 := strings.Cut(span, "-")
	if !found || !found2 {
		return 0, 0, false
	}
	start, err := strconv.ParseInt(from, 10, 64)
	if err != nil || start < 0 {
		return 0, 0, false
	}
	if size == "*" {
		return start, -1, true
	}
	total, err = strconv.ParseInt(size, 10, 64)
	return start, total, err == nil
}

// copy writes body into part i of the file until the part's end (which
// a connection taking half of it may move closer) or the body's. A part
// of unknown size ends with its body, and then the size is known.
func (s *Saver) copy(i int, body io.Reader, buf []byte) (int64, error) {
	var n int64
	for {
		k, rerr := body.Read(buf)
		if k > 0 {
			s.mu.Lock()
			p := s.st.Parts[i]
			s.mu.Unlock()
			at, w := p.at(), int64(k)
			if p.End >= 0 && at+w > p.End {
				w = p.End - at
			}
			if p.End < 0 && at+w > s.opt.Max {
				return n, s.opt.Over
			}
			if w > 0 {
				if _, err := s.out.WriteAt(buf[:w], at); err != nil {
					return n, err
				}
				s.mu.Lock()
				s.st.Parts[i].Done += w
				p = s.st.Parts[i]
				s.mu.Unlock()
				s.got.Add(w)
				n += w
			}
			if p.complete() {
				return n, nil
			}
		}
		if errors.Is(rerr, io.EOF) {
			s.mu.Lock()
			defer s.mu.Unlock()
			p := &s.st.Parts[i]
			if p.End < 0 {
				p.End, s.st.Size = p.at(), p.at()
				return n, nil
			}
			if p.complete() {
				return n, nil
			}
			return n, ErrBroken
		}
		if rerr != nil {
			return n, rerr
		}
	}
}
