package index

import (
	"context"
	"encoding/json"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/vectors"
)

// The embedding job: vectors for the documents waiting for them, many
// documents to a call.
//
// Embedding is a call to the model through LiteLLM, and a call costs
// about the same for one part as for thirty: done document by document
// inside the indexing job, it held each of the lane's two places for
// a second or more and was what limited the backfill (about 70 documents
// a minute on the evaluation corpus, while reading them took
// milliseconds). So the indexing job only stores text and asks for this
// job; this one takes the waiting documents in pages and embeds their
// parts in calls packed to the model's token limits (internal/embed,
// budget.go: at most embed.Batch parts, two calls at once). A call the
// provider refuses for its size is halved there and sent again, so a page
// of dense parts never fails the job.
//
// One job at a time (one key). The job queue merges a request into a
// running job of the same key, so the job goes on until nothing waits,
// and a tick every two minutes asks again if anything was left (a request
// that arrived as it finished).

// embedPage is how many documents one page takes.
const embedPage = 64

// embedTick is how often the job is asked for when documents wait.
const embedTick = 2 * time.Minute

// queueEmbed asks for the embedding job.
func (s *Service) queueEmbed(ctx context.Context, prio int) error {
	_, err := s.Jobs.EnqueueAt(ctx, kindEmbed, kindEmbed, nil, time.Now(), prio)
	return err
}

// embedDue asks for the embedding job when documents wait for vectors
// (the tick).
func (s *Service) embedDue(ctx context.Context, _ json.RawMessage) error {
	set, err := s.settings(ctx)
	if err != nil || set.EmbedModel == "" || !s.meaningPossible() {
		return err
	}
	// The collection made, or made again when an older Hearth made it
	// another way (which leaves its documents waiting to be embedded).
	emb, vec, err := s.meaning(ctx)
	if err != nil || vec == nil {
		return err
	}
	if err := s.ensureCollection(ctx, emb, vec); err != nil {
		return err
	}
	n, err := s.q.IndexDocsToEmbedCount(ctx, set.EmbedModel)
	if err != nil || n == 0 {
		return err
	}
	return s.queueEmbed(ctx, Later)
}

// runEmbed embeds the waiting documents, page by page, until none wait.
func (s *Service) runEmbed(ctx context.Context, _ json.RawMessage) (err error) {
	defer func() {
		if err != nil {
			// The collection may be gone (dropped by another process, or
			// Qdrant lost its data): the next try looks, and makes it.
			s.vecMu.Lock()
			s.vecDims = 0
			s.vecMu.Unlock()
		}
	}()
	for {
		emb, vec, err := s.meaning(ctx)
		if err != nil || vec == nil {
			return err
		}
		if err := s.ensureCollection(ctx, emb, vec); err != nil {
			return err
		}
		set, err := s.q.IndexSettings(ctx)
		if err != nil || set.EmbedModel != emb.Model() {
			return err
		}
		rows, err := s.q.IndexDocsToEmbed(ctx, store.IndexDocsToEmbedParams{Model: emb.Model(), Lim: embedPage})
		if err != nil || len(rows) == 0 {
			return err
		}
		var (
			texts  []string
			points []vectors.Point
		)
		// Bound both the model input and the vector write, even for
		// a batch of whole books. Publish only after the final write.
		flush := func() error {
			if len(texts) == 0 {
				return nil
			}
			vecs, err := emb.Embed(ctx, texts)
			if err != nil {
				return err
			}
			for i := range points {
				points[i].Vector = vecs[i]
			}
			err = vec.Upsert(ctx, points)
			texts, points = texts[:0], points[:0]
			return err
		}
		ids := make([]int64, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		if err := vec.Delete(ctx, vectors.Filter{Must: []any{vectors.MatchAny("doc", ids)}}); err != nil {
			return err
		}
		for _, r := range rows {
			d := Doc{Kind: r.Kind, Ref: r.Ref, Scope: r.Scope, Dirs: r.Dirs, Title: r.Title, People: r.People, Date: r.DocDate}
			// A twin embedded meanwhile (an earlier page) gives its
			// vectors.
			twin, err := s.twinPoints(ctx, vec, r.ID, r.Hash, emb.Model(), d)
			if err != nil {
				return err
			}
			if twin != nil {
				if err := writeTwin(ctx, vec, twin); err != nil {
					return err
				}
				continue
			}
			for after := int32(-1); ; {
				parts, err := s.q.IndexPartsBatch(ctx, store.IndexPartsBatchParams{Hash: r.Hash, N: after})
				if err != nil {
					return err
				}
				for _, p := range parts {
					after = p.N
					if pageOf(p.Heading) > int(set.EmbedPages) {
						continue
					}
					texts = append(texts, EmbedText(r.Title, p.Heading, p.Body))
					points = append(points, vectors.Point{ID: pointID(r.ID, int(p.N)), Payload: payload(r.ID, int(p.N), d)})
					if len(points) == 256 {
						if err := flush(); err != nil {
							return err
						}
					}
				}
				if len(parts) < 256 {
					break
				}
			}
		}
		if err := flush(); err != nil {
			return err
		}
		for _, r := range rows {
			if err := s.q.IndexDocEmbedded(ctx, store.IndexDocEmbeddedParams{ID: r.ID, VecModel: emb.Model(), Hash: r.Hash,
				Scope: r.Scope, Dirs: nonNil(r.Dirs), Pages: set.EmbedPages}); err != nil {
				return err
			}
		}
	}
}
