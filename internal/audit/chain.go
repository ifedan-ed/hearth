package audit

// The audit log's hash chain (docs/plans/organisations.md, O6; decisions.md,
// "The audit log's hash chain"; migration 00115).
//
// Entries are written unsealed, in the transaction of their change, so
// nothing a person does waits on a chain-wide lock. The sealer (Seal: the
// job audit.seal every minute, and before every verify, export and prune)
// takes what is committed and not yet sealed, oldest id first, and gives
// each its place (chain_seq), the hash of the entry before it (prev_hash)
// and its own hash:
//
//	hash = SHA-256(prev_hash || canon(entry))
//
// canon is a JSON array of the entry's fields in a fixed order (see canon),
// so the export's JSON Lines can be checked by anyone with the same rule
// (VerifyLines, `hearth audit verify --file`). The first entry's prev_hash
// is 32 zero bytes.
//
// Once a day ends (UTC), the first seal after it records the chain's head
// as that day's anchor (audit_anchors), logs it, and the backup copies the
// anchors into the keys repository, outside the database: someone who can
// write the database could rewrite the whole chain consistently, but not
// the anchors already logged and backed up.
//
// Verify walks the chain in order and reports what does not hold: an
// entry changed (its hash), one removed (a gap in the places, or anchors
// past the end), the chain's start not at a known hash (entries removed
// before it other than by the prune), and entries left unsealed.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/db/store"
)

// HashSize is a chain hash's length (SHA-256).
const HashSize = sha256.Size

// sealBatch is how many entries one seal transaction takes; a backlog
// (the first seal after the migration) runs in several.
const sealBatch = 1000

// verifyPage is how many entries Verify reads at a time.
const verifyPage = 5000

// anchorAfter is how long after midnight (UTC) a day's anchor is taken,
// so the day's last entries, committed a moment late, are in it.
const anchorAfter = 10 * time.Minute

// unsealedGrace is how old an unsealed entry may be before Verify calls
// it a fault: the sealer runs every minute.
const unsealedGrace = 5 * time.Minute

// maxProblems bounds the problems a report lists (it counts them all).
const maxProblems = 20

// Problem kinds.
const (
	// ProblemChanged: an entry's hash is not the hash of its fields and
	// the entry before it.
	ProblemChanged = "changed"
	// ProblemMissing: places in the chain with no entry (removed).
	ProblemMissing = "missing"
	// ProblemStart: the chain's first entry does not follow the start or
	// an anchor (entries removed before it other than by the prune).
	ProblemStart = "start"
	// ProblemAnchor: an anchor's hash is not the chain's at its place.
	ProblemAnchor = "anchor"
	// ProblemUnsealed: entries older than a few minutes not sealed.
	ProblemUnsealed = "unsealed"
)

// zeroHash is the first entry's prev_hash.
var zeroHash = make([]byte, HashSize)

// Link is an entry as the chain hashes it: its fields as stored and its
// seal. ActorID is 0 for nobody known.
type Link struct {
	Seq        int64
	ID         int64
	At         time.Time
	ActorID    int64
	ActorName  string
	Action     string
	TargetType string
	TargetID   string
	TargetName string
	IP         string
	UserAgent  string
	Details    []byte
	Prev       []byte
	Hash       []byte
}

func linkOf(r store.AuditLog) Link {
	l := Link{ID: r.ID, At: r.At, ActorName: r.ActorName, Action: r.Action, TargetType: r.TargetType,
		TargetID: r.TargetID, TargetName: r.TargetName, IP: r.Ip, UserAgent: r.UserAgent, Details: r.Details,
		Prev: r.PrevHash, Hash: r.Hash}
	if r.ActorID != nil {
		l.ActorID = *r.ActorID
	}
	if r.ChainSeq != nil {
		l.Seq = *r.ChainSeq
	}
	return l
}

// canon is the bytes an entry's hash covers: a JSON array of the format's
// name, its place, id, time (UTC, microseconds, as Postgres keeps it),
// actor id (0 for none), actor name, action, target type, id and name,
// address, user agent and details. Details are written again from their
// JSON (object keys in order, numbers as written), so the JSONB the
// database returns and the object an export carries give the same bytes.
func canon(l Link) []byte {
	b, _ := json.Marshal([]any{"hearth-audit-1", l.Seq, l.ID, l.At.UTC().Format("2006-01-02T15:04:05.000000Z"),
		l.ActorID, l.ActorName, l.Action, l.TargetType, l.TargetID, l.TargetName, l.IP, l.UserAgent,
		canonDetails(l.Details)})
	return b
}

// canonDetails decodes details keeping numbers' text; details that do not
// parse (never from JSONB) are hashed as their text.
func canonDetails(raw []byte) any {
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return string(raw)
	}
	return v
}

