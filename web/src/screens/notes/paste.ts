// The gate before a paste is sent to the server to be read
// (extensions.ts, pasteRead; internal/notes/paste): does the clipboard
// possibly hold a table or Markdown? Plain words, bare addresses and the
// editor's own copies never do, and are pasted at once with no request.
// Only a gate: what the clipboard is, the server's reader decides.

// What text may hold Markdown at all: a pair of its marks in a line, a
// link or a picture, a sign that starts a block at the start of a line,
// a bullet sign.
const inlineSigns = /\*\S|(^|\W)_\S[^\n]*_|~~\S|`[^`\n]+`|\[[^\]\n]+\]\([^)\n]+\)|!\[|\[\[|<https?:/
const blockSigns = /^[ \t]{0,3}(#{1,6}[ \t]|>|[-+*][ \t]|\d{1,9}[.)][ \t]|={3,}[ \t]*$|-{3,}[ \t]*$|\*{3,}[ \t]*$|```|~~~|\|.*\|[ \t]*$)/m
const bulletSigns = /^[ \t]*[•◦▪▫‣⁃∙●○■□◆◇➢➤·][ \t]/m
// HTML that is more than a wrapper around text (internal/notes/paste's
// list): such HTML is what was copied, and is read as HTML.
const structuredHTML = /<(h[1-6]|ul|ol|li|blockquote|pre|code|a|strong|b|em|i|u|s|del|mark|img|hr|table)[\s>]/i

// mayNeedReading: the clipboard may hold a table (in its HTML, or as
// rows of cells with tabs between) or Markdown. Never the editor's own
// copies (they carry data-pm-slice and are pasted as cut).
export function mayNeedReading(html: string, text: string): boolean {
  if (html.includes('data-pm-slice')) return false
  if (/<table[\s>]/i.test(html)) return true
  if (!text.trim() || (html && structuredHTML.test(html))) return false
  return (text.includes('\t') && text.includes('\n')) || inlineSigns.test(text) || blockSigns.test(text) || bulletSigns.test(text)
}
