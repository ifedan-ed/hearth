// The folders this device shows as a Timeline (docs/decisions.md, "Files'
// views"): Timeline is chosen for one folder and kept for that folder
// only. A folder is known by its id, so a renamed or moved folder keeps
// its Timeline and a new folder given the old name does not take it; the
// path is kept beside the id so the first paint, before the folder is
// read, is already right. Entries kept before ids (a bare path) match by
// path until the folder is next opened, when they take its id.

// Mark is one folder shown as a Timeline: id 0 is a path not yet tied to
// a folder.
export type Mark = { id: number; path: string }

const KEY = 'hearth-files-timelines'
// KEEP: the most folders kept, newest first.
const KEEP = 50

// loadMarks reads the device's list; anything malformed is left out.
export function loadMarks(): Mark[] {
  try {
    const v: unknown = JSON.parse(localStorage.getItem(KEY) ?? '[]')
    if (!Array.isArray(v)) return []
    return v.flatMap((x): Mark[] => {
      if (typeof x === 'string') return [{ id: 0, path: x }]
      if (x && typeof x === 'object' && typeof x.path === 'string' && typeof x.id === 'number') return [{ id: x.id, path: x.path }]
      return []
    })
  } catch {
    return []
  }
}

export function saveMarks(list: Mark[]) {
  try {
    localStorage.setItem(KEY, JSON.stringify(list))
  } catch {
    // Private mode or a full store: the choice lasts this visit.
  }
}

// isTimeline: the folder at dir, whose id is known once it is read (null
// before), is shown as a Timeline.
export function isTimeline(list: Mark[], dir: string, id: number | null): boolean {
  if (id === null) return list.some((m) => m.path === dir)
  return list.some((m) => m.id === id || (m.id === 0 && m.path === dir))
}

// settle brings the list up to date with a folder just read: a bare path
// takes its id, a folder that moved takes its new path. null: nothing to
// change.
export function settle(list: Mark[], dir: string, id: number | null): Mark[] | null {
  if (id === null) return null
  let changed = false
  const next = list.map((m) => {
    if ((m.id === 0 && m.path === dir) || (m.id === id && m.path !== dir)) {
      changed = true
      return { id, path: dir }
    }
    return m
  })
  return changed ? next : null
}

// choose records the view chosen for the folder: Timeline puts it first,
// anything else takes it out. Another folder's old entry at the same path
// goes too.
export function choose(list: Mark[], dir: string, id: number | null, timeline: boolean): Mark[] {
  const rest = list.filter((m) => m.path !== dir && (id === null || m.id !== id))
  return timeline ? [{ id: id ?? 0, path: dir }, ...rest].slice(0, KEEP) : rest
}
