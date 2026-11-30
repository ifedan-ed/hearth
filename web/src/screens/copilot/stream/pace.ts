// The pace an answer being written is revealed at.
//
// Words reach the browser unevenly: a fast model sends a burst of
// twenty words in one network read, then nothing for a moment; a slow
// one dribbles. Drawn as they arrive, a fast answer jumps a line at a
// time and a slow one stutters. So what has arrived is buffered and
// revealed a word at a time on animation frames, at a steady rate that
// speeds up as the buffer grows: the buffer is drained within about
// DRAIN seconds, so a fast model never lags far behind, and a word is
// never kept waiting long while the buffer is short: at least one every
// GAP milliseconds (every other frame), which keeps the drawing to about
// thirty commits a second however the words arrive, fewer than one a
// word (copilot-speed.spec.ts holds it so).
//
// The first word is revealed on the first frame after it arrives, the
// same frame it was drawn on before: the reveal adds no wait to the
// first word (docs/copilot-v2.md, C7). The store (../store.ts) runs the
// frames; this is the arithmetic, kept apart to be tested exactly.

/** DRAIN is how long a full buffer takes to be revealed (seconds). */
export const DRAIN = 0.3

/** GAP is the least time between two reveals (ms), the first word aside. */
export const GAP = 30

/**
 * Pace is a reveal's progress: characters shown, a fraction of a word
 * owed, and when the last words were revealed (ms on the caller's clock).
 */
export type Pace = { shown: number; owed: number; at: number }


/**
 * step reveals the next words of text after pace.shown for a frame dt
 * milliseconds long, ending at now: at least one word once GAP has
 * passed since the last reveal, more as the buffer grows. A word is its
 * characters and the spaces after it, so a step ends where the next word
 * begins (the last word may still be growing). The same pace comes back
 * when nothing is revealed (the caller then draws nothing).
 */
export function step(text: string, pace: Pace, dt: number, now: number): Pace {
  if (pace.shown >= text.length) return pace.owed === 0 ? pace : { ...pace, owed: 0 }
  const buffered = words(text, pace.shown)
  const rate = buffered / DRAIN // words a second
  const owed = pace.owed + (rate * Math.min(dt, 250)) / 1000
  if (owed < 1 && now - pace.at < GAP) return { ...pace, owed }
  const n = Math.max(1, Math.floor(owed))
  const shown = advance(text, pace.shown, n)
  // Drained: nothing is owed, or the next burst would start with a jump.
  return { shown, owed: shown >= text.length ? 0 : Math.max(0, owed - n), at: now }
}

// words counts the words in text after from.
function words(text: string, from: number): number {
  let n = 0
  let inWord = false
  for (let i = from; i < text.length; i++) {
    const space = isSpace(text.charCodeAt(i))
    if (!space && !inWord) n++
    inWord = !space
  }
  return n
}

// advance moves past n words (and the spaces after each) from from.
function advance(text: string, from: number, n: number): number {
  let i = from
  // Spaces before the first word belong to it.
  while (i < text.length && isSpace(text.charCodeAt(i))) i++
  for (let k = 0; k < n && i < text.length; k++) {
    while (i < text.length && !isSpace(text.charCodeAt(i))) i++
    while (i < text.length && isSpace(text.charCodeAt(i))) i++
  }
  return i
}

function isSpace(c: number): boolean {
  return c === 32 || c === 10 || c === 9 || c === 13
}
