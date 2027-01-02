package index

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"hearth/internal/db/store"
	"hearth/internal/extract"
	"hearth/internal/pdfpage"
	"hearth/internal/vectors"
)

// Indexing one document: what the "index.doc" job does.
//
// The steps, each skipped when its result is already there:
//  1. Ask the source for the document as it is now (place, name, hash).
//  2. Its text: by its hash when a text of those bytes exists (a copy, a
//     file moved back), else read the bytes (hashing them as they come),
//     extract, cut into parts and store them.
//  3. Its row: place, description, state.
//  4. Its vectors, when search by meaning is on: copied from a twin
//     (another document with the same bytes), else left to the embedding
//     job (embed.go), which batches many documents into each call.
//
// The order makes a crash harmless: a text is stored before a row points
// at it; a row's vec_model is set only after its points are written.

// State values of a document.
const (
	StateReady   = "ready"
	StateWaiting = "waiting"
	StateSkipped = "skipped"
	StateFailed  = "failed"
)

// Reasons shown in the admin view.
const (
	reasonNoText  = "waiting for text recognition"
	reasonNoOCR   = "no text yet: a scan or a picture (text recognition is off)"
	reasonTooBig  = "larger than 40 MB"
	reasonNothing = "no text"
)

// The six-hour sweep may collect an unreferenced text between storing
// (or finding) it and the first document claiming it. Only those two
// publication steps signal this race to indexNow.
var errTextCollected = errors.New("index: text collected before its document was stored")

