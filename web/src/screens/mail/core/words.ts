/** Picking the words of a subject to find related mail with. */

/**
 * Words of a subject worth matching on: no "Re:" or "Fwd:", no short or
 * common words, no bare numbers, at most six.
 */
export function subjectWords(subject: string): string[] {
  const STOP = new Set(['about', 'after', 'again', 'from', 'have', 'into', 'just', 'more', 'only', 'that', 'their', 'there', 'these', 'this', 'with', 'your', 'what', 'when', 'will', 'were', 'which', 'would', 'please', 'thanks', 'hello'])
  const bare = subject.replace(/^\s*((re|fwd?|aw|wg|sv|tr)\s*:\s*)+/i, '')
  const words = bare.toLowerCase().match(/[\p{L}\p{N}]{4,}/gu) ?? []
  return [...new Set(words.filter((w) => !STOP.has(w) && !/^\d+$/.test(w)))].slice(0, 6)
}

