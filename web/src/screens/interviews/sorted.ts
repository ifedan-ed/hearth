// The order of the Scores tab's lines.
import type { ScoreRow } from './iapi'

// Sort: by the name (the server's order), the average, or a criterion's id.
export type Sort = { by: string; down: boolean }

// sorted puts lines in order; one without a mark is last either way, and
// equal ones keep the server's order.
export function sorted(rows: ScoreRow[], { by, down }: Sort): ScoreRow[] {
  if (by === 'name') return down ? [...rows].reverse() : rows
  const value = (r: ScoreRow) => (by === 'average' ? r.average : r.each[by])
  return [...rows].sort((a, b) => {
    const x = value(a), y = value(b)
    if (x === undefined || y === undefined) return Number(x === undefined) - Number(y === undefined)
    return down ? y - x : x - y
  })
}
