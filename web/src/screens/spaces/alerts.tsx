// AlertButton: one's alert on a library or list (be told of changes at
// once, as a daily summary, or not at all), as a bell in the screen's
// actions that opens a short menu. It replaced a select that read "No
// alerts" in every toolbar, was cut to "No alert:" on a phone, and was
// written twice (library and list). The bell is filled while an alert is on.
import { useState } from 'react'
import { api } from '../../api/client'
import { useData } from '../../lib/data'
import { Icon } from '../../ui/icons'
import { RowMenu } from '../../ui/rowmenu'
import { ErrorText, toast, useAction } from '../../ui/ui'
import type { Alert } from './sapi'

const choices = [
  { frequency: 'now', label: 'Alert me at once' },
  { frequency: 'daily', label: 'Daily summary' },
  { frequency: '', label: 'No alerts' },
] as const

// target names the library or the list, as the alerts API takes it.
export function AlertButton({ space, target }: { space: number; target: { libraryId: number } | { listId: number } }) {
  const { data, error, reload } = useData(() => api<{ alerts: Alert[] }>('GET', `/spaces/${space}/alerts`), [space])
  const [at, setAt] = useState<{ x: number; y: number } | null>(null)
  const current = data?.alerts.find((a) => ('libraryId' in target ? a.libraryId === target.libraryId : a.listId === target.listId))?.frequency ?? ''
  const set = useAction(async (frequency: string) => {
    await api('PUT', `/spaces/${space}/alerts`, frequency ? { ...target, frequency } : target)
    await reload()
    toast(frequency ? 'Alert on' : 'Alert off')
  })
  const label = current === 'now' ? 'Alerts: at once' : current === 'daily' ? 'Alerts: daily summary' : 'Alert me'
  return (
    <>
      <button type="button" className="icon-btn" aria-label={label} title={label} aria-haspopup="menu" aria-pressed={current !== ''}
        disabled={(!data && !error) || set.busy}
        onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setAt({ x: r.right - 220, y: r.bottom + 4 }) }}>
        <Icon name="bell" filled={current !== ''} />
      </button>
      <ErrorText error={set.error} />
      {at && (
        <RowMenu at={at} close={() => setAt(null)}
          actions={choices.map((c) => ({ label: c.label, checked: !!data && current === c.frequency, run: () => void set.run(c.frequency) }))} />
      )}
    </>
  )
}
