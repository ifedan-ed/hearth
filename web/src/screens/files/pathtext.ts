// Reading the path typed in Files' path field (PathField.tsx): what was
// typed or pasted as a path, the folder being typed in, and the folders
// offered for the part being typed. Plain functions, tested on their own.
import { pathOf } from './paths'

// MAX_OFFERED: folders offered at once; more are reached by typing on.
const MAX_OFFERED = 8

export type Entry = { name: string; isDir: boolean }

// asPath reads what was typed or pasted as a path in one's tree: an
// address of this Hearth's Files ("https://…/files/all/A/B") is taken
// as its path; anything else is a path from the top, with or without
// the leading "/", and with any trailing "/" dropped.
export function asPath(text: string): string {
  const t = text.trim()
  if (/^https?:\/\//i.test(t)) {
    try {
      const u = new URL(t)
      if (u.origin === location.origin && /^\/files(\/|$)/.test(u.pathname)) return pathOf(u.pathname)
    } catch { /* not an address: read as a path */ }
  }
  return '/' + t.split('/').filter(Boolean).join('/')
}

// splitTyped is the folder being typed in and the start of the name typed
// after it: "/A/Rep" is "/A" and "Rep", "/A/" is "/A" and "".
export function splitTyped(text: string): { dir: string; prefix: string } {
  const t = text.trim().replace(/^(?!\/)/, '/')
  const i = t.lastIndexOf('/')
  return { dir: asPath(t.slice(0, i + 1)), prefix: t.slice(i + 1) }
}

// offered is the folders in names starting with prefix, without case,
// in the listing's order, an exact name first.
export function offered(names: Entry[], prefix: string): string[] {
  const p = prefix.toLowerCase()
  const dirs = names.filter((n) => n.isDir && n.name.toLowerCase().startsWith(p)).map((n) => n.name)
  const exact = dirs.indexOf(prefix)
  if (exact > 0) dirs.unshift(dirs.splice(exact, 1)[0])
  return dirs.slice(0, MAX_OFFERED)
}
