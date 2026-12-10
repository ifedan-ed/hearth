// A table shown live (internal/tables live.go): this tab is among the
// table's watchers while it shows it (again every minute, the server's
// events.WatchEvery), and others' changes, or the event stream coming
// back after a gap, call changed a moment later, once for a burst.
// Loaded when a table is first shown, off the grid's own chunk.
import { api } from '../../api/client'
import { on, onCatchUp } from '../../lib/events'

const WATCH_MS = 60_000

export function watchTable(id: number, changed: () => void): () => void {
  const watch = () => void api('POST', `/tables/${id}/watch`).catch(() => { /* live updates are a nicety */ })
  watch()
  const beat = setInterval(watch, WATCH_MS)
  let soon: ReturnType<typeof setTimeout> | undefined
  const later = () => { clearTimeout(soon); soon = setTimeout(changed, 300) }
  const off = on('tables', (d: { table?: number }) => { if (d.table === id) later() })
  const offCatch = onCatchUp(later)
  return () => { clearInterval(beat); clearTimeout(soon); off(); offCatch() }
}
