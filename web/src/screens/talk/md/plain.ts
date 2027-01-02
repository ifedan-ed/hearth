// A message without its marks, on one line (docs/talk-markdown.md, "The
// plain version"): the chat list's line, a reply's quote, a pin, a
// thread's line, finding words. Code keeps its characters; a link or
// picture leaves its words. internal/plaintext's Of is the same rule
// for the search index; both are held to
// internal/plaintext/testdata/plaintext.json. Its own chunk (text.tsx,
// plainText, says when it is fetched).
export default function plain(t: string): string {
  const kept: string[] = []
  // A piece goes back by its number: one in a link's address goes with it.
  const keep = (s: string) => `\ue000${kept.push(s) - 1}\ue001`
  let fence = ''
  return t.split('\n').map((l) => {
    const f = /^ {0,3}(`{3,}|~{3,})/.exec(l)
    if (fence) return f && f[1].startsWith(fence) && !l.slice(f[0].length).trim() ? (fence = '') : keep(l)
    if (f) return (fence = f[1]), ''
    return l
      // Escaped characters and code spans are set aside, then put back.
      // A code span is a whole run of backticks to the next whole run
      // of the same length.
      .replace(/\\([!-/:-@[-`{-~])|(?<!`)(`+)(?!`)(.+?)(?<!`)\2(?!`)/g, (_, e: string | undefined, _q, c: string) => keep(e ?? c))
      // A rule, or a table's line under its head.
      .replace(/^[ \t]*(?:([-*_])[ \t]*(?:\1[ \t]*){2,}|\|?[ \t]*:?-+:?[ \t]*(?:\|[ \t]*:?-+:?[ \t]*)*\|?[ \t]*)$/, '')
      // What starts a block: quotes, a heading, a bullet, a number, a task's box.
      .replace(/^[ \t]*(?:(?:>|#{1,6}[ \t]|[-+*][ \t]|\d{1,9}[.)][ \t])[ \t]*)*(?:\[[ xX]\][ \t])?/, '')
      .replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1')
      .replace(/<((?:https?:\/\/|mailto:)[^\s<>]+)>/gi, '$1')
      .replace(/\*\*|__|~~/g, '')
      .replace(/(^|[^\w*~])[*_~]([^\s*_~](?:[^*_~]*[^\s*_~])?)[*_~](?![\w*~])/g, '$1$2')
      .replace(/\|/g, ' ')
  }).join(' ').replace(/\ue000(\d+)\ue001/g, (as, n: string) => kept[+n] ?? as).replace(/\s+/g, ' ').trim()
}
