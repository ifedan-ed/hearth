// How dictated words join the text already in a field: the server has
// applied the spoken commands (internal/dictate ApplyCommands); this adds
// the space before the words and the capital at a sentence's start, which
// only the field's text can tell.

/**
 * joinText is what to insert after `before` (the text up to the cursor)
 * for the dictated `text`: a space between words, none before punctuation
 * or after a line break, and a capital when the words start a sentence
 * (the field is empty, or the text before ends a sentence or a line).
 */
export function joinText(before: string, text: string): string {
  if (!text) return ''
  const prev = before.replace(/[ \t]+$/, '')
  const startsSentence = prev === '' || /[.!?]["')\]]?$/.test(prev) || /\n$/.test(prev)
  let out = text
  if (startsSentence) out = out.replace(/^(\s*)(\p{Ll})/u, (_, sp: string, c: string) => sp + c.toUpperCase())
  const needsSpace = before !== '' && !/\s$/.test(before) && /^[\p{L}\p{N}"'(]/u.test(out)
  return needsSpace ? ' ' + out : out
}
