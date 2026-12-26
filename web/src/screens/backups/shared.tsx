// What the parts of Administration, Backups share (Admin.tsx, Mail.tsx).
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

// partsDetail is how much a backup held, and how much of it was new.
export function partsDetail(r: Row): string {
  const parts = ((r.report ?? {}) as { parts?: { bytes: number; added: number }[] }).parts ?? []
  const sum = (of: 'bytes' | 'added') => parts.reduce((n, p) => n + (p[of] || 0), 0)
  return parts.length ? `${size(sum('bytes'))} · ${size(sum('added'))} new` : ''
}