// indexDoc is the job's work for one document.
func (s *Service) indexDoc(ctx context.Context, kind, ref string, prio int) error {
	src := s.byKind[kind]
	if src == nil {
		return fmt.Errorf("index: no source for kind %q", kind)
	}
	set, err := s.settings(ctx)
	if err != nil {
		return err
	}
	if !set.Enabled {
		return nil // switched off; switching on queues everything again
	}
	ld, err := src.Load(ctx, kind, ref)
	switch {
	case errors.Is(err, ErrGone):
		return s.Forget(ctx, sameRefs(src, kind), []string{ref})
	case err != nil:
		return err
	}
	if ld.Text != nil {
		// Written by the source: nothing for the reader to judge.
	} else if ld.Skip == "" && !ld.Picture && !s.Reader.Supported(ld.Name, ld.Doc.Mime) {
		// Not a document (a zip, a video): no row at all, and none left
		// from when it was one (renamed from .txt).
		return s.Forget(ctx, sameRefs(src, kind), []string{ref})
	}
	if ld.Text == nil && ld.Skip == "" && !ld.Picture && !s.streamed(ld) && !s.Reader.Plain(ld.Name, ld.Doc.Mime) && ld.Doc.Size > MaxRead {
		ld.Skip = reasonTooBig
	}
	if ld.Doc.Kind != kind {
		// It changed kind (a file moved into a notebook): the row of the
		// old kind goes, the new kind's is written below.
		var others []string
		for _, k := range src.Kinds() {
			if k != ld.Doc.Kind {
				others = append(others, k)
			}
		}
		if err := s.Forget(ctx, others, []string{ref}); err != nil {
			return err
		}
		kind = ld.Doc.Kind
	}
	old, err := s.q.IndexDoc(ctx, store.IndexDocParams{Kind: kind, Ref: ref})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	had := err == nil

	state, reason, hash := StateSkipped, ld.Skip, []byte(nil)
	// The page recognition reads next, when the text waits for it.
	ocrNext := 0
	waitReason := reasonNoText
	if !s.ocrFor(set, kind) {
		waitReason = reasonNoOCR
	}
	// Read already and unchanged: it keeps its text whatever is on now.
	same := had && old.Etag == ld.Doc.Etag && old.Hash != nil && old.State != StateFailed
	if ld.Skip == "" && ld.Picture && ld.Hash == nil && !same && !(ld.Fetch && s.ocrFor(set, kind)) {
		// A picture whose hash the file system has not worked out yet:
		// not read here (photo libraries are large, and the background
		// hashing reads them anyway); when its hash is stored the feed
		// numbers it again and its text row is made then.
		state, reason = StateWaiting, waitReason
	} else if ld.Skip == "" {
		if same && !s.cutBook(ctx, ld, old.Hash) {
			// Unchanged content: only the place may have moved.
			hash = old.Hash
		} else if hash, err = s.textOf(ctx, ld, prio); errors.Is(err, extract.ErrUnsupported) {
			// A binary upload with a text extension can replace an
			// indexed file. Remove its old searchable content. Do not
			// cache an empty extraction against the bytes, since another
			// file can have the correct extension.
			return s.Forget(ctx, sameRefs(src, kind), []string{ref})
		} else if err != nil {
			return err
		}
		t, err := s.q.IndexText(ctx, hash)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: %w", errTextCollected, err)
		}
		if err != nil {
			return err
		}
		switch t.State {
		case "ready":
			state, reason = StateReady, ""
		case "none":
			state, reason = StateSkipped, reasonNothing
			if t.OcrWanted {
				state, reason, ocrNext = StateWaiting, waitReason, int(t.OcrDone)+1
			}
		default:
			state, reason = StateFailed, t.Reason
		}
	}
	d := ld.Doc
	row, err := s.q.PutIndexDoc(ctx, store.PutIndexDocParams{Kind: kind, Ref: ref, Scope: d.Scope, Dirs: nonNil(d.Dirs), Title: d.Title,
		Path: d.Path, Mime: d.Mime, People: nonNilS(d.People), DocDate: d.Date, Size: d.Size, Etag: d.Etag, Hash: hash,
		State: state, Reason: reason, TitleWords: titleWords(d.Title)})
	if err != nil {
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == "23503" && pe.ConstraintName == "index_docs_hash_fkey" {
			return fmt.Errorf("%w: %w", errTextCollected, err)
		}
		return err
	}
	if !had && ld.First != nil {
		ld.First()
	}
	if len(ld.With) > 0 {
		if err := s.Queue(ctx, ld.With, prio); err != nil {
			return err
		}
	}
	if ocrNext > 0 && s.ocrFor(set, kind) {
		// Queued once the row is there, as recognition reads the bytes
		// through it; a job already waiting for that page stays one.
		// At the document's own priority: a file just saved goes ahead
		// of the backlog.
		if err := s.queueOCR(ctx, hash, ocrNext, prio); err != nil {
			return err
		}
	}
	moved := had && (old.Scope != d.Scope || !sameInts(old.Dirs, d.Dirs) || !old.DocDate.Equal(d.Date) || old.Kind != kind)
	return s.vectorsOf(ctx, row.ID, row.VecModel, hash, state, d, moved, had && !bytes.Equal(old.Hash, hash), prio)
}

// cutBook says whether a document read in place (a PDF) holds a text to
// read again though the file is unchanged (staleText): it is read again
// (streamText), once.
func (s *Service) cutBook(ctx context.Context, ld Loaded, hash []byte) bool {
	if !s.streamed(ld) {
		return false
	}
	t, err := s.q.IndexText(ctx, hash)
	return err == nil && staleText(t)
}

// staleText says whether a PDF's stored text is one an earlier Hearth
// read otherwise than this one would:
//   - cut at MaxChars, from before paged documents were kept whole;
//   - read by an older reader of pages (index_texts.reader under
//     pdfpage.Version). The backfill raises the number of every such
//     text the change of reader cannot have touched without reading it
//     (jobs.go, queueOldReads), so what is left is the texts to read
//     again. A scan's recognised text is not the page reader's.
func staleText(t store.IndexText) bool {
	return t.State == "ready" && (t.Cut || t.Reader < pdfpage.Version && !t.Ocr)
}

