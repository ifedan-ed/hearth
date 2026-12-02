// Where a screen was opened from, for its way back: an editor with its own
// address (Office's /office/<id>) returns to the folder by default, but one
// opened from somewhere else (a document made in a Talk chat) carries that
// place as ?from=<path> and its Back returns there.
//
// The opener that sends a document there adds the query itself
// (screens/office/Open.tsx): this module stays in the editor's chunk.
//
// Only an address inside Hearth is taken (one path from the site's root),
// so a link someone was sent cannot send Back to another site.

// fromOf reads ?from= out of a query string; null when absent or not an
// address of this site.
export function fromOf(search: string): string | null {
  const v = new URLSearchParams(search).get('from')
  return v && /^\/(?![/\\])[^\s:]*$/.test(v) ? v : null
}

// chatOf is the Talk chat an address is (/talk/r/<id>), or null.
export function chatOf(from: string | null): number | null {
  const m = from ? /^\/talk\/r\/(\d+)(?:[?#]|$)/.exec(from) : null
  return m ? Number(m[1]) : null
}
