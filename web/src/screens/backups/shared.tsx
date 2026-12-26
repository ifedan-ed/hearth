// What the parts of Administration, Backups share (Admin.tsx,
// Places.tsx, Mail.tsx).
import type { Schemas } from '../../api/client'
import { Badge } from '../../ui/ui'
import { size } from '../files/paths'

export type Overview = Schemas['Overview']
export type Row = Schemas['HistoryRow']

export const pad = (n: number) => String(n).padStart(2, '0')

// StateBadge is a run's outcome. While backups are off (stale), a past
// "Done" is not drawn in the healthy green: it is history, not a sign
// that the server is backed up.
export function StateBadge({ row, stale }: { row?: Row; stale?: boolean }) {
  if (!row) return <Badge>Never</Badge>
  if (row.state === 'running') return <Badge tone="accent">Running</Badge>
  if (row.state !== 'done') return <Badge tone="warn">Failed</Badge>
  return stale ? <Badge>Done</Badge> : <Badge tone="ok">Done</Badge>
}

// partsDetail is how much a backup held, and how much of it was new over
// all its places, named when there are several.
export function partsDetail(r: Row): string {
  const places = ((r.report ?? {}) as { places?: { name: string; parts: { bytes: number; added: number }[] }[] }).places ?? []
  const sum = (p: typeof places[number], of: 'bytes' | 'added') => (p.parts ?? []).reduce((n, x) => n + (x[of] || 0), 0)
  const bytes = Math.max(0, ...places.map((p) => sum(p, 'bytes')))
  if (!bytes) return ''
  return [places.length > 1 && places.map((p) => p.name).join(', '), size(bytes),
    `${size(places.reduce((n, p) => n + sum(p, 'added'), 0))} new`].filter(Boolean).join(' · ')
}