// hashOf is an entry's hash after prev.
func hashOf(prev []byte, l Link) []byte {
	h := sha256.New()
	h.Write(prev)
	h.Write(canon(l))
	return h.Sum(nil)
}

// Chain seals and verifies the audit log.
type Chain struct {
	pool *pgxpool.Pool
	log  *slog.Logger
	now  func() time.Time
}

// NewChain makes the Chain.
func NewChain(pool *pgxpool.Pool, log *slog.Logger) *Chain {
	return &Chain{pool: pool, log: log, now: time.Now}
}

// SetClock replaces the clock (tests).
func (c *Chain) SetClock(now func() time.Time) { c.now = now }

// Seal chains every committed entry not sealed yet and takes the day's
// anchor when a day has ended. Safe to run anywhere at any time: one seal
// at a time holds the chain's lock (a transaction's advisory lock), so the
// web's seal before an export and the job's never interleave. It returns
// how many entries it sealed.
func (c *Chain) Seal(ctx context.Context) (int, error) {
	total := 0
	for {
		n, err := c.sealBatch(ctx)
		total += n
		if err != nil || n < sealBatch {
			return total, err
		}
	}
}

// chainLock is the advisory lock's key ("audit" as a number).
const chainLock = 0x6175646974

func (c *Chain) sealBatch(ctx context.Context) (int, error) {
	n := 0
	var headSeq int64
	var headHash []byte
	anchored := ""
	err := db.InTx(ctx, c.pool, func(q *store.Queries) error {
		n, headSeq, headHash, anchored = 0, 0, nil, ""
		if err := q.AuditChainLock(ctx, chainLock); err != nil {
			return err
		}
		var err error
		if headSeq, headHash, err = head(ctx, q); err != nil {
			return err
		}
		rows, err := q.AuditUnsealed(ctx, sealBatch)
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			p := store.AuditSealParams{Ids: make([]int64, len(rows)), Seqs: make([]int64, len(rows)),
				Prevs: make([][]byte, len(rows)), Hashes: make([][]byte, len(rows))}
			for i, r := range rows {
				l := linkOf(r)
				l.Seq = headSeq + 1
				h := hashOf(headHash, l)
				p.Ids[i], p.Seqs[i], p.Prevs[i], p.Hashes[i] = l.ID, l.Seq, headHash, h
				headSeq, headHash = l.Seq, h
			}
			if err := q.AuditSeal(ctx, p); err != nil {
				return err
			}
			n = len(rows)
		}
		if n < sealBatch {
			anchored, err = c.anchor(ctx, q, headSeq, headHash)
		}
		return err
	})
	if err == nil && n > 0 {
		c.log.InfoContext(ctx, "audit sealed", "entries", n, "seq", headSeq, "hash", hex.EncodeToString(headHash))
	}
	if err == nil && anchored != "" {
		// Logged on its own line: the log leaves this server, so an
		// anchor is kept outside the database the moment it is made.
		c.log.InfoContext(ctx, "audit anchor", "day", anchored, "seq", headSeq, "hash", hex.EncodeToString(headHash))
	}
	return n, err
}

// head is the chain's last place and hash: the last sealed entry's, else
// the anchor furthest along (a log pruned to it), else the start.
func head(ctx context.Context, q *store.Queries) (int64, []byte, error) {
	h, err := q.AuditChainHead(ctx)
	if err == nil {
		return h.Seq, h.Hash, nil
	}
	if !db.NotFound(err) {
		return 0, nil, err
	}
	a, err := q.AuditTopAnchor(ctx)
	if db.NotFound(err) {
		return 0, zeroHash, nil
	}
	if err != nil {
		return 0, nil, err
	}
	return a.Seq, a.Hash, nil
}

// anchor records yesterday's anchor (the head now) once today is
// anchorAfter old, if yesterday has none and the chain has begun. Days the
// server was down for get none: an anchor is the head when it was taken.
// It returns the day anchored, or "".
func (c *Chain) anchor(ctx context.Context, q *store.Queries, seq int64, hash []byte) (string, error) {
	now := c.now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if seq == 0 || now.Before(today.Add(anchorAfter)) {
		return "", nil
	}
	yesterday := today.AddDate(0, 0, -1)
	last, err := q.AuditLastAnchor(ctx)
	switch {
	case err == nil && !last.Day.Time.Before(yesterday):
		return "", nil
	case err != nil && !db.NotFound(err):
		return "", err
	case err == nil && last.Seq == seq:
		// Nothing happened since the last anchor: no new one needed.
		return "", nil
	}
	if err := q.AuditInsertAnchor(ctx, store.AuditInsertAnchorParams{Day: pgtype.Date{Time: yesterday, Valid: true}, Seq: seq, Hash: hash}); err != nil {
		return "", err
	}
	return yesterday.Format(time.DateOnly), nil
}