// textOf is the hash of the document's bytes, its text stored under it
// (read at prio's pace: streamed reads of the backlog wait while the
// server is busy).
func (s *Service) textOf(ctx context.Context, ld Loaded, prio int) (_ []byte, err error) {
	if ld.Text != nil {
		return s.sourceText(ctx, *ld.Text)
	}
	if ld.Hash != nil {
		if _, err := s.q.IndexText(ctx, ld.Hash); err == nil && !s.cutBook(ctx, ld, ld.Hash) {
			return ld.Hash, nil
		} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	if ld.Picture && ld.Hash == nil {
		// Its source knows no hash and has it read now (Fetch).
		if ld.Hash, err = hashOf(ctx, ld); err != nil {
			return nil, err
		}
	}
	if ld.Picture {
		// Nothing to read from a picture until recognition (S2b), which
		// finds it by ocr_wanted.
		return ld.Hash, s.q.AddIndexText(ctx, store.AddIndexTextParams{Hash: ld.Hash, State: "none", OcrWanted: true})
	}
	if s.streamed(ld) {
		return s.streamText(ctx, ld, prio, true)
	}
	start := time.Now()
	data, sum, cut, err := s.readBytes(ctx, ld)
	if err != nil {
		return nil, err
	}
	if _, err := s.q.IndexText(ctx, sum); err == nil {
		return sum, nil // a copy: read once already
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	x, err := s.Reader.Read(ctx, ld.Name, ld.Doc.Mime, data)
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if errors.Is(err, extract.ErrUnsupported) {
		return nil, err
	}
	return sum, s.storeText(ctx, ld, sum, x, err, cut, start)
}

// sourceText stores a text its source wrote (Loaded.Text) under the
// hash of its bytes, cut into parts like any other; a text already there
// (the same words in another document) is kept.
func (s *Service) sourceText(ctx context.Context, text string) ([]byte, error) {
	text, capped := keep(text)
	h := sha256.Sum256([]byte(text))
	sum := h[:]
	if _, err := s.q.IndexText(ctx, sum); err == nil {
		return sum, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	t := store.AddIndexTextParams{Hash: sum, State: "none"}
	if strings.TrimSpace(text) == "" {
		return sum, s.q.AddIndexText(ctx, t)
	}
	t.State, t.Chars, t.Cut = "ready", int32(len(text)), capped
	return sum, s.storeParts(ctx, t, text)
}

// storeParts writes a text's row and its parts in one transaction, so a
// text is never "ready" without its parts.
func (s *Service) storeParts(ctx context.Context, t store.AddIndexTextParams, text string) error {
	parts := Cut(text)
	heads, bodies := make([]string, len(parts)), make([]string, len(parts))
	for i, p := range parts {
		heads[i], bodies[i] = p.Heading, p.Body
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := store.New(tx)
		if err := q.AddIndexText(ctx, t); err != nil {
			return err
		}
		return q.AddIndexParts(ctx, store.AddIndexPartsParams{Hash: t.Hash, Headings: heads, Bodies: bodies})
	})
}

// readBytes reads a document's bytes for the reader, hashing all of them:
// an Office file (or a PDF its source cannot read in place) whole, up to
// MaxRead; plain text up to MaxPlain (the rest is hashed, not kept).
func (s *Service) readBytes(ctx context.Context, ld Loaded) (data, sum []byte, cut bool, err error) {
	rc, err := ld.Open(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	defer rc.Close()
	h := sha256.New()
	var buf bytes.Buffer
	keepAt := int64(MaxRead)
	if s.Reader.Plain(ld.Name, ld.Doc.Mime) {
		keepAt = MaxPlain
	}
	if _, err := io.Copy(io.MultiWriter(h, &limited{w: &buf, n: keepAt}), rc); err != nil {
		return nil, nil, false, err
	}
	return buf.Bytes(), h.Sum(nil), ld.Doc.Size > keepAt, nil
}

// limited keeps the first n bytes written and drops the rest without
// failing the copy (the hash still sees them).
type limited struct {
	w io.Writer
	n int64
}

func (l *limited) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(int64(len(p)), l.n)
		if _, err := l.w.Write(p[:k]); err != nil {
			return 0, err
		}
		l.n -= k
	}
	return len(p), nil
}

// vectorsOf brings a document's points in line with its row: written for
// a new or changed text, their payload moved for a moved document,
// removed for one with no text.
func (s *Service) vectorsOf(ctx context.Context, docID int64, vecModel string, hash []byte, state string, d Doc, moved, changed bool, prio int) error {
	emb, vec, err := s.meaning(ctx)
	if err != nil || vec == nil {
		return err
	}
	switch {
	case state != StateReady:
		if vecModel == "" && !changed {
			return nil
		}
		if err := vec.Delete(ctx, vectors.Filter{Must: []any{vectors.Match("doc", docID)}}); err != nil {
			return err
		}
		return s.q.SetIndexDocVectors(ctx, store.SetIndexDocVectorsParams{ID: docID, VecModel: "", Hash: hash})
	case vecModel == emb.Model():
		if !moved {
			return nil
		}
		return vec.SetPayload(ctx, placePayload(d), vectors.Filter{Must: []any{vectors.Match("doc", docID)}})
	}
	if err := s.ensureCollection(ctx, emb, vec); err != nil {
		return err
	}
	// Points of the document's old text, if any, go first (it may have
	// had more parts).
	if err := vec.Delete(ctx, vectors.Filter{Must: []any{vectors.Match("doc", docID)}}); err != nil {
		return err
	}
	set, err := s.settings(ctx)
	if err != nil {
		return err
	}
	points, err := s.twinPoints(ctx, vec, docID, hash, emb.Model(), d)
	if err != nil {
		return err
	}
	if points == nil {
		// Embedding is a call to the model, batched across documents by
		// the embedding job (embed.go).
		return s.queueEmbed(ctx, prio)
	}
	if err := writeTwin(ctx, vec, points); err != nil {
		return err
	}
	return s.q.SetIndexDocVectors(ctx, store.SetIndexDocVectorsParams{ID: docID, VecModel: emb.Model(), Hash: hash, Pages: set.EmbedPages})
}

func writeTwin(ctx context.Context, vec *vectors.Client, points []vectors.Point) error {
	for start := 0; start < len(points); start += 256 {
		if err := vec.Upsert(ctx, points[start:min(start+256, len(points))]); err != nil {
			return err
		}
	}
	return nil
}

// twinPoints are a document's points made from a twin's vectors (another
// document with the same bytes already in the collection): a copy costs
// one read of Qdrant, no embedding. nil: there is no twin.
func (s *Service) twinPoints(ctx context.Context, vec *vectors.Client, docID int64, hash []byte, model string, d Doc) ([]vectors.Point, error) {
	twin, err := s.q.IndexTwin(ctx, store.IndexTwinParams{Hash: hash, Model: model, ID: docID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	hits, err := vec.Scroll(ctx, vectors.Filter{Must: []any{vectors.Match("doc", twin)}}, MaxChars/partTarget+64, true)
	// A full scroll may be only a prefix. Re-embed rather than
	// publishing a truncated copy as a complete book.
	if err != nil || len(hits) == 0 || len(hits) == MaxChars/partTarget+64 {
		return nil, err
	}
	out := make([]vectors.Point, 0, len(hits))
	for _, h := range hits {
		n, _ := h.Payload["n"].(float64)
		out = append(out, vectors.Point{ID: pointID(docID, int(n)), Vector: h.Vector, Payload: payload(docID, int(n), d)})
	}
	return out, nil
}

// EmbedText is what is embedded for a part: the document's title and the
// part's heading before its words, so a passage is understood in its
// place ("Refund policy" under "Brookside clinic handbook"). Exported for
// the evaluation's calibration of the meaning cutoff, which embeds the
// same.
func EmbedText(title, heading, body string) string {
	head := title
	if heading != "" {
		head += " · " + heading
	}
	return head + "\n\n" + body
}

// payload is a point's: which document and part, and the document's
// place, for the filter.
func payload(docID int64, n int, d Doc) map[string]any {
	p := placePayload(d)
	p["doc"], p["n"], p["ref"] = docID, n, d.Kind+":"+d.Ref
	return p
}

// placePayload is the part of a payload that changes when a document
// moves.
func placePayload(d Doc) map[string]any {
	return map[string]any{"kind": d.Kind, "scope": d.Scope, "dirs": nonNil(d.Dirs), "date": d.Date.Unix(), "people": nonNilS(d.People)}
}

// pointID is a part's point id: a UUID made from the document and part,
// so writing it again replaces it.
func pointID(docID int64, n int) string {
	h := sha256.Sum256([]byte("hearth-content:" + strconv.FormatInt(docID, 10) + ":" + strconv.Itoa(n)))
	x := hex.EncodeToString(h[:16])
	return x[0:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:32]
}

// titleWords is a title for word search: a file name's separators as
// spaces and its extension kept apart ("2026-03_budget_v2.xlsx" is found
// by "budget").
func titleWords(title string) string {
	ext := path.Ext(title)
	base := strings.TrimSuffix(title, ext)
	return strings.NewReplacer("_", " ", ".", " ", "-", " ").Replace(base) + " " + strings.TrimPrefix(ext, ".")
}

// sameRefs are the kinds under which a document of this kind may stand in
// the index: all its source's, as a file moved into a notebook keeps its
// number and becomes a note, or only its own (OwnRefs).
func sameRefs(src Source, kind string) []string {
	if _, ok := src.(OwnRefs); ok {
		return []string{kind}
	}
	return src.Kinds()
}

// Forget removes documents (gone from their source) and their vectors.
func (s *Service) Forget(ctx context.Context, kinds, refs []string) error {
	ids, err := s.q.ForgetIndexDocs(ctx, store.ForgetIndexDocsParams{Kinds: kinds, Refs: refs})
	if err != nil {
		return err
	}
	return s.forgetPoints(ctx, ids)
}

// ForgetUnder removes every document under a folder (it was deleted or
// went to the trash; a restore queues them again).
func (s *Service) ForgetUnder(ctx context.Context, dir int64) error {
	ids, err := s.q.ForgetIndexDocsUnder(ctx, dir)
	if err != nil {
		return err
	}
	return s.forgetPoints(ctx, ids)
}

// ForgetScope removes every document of a scope (a storage removed).
func (s *Service) ForgetScope(ctx context.Context, scope string) error {
	ids, err := s.q.ForgetIndexScope(ctx, scope)
	if err != nil {
		return err
	}
	return s.forgetPoints(ctx, ids)
}

// forgetPoints deletes removed documents' points. Points left by a
// failure here are harmless (every meaning hit is joined to its row, and
// a point without one is never shown) and go within the hour (tidy.go).
func (s *Service) forgetPoints(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	_, vec, err := s.meaning(ctx)
	if err != nil || vec == nil {
		return err
	}
	if err := vec.Delete(ctx, vectors.Filter{Must: []any{vectors.MatchAny("doc", ids)}}); err != nil {
		s.Log.WarnContext(ctx, "index: vectors of forgotten documents not deleted", "docs", len(ids), "err", err)
		return s.q.WantIndexTidy(ctx)
	}
	return nil
}

func shortReason(err error) string {
	msg := err.Error()
	if len(msg) > 300 {
		msg = strings.ToValidUTF8(msg[:300], "") // the cut may split a letter
	}
	return msg
}

func nonNil(v []int64) []int64 {
	if v == nil {
		return []int64{}
	}
	return v
}

func nonNilS(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func sameInts(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
