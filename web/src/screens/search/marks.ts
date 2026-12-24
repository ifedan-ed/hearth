// Where the words of a search stand in a text: for names, which the
// servers send unmarked, and for how well a name answers the search.
import type { Snippet } from '../../shell/modules'

const wordsOf = (term: string) => term.toLowerCase().split(/\s+/).filter(Boolean)
const literal = (w: string) => w.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')

// One pattern for all: Safari's engine is slow to build one of these, and
// every name of every answer is scored.
const letter = /[\p{L}\p{N}]/u
const beginsWord = (n: string, w: string) => {
  for (let i = n.indexOf(w); i >= 0; i = n.indexOf(w, i + 1)) if (!i || !letter.test(n[i - 1])) return true
  return false
}

/** marksOf is a text with the search's words marked. */
export function marksOf(text: string | undefined, term: string): Snippet {
  const words = wordsOf(term)
  if (!text || !words.length) return { text: text ?? '', marks: [] }
  return { text, marks: [...text.matchAll(new RegExp(words.map(literal).join('|'), 'giu'))].map((m) => [m.index, m.index + m[0].length]) }
}

/** nameScore is how well a name answers a search: 4 it is the term (its
 *  ending aside), 3 begins with it, 2 has every word at a word's start,
 *  1 has every word somewhere, 0 does not (it was found by its contents). */
export function nameScore(name: string, term: string): number {
  const n = name.toLowerCase(), words = wordsOf(term), t = words.join(' ')
  if (!t || !words.every((w) => n.includes(w))) return 0
  if (n === t || n.replace(/\.\w+$/, '') === t) return 4
  if (n.startsWith(t)) return 3
  return words.every((w) => beginsWord(n, w)) ? 2 : 1
}

/** near is a passage from shortly before its first marked word, so that
 *  the word is seen where only a line of it fits. */
export function near({ text, marks }: Snippet, room = 40): Snippet {
  const from = marks.length && marks[0][0] > room ? text.lastIndexOf(' ', marks[0][0] - room / 2) + 1 : 0
  return from ? { text: '…' + text.slice(from), marks: marks.map(([a, b]) => [a - from + 1, b - from + 1]) } : { text, marks }
}
