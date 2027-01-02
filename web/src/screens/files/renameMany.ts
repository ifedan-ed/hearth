// Renaming many files at once (Files' selection bar, Rename with more
// than one selected): the new names worked out from a pattern or a find
// and replace, checked before anything is renamed. Kept apart from the
// dialog so the naming rules are tested without a browser.
//
// A pattern is text with {name} (the file's name without its extension)
// and {n} (a number counting up from Start, padded to Digits), so
// "Holiday {n}" names photos "Holiday 01.jpg", "Holiday 02.jpg". The
// extension always stays; a folder has none.

export type Mode = 'pattern' | 'replace'
export type Rule = { mode: Mode; pattern: string; start: number; digits: number; find: string; replace: string; matchCase: boolean }
export const initialRule: Rule = { mode: 'pattern', pattern: '{name}', start: 1, digits: 2, find: '', replace: '', matchCase: false }

export type Named = { name: string; isDir: boolean }
export type Planned<T> = { item: T; from: string; to: string; problem?: string }

// split is a file name's base and extension ("a.tar.gz" keeps ".gz", as
// the single Rename does; a leading dot is not an extension).
export function split(name: string, isDir: boolean): [string, string] {
  const dot = name.lastIndexOf('.')
  if (isDir || dot <= 0) return [name, '']
  return [name.slice(0, dot), name.slice(dot)]
}

const escapeRe = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')

// plan works out every new name, in the order given. others are the
// names in the folder that are not being renamed: a new name may not
// take one of them, nor be given twice.
export function plan<T extends Named>(items: T[], r: Rule, others: string[]): Planned<T>[] {
  const out = items.map((item, i) => {
    const [base, ext] = split(item.name, item.isDir)
    let next: string
    // (Given by functions: a "$&" in a name is text, not a pattern.)
    if (r.mode === 'pattern') {
      const n = String(Math.max(0, Math.floor(r.start)) + i).padStart(Math.min(Math.max(r.digits, 1), 9), '0')
      next = r.pattern.replace(/\{name\}/g, () => base).replace(/\{n\}/g, n)
    } else {
      next = r.find ? base.replace(new RegExp(escapeRe(r.find), r.matchCase ? 'g' : 'gi'), () => r.replace) : base
    }
    const p: Planned<T> = { item, from: item.name, to: next.trim() + ext }
    if (!next.trim()) p.problem = 'No name'
    return p
  })
  const fold = (s: string) => s.toLowerCase()
  const taken = new Set(others.map(fold))
  const seen = new Map<string, number>()
  for (const p of out) seen.set(fold(p.to), (seen.get(fold(p.to)) ?? 0) + 1)
  for (const p of out) {
    if (p.problem) continue
    if (/[/\\]/.test(p.to)) p.problem = 'No / or \\ in names'
    else if (p.to.length > 250) p.problem = 'Too long'
    else if ((seen.get(fold(p.to)) ?? 0) > 1) p.problem = 'Given twice'
    else if (taken.has(fold(p.to))) p.problem = 'Already in the folder'
  }
  return out
}

// order runs renames so none waits on a name another still holds: a
// file renamed to a name a selected file has now goes after that file
// has moved. A cycle (a to b, b to a) goes through a temporary name.
export function order<T extends Named>(steps: Planned<T>[]): { from: string; to: string; step: Planned<T> }[] {
  const pending = steps.filter((s) => !s.problem && s.from !== s.to)
  const out: { from: string; to: string; step: Planned<T> }[] = []
  const holding = (name: string) => pending.some((s) => s.from.toLowerCase() === name.toLowerCase())
  while (pending.length) {
    const i = pending.findIndex((s) => !holding(s.to) || s.from.toLowerCase() === s.to.toLowerCase())
    if (i >= 0) {
      const [s] = pending.splice(i, 1)
      out.push({ from: s.from, to: s.to, step: s })
      continue
    }
    // Every remaining one waits on another: move one aside first.
    const s = pending[0]
    const aside = `${s.from}.renaming-${Date.now().toString(36)}`
    out.push({ from: s.from, to: aside, step: s })
    s.from = aside
  }
  return out
}