// Anchor is one day's head, as Verify, the backup and the export see it.
type Anchor struct {
	Day  string `json:"day"`
	Seq  int64  `json:"seq"`
	Hash string `json:"hash"`
}

// Anchors lists every anchor in chain order.
func (c *Chain) Anchors(ctx context.Context) ([]Anchor, error) { return ListAnchors(ctx, c.pool) }

// ListAnchors lists every anchor in chain order (the backup's copy).
func ListAnchors(ctx context.Context, pool *pgxpool.Pool) ([]Anchor, error) {
	rows, err := store.New(pool).AuditAnchors(ctx)
	out := make([]Anchor, len(rows))
	for i, a := range rows {
		out[i] = Anchor{Day: a.Day.Time.Format(time.DateOnly), Seq: a.Seq, Hash: hex.EncodeToString(a.Hash)}
	}
	return out, err
}

// ChainProblem is one thing that does not hold.
type ChainProblem struct {
	Kind string `json:"kind"`
	// Seq is the place in the chain (0 when it has none: unsealed).
	Seq int64 `json:"seq"`
	// ID is the entry's id where there is one.
	ID int64 `json:"id,omitempty"`
	// Count is how many entries it covers (missing places, unsealed).
	Count int64 `json:"count,omitempty"`
}

// ChainReport is a verification's outcome.
type ChainReport struct {
	OK bool `json:"ok"`
	// Checked is how many entries were hashed again.
	Checked int64 `json:"checked"`
	// First and Last are the chain's first and last places (0, 0: none).
	First int64 `json:"first"`
	Last  int64 `json:"last"`
	// Anchors is how many anchors were compared.
	Anchors int `json:"anchors"`
	// Problems lists the first few faults; Faults counts them all.
	Problems []ChainProblem `json:"problems"`
	Faults   int            `json:"faults"`
}

func (r *ChainReport) add(p ChainProblem) {
	r.Faults++
	if len(r.Problems) < maxProblems {
		r.Problems = append(r.Problems, p)
	}
}

// walker checks links in chain order; shared by the database's walk and
// an export file's.
type walker struct {
	rep     ChainReport
	prevSeq int64
	prev    []byte
	started bool
	// want is the anchors' hashes by place; seen the chain's hash at
	// those places (no other place is kept).
	want map[int64][][]byte
	seen map[int64][]byte
	// start, when set, is a check of the first link's prev hash: nil for
	// an export (whose first entry follows something outside the file).
	start func(seq int64, prev []byte) bool
}

func newWalker(anchors []store.AuditAnchor, start func(int64, []byte) bool) *walker {
	w := &walker{want: map[int64][][]byte{}, seen: map[int64][]byte{}, start: start}
	for _, a := range anchors {
		w.want[a.Seq] = append(w.want[a.Seq], a.Hash)
	}
	return w
}

func (w *walker) link(l Link) {
	w.rep.Checked++
	if !w.started {
		w.started = true
		w.rep.First = l.Seq
		if w.start != nil && !w.start(l.Seq, l.Prev) {
			w.rep.add(ChainProblem{Kind: ProblemStart, Seq: l.Seq, ID: l.ID})
		}
	} else {
		if l.Seq != w.prevSeq+1 {
			w.rep.add(ChainProblem{Kind: ProblemMissing, Seq: w.prevSeq + 1, Count: l.Seq - w.prevSeq - 1})
		} else if !bytes.Equal(l.Prev, w.prev) {
			w.rep.add(ChainProblem{Kind: ProblemChanged, Seq: l.Seq, ID: l.ID})
		}
	}
	h := hashOf(l.Prev, l)
	if !bytes.Equal(h, l.Hash) {
		w.rep.add(ChainProblem{Kind: ProblemChanged, Seq: l.Seq, ID: l.ID})
	}
	if _, ok := w.want[l.Seq]; ok {
		w.seen[l.Seq] = l.Hash
	}
	w.prevSeq, w.prev = l.Seq, l.Hash
	w.rep.Last = l.Seq
}

// anchors compares every anchor inside the walked range with the hash
// found at its place; one past the end means entries removed from the end.
func (w *walker) anchors() {
	places := make([]int64, 0, len(w.want))
	for s := range w.want {
		places = append(places, s)
	}
	sort.Slice(places, func(i, j int) bool { return places[i] < places[j] })
	for _, s := range places {
		if w.rep.First != 0 && s < w.rep.First {
			// Before the chain's start: pruned (the start's own anchor,
			// at First-1, was checked as the start).
			continue
		}
		for _, h := range w.want[s] {
			w.rep.Anchors++
			switch got, ok := w.seen[s]; {
			case s > w.rep.Last:
				w.rep.add(ChainProblem{Kind: ProblemMissing, Seq: w.rep.Last + 1, Count: s - w.rep.Last})
			case !ok || !bytes.Equal(got, h):
				w.rep.add(ChainProblem{Kind: ProblemAnchor, Seq: s})
			}
		}
	}
}

