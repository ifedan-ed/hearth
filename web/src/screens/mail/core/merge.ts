/**
 * Combine the mail server's full-text results with search-by-meaning
 * results using reciprocal rank fusion (RRF).
 *
 * RRF only needs ranks, not comparable scores, which is exactly the
 * situation here: the server's text ranking and vector similarity are on
 * unrelated scales. A mail found by both rises to the top; a mail found by
 * only one still appears. k = 60 is the constant from the original paper
 * (Cormack et al., 2009) and works well without tuning.
 */
export interface Ranked {
  id: string
  /** Which searches found it. */
  via: { text: boolean, meaning: boolean }
  score: number
}

export function reciprocalRankFusion(textIds: string[], meaningIds: string[], k = 60): Ranked[] {
  return fuse([{ ids: textIds, source: 'text' }, { ids: meaningIds, source: 'meaning' }], k)
}

/** One ranked list for fusion: where it came from, and how much it counts. */
export interface RankedList { ids: string[], source: 'text' | 'meaning', weight?: number }

/**
 * Fuse any number of ranked lists into one ranking. Each list adds
 * weight / (k + rank) for every id it holds; an id found by several lists
 * (the words in the subject, the words anywhere, and the meaning) rises
 * above one found by a single list.
 */
export function fuse(lists: RankedList[], k = 60): Ranked[] {
  const byId = new Map<string, Ranked>()
  for (const list of lists) {
    const seen = new Set<string>()
    list.ids.forEach((id, rank) => {
      if (seen.has(id)) return
      seen.add(id)
      let entry = byId.get(id)
      if (!entry) {
        entry = { id, via: { text: false, meaning: false }, score: 0 }
        byId.set(id, entry)
      }
      entry.via[list.source] = true
      entry.score += (list.weight ?? 1) / (k + rank + 1)
    })
  }
  // Ties keep the order of first appearance (Map order), so equal scores
  // do not reshuffle between runs.
  return [...byId.values()].sort((a, b) => b.score - a.score)
}

/**
 * Drop the weak tail of search-by-meaning hits. Vector search always
 * returns its full limit, however unrelated the last hits are; with bge-m3
 * the scores of unrelated mail bunch together a few hundredths below the
 * real matches. Keeping hits within `margin` of the best one (and at least
 * `min`) removes that tail without a fixed threshold that would depend on
 * the model's score scale.
 */
export function strongHits<T extends { score: number }>(hits: T[], margin = 0.07, min = 3): T[] {
  if (hits.length === 0) return hits
  const best = Math.max(...hits.map((h) => h.score))
  return hits.filter((h, i) => i < min || h.score >= best - margin)
}
