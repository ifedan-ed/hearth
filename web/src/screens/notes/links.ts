// Following a link between pages written by name ([[Page]], wiki:<target>
// in the editor's document): the server says which page the name means
// now (internal/notes, ResolveFrom). Kept out of napi.ts, which every
// screen with Notes' widget loads, since only the editor follows links.
import { api } from '../../api/client'

// resolvePage is the page a link's target names, from the page it is in
// ("" when no page has that name yet).
export const resolvePage = (from: string, target: string) =>
  api<{ id: string }>('GET', `/notes/pages/${from}/resolve?target=${encodeURIComponent(target)}`).then((r) => r.id)

// wikiTarget is a wiki link's target without its anchor and escapes, as
// the server resolves it (internal/notes/doc, Target).
export function wikiTarget(raw: string): string {
  let out = ''
  for (let i = 0; i < raw.length; i++) {
    const c = raw[i]
    if (c === '\\' && i + 1 < raw.length) { out += raw[++i]; continue }
    if (c === '#') break
    out += c
  }
  return out.trim()
}