// Verify seals what is committed, then hashes the whole chain again and
// compares it with its links and anchors.
func (c *Chain) Verify(ctx context.Context) (ChainReport, error) {
	if _, err := c.Seal(ctx); err != nil {
		return ChainReport{}, err
	}
	q := store.New(c.pool)
	anchors, err := q.AuditAnchors(ctx)
	if err != nil {
		return ChainReport{}, err
	}
	bySeq := map[int64][][]byte{}
	for _, a := range anchors {
		bySeq[a.Seq] = append(bySeq[a.Seq], a.Hash)
	}
	// The first entry follows the start, or the anchor the prune cut at.
	w := newWalker(anchors, func(seq int64, prev []byte) bool {
		if seq == 1 {
			return bytes.Equal(prev, zeroHash)
		}
		for _, h := range bySeq[seq-1] {
			if bytes.Equal(h, prev) {
				return true
			}
		}
		return false
	})
	var after int64
	for {
		rows, err := q.AuditChainPage(ctx, store.AuditChainPageParams{After: after, Lim: verifyPage})
		if err != nil {
			return ChainReport{}, err
		}
		for _, r := range rows {
			l := linkOf(r)
			w.link(l)
			after = l.Seq
		}
		if len(rows) < verifyPage {
			break
		}
	}
	w.anchors()
	n, err := q.AuditUnsealedBefore(ctx, c.now().Add(-unsealedGrace))
	if err != nil {
		return ChainReport{}, err
	}
	if n > 0 {
		w.rep.add(ChainProblem{Kind: ProblemUnsealed, Count: n})
	}
	w.rep.OK = w.rep.Faults == 0
	if w.rep.Problems == nil {
		w.rep.Problems = []ChainProblem{}
	}
	return w.rep, nil
}

// exported is a JSON Lines export's line, as readaudit writes it.
type exported struct {
	ID         int64           `json:"id"`
	At         time.Time       `json:"at"`
	ActorID    int64           `json:"actorId"`
	ActorName  string          `json:"actorName"`
	Action     string          `json:"action"`
	TargetType string          `json:"targetType"`
	TargetID   string          `json:"targetId"`
	TargetName string          `json:"targetName"`
	IP         string          `json:"ip"`
	UserAgent  string          `json:"userAgent"`
	Details    json.RawMessage `json:"details"`
	Seq        int64           `json:"seq"`
	PrevHash   string          `json:"prevHash"`
	Hash       string          `json:"hash"`
}

// VerifyLines checks a JSON Lines export of the log on its own: every
// entry's hash, and the links between entries whose places follow each
// other (an export by date may leave out an entry sealed in its range but
// dated outside it; such a gap is reported as missing). Its first entry's
// prev hash is returned, to compare with an anchor. Entries not sealed
// when exported are counted as unsealed.
func VerifyLines(r io.Reader) (ChainReport, string, error) {
	var links []Link
	unsealed := int64(0)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<16), 1<<24)
	line := 0
	for sc.Scan() {
		line++
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var e exported
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return ChainReport{}, "", fmt.Errorf("line %d: %w", line, err)
		}
		if e.Seq == 0 {
			unsealed++
			continue
		}
		prev, err1 := hex.DecodeString(e.PrevHash)
		hash, err2 := hex.DecodeString(e.Hash)
		if err := errors.Join(err1, err2); err != nil {
			return ChainReport{}, "", fmt.Errorf("line %d: %w", line, err)
		}
		links = append(links, Link{Seq: e.Seq, ID: e.ID, At: e.At, ActorID: e.ActorID, ActorName: e.ActorName,
			Action: e.Action, TargetType: e.TargetType, TargetID: e.TargetID, TargetName: e.TargetName, IP: e.IP,
			UserAgent: e.UserAgent, Details: e.Details, Prev: prev, Hash: hash})
	}
	if err := sc.Err(); err != nil {
		return ChainReport{}, "", err
	}
	sort.Slice(links, func(i, j int) bool { return links[i].Seq < links[j].Seq })
	w := newWalker(nil, nil)
	for _, l := range links {
		w.link(l)
	}
	if unsealed > 0 {
		w.rep.add(ChainProblem{Kind: ProblemUnsealed, Count: unsealed})
	}
	w.rep.OK = w.rep.Faults == 0
	if w.rep.Problems == nil {
		w.rep.Problems = []ChainProblem{}
	}
	first := ""
	if len(links) > 0 {
		first = hex.EncodeToString(links[0].Prev)
	}
	return w.rep, first, nil
}
