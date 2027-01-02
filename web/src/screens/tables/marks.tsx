// A row's marks, in the grid's number slot and on a phone's card.
import { Icon } from '../../ui/icons'
import { Badge } from '../../ui/ui'
import type { Row } from './tapi'

// RowMarks are a row's state: waiting for approval or refused (a space's
// list with content approval), or with permissions of its own.
export function RowMarks({ row }: { row: Row }) {
  return (
    <>
      {row.approval === 'pending' && <Badge tone="warn">Pending</Badge>}
      {row.approval === 'draft' && <Badge>Not submitted</Badge>}
      {row.approval === 'rejected' && <Badge>Rejected</Badge>}
      {row.unique && <span className="tv-lock" title="Own permissions"><Icon name="lock" size={14} label="Own permissions" /></span>}
    </>
  )
}
