// Administration, Legal holds (docs/plans/organisations.md, O7): the people
// nothing of whom is deleted for good (their trash, their files' versions,
// their account, their mail through Hearth and on Hearth Mail, their Talk
// messages) and the spaces nothing in whose libraries is (nor the space
// itself) until an admin releases the hold. Putting and releasing a hold
// are audited.
import { useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { ago, when } from '../../lib/format'
import { useUsable } from '../../lib/usable'
import { RecipientSearch, type Recipient } from '../../people/RecipientSearch'
import { Icon } from '../../ui/icons'
import { useRows } from '../../ui/find'
import { ask, Button, Dialog, Empty, ErrorText, Field, useAction } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import '../settings/settings.css'
import '../../ui/shared.css'

export function Holds() {
  const { data, error, reload } = useData(() => api<Schemas['HoldsOutputBody']>('GET', '/admin/holds'))
  const [picked, setPicked] = useState<Recipient | null>(null)
  // A space picked to hold (its id and title); spaces are listed when
  // the picker opens.
  const [space, setSpace] = useState<{ id: number; title: string } | null>(null)
  const [spaces, setSpaces] = useState<Schemas['AdminSpace'][] | null>(null)
  const [reason, setReason] = useState('')
  useUsable(data !== null)
  const put = useAction(async () => {
    if (space) await api('PUT', `/admin/holds/spaces/${space.id}`, { reason })
    else await api('PUT', `/admin/holds/${picked!.id}`, { reason })
    setPicked(null)
    setSpace(null)
    setReason('')
    await reload()
  })
  const releaseSpace = useAction(async (h: Schemas['SpaceHold']) => {
    if (!(await ask(`Release the hold on ${h.title}?`, 'Release'))) return
    await api('DELETE', `/admin/holds/spaces/${h.spaceId}`)
    await reload()
  })
  const pickSpace = useAction(async () => {
    const r = await api<Schemas['AdminSpacesOutputBody']>('GET', '/admin/spaces')
    setSpaces(r.spaces ?? [])
  })
  const release = useAction(async (h: Schemas['Hold']) => {
    if (!(await ask(`Release the hold on ${h.displayName || h.username}?`, 'Release'))) return
    await api('DELETE', `/admin/holds/${h.userId}`)
    await reload()
  })
  const pages = useRows(data?.holds, (h) => [h.displayName, h.username, h.reason, h.heldBy].join(' '), 'Search holds')
  const spacePages = useRows(data?.spaces, (h) => [h.title, h.reason, h.heldBy].join(' '), 'Search held spaces', { name: 'spaces' })
  if (!data) return <Waiting error={error} retry={reload} />
  const holds = data.holds ?? []
  const spaceHolds = data.spaces ?? []
  const free = (spaces ?? []).filter((x) => !spaceHolds.some((h) => h.spaceId === x.id))
  return (
    <div className="stack">
      <RecipientSearch label="Put a hold on" placeholder="Name or username" kinds={['user']}
        skip={(r) => holds.some((h) => h.userId === r.id)} onPick={async (r) => { setPicked(r); return true }} />
      <ErrorText error={release.error} />
      {pages.find}
      {holds.length === 0 ? <Empty icon="shield" text="No holds" /> : (
        <ul className="list" aria-label="Holds">
          {pages.rows.map((h) => (
            <li key={h.userId}>
              <span className="list-main">
                <span className="list-icon"><Icon name="lock" /></span>
                <span className="list-text">
                  <span className="list-title">{h.displayName || h.username}</span>
                  <span className="muted">{[h.reason, h.heldBy && `by ${h.heldBy}`, h.mailHeld && 'Mail held'].filter(Boolean).join(' · ')}</span>
                </span>
              </span>
              <time className="muted list-meta" dateTime={h.heldAt} title={when(h.heldAt)}>{ago(h.heldAt)}</time>
              <Button onClick={() => void release.run(h)}>Release</Button>
            </li>
          ))}
        </ul>
      )}
      {pages.pager}
      <h2 className="section-title">Spaces</h2>
      {spacePages.find}
      <ErrorText error={releaseSpace.error || pickSpace.error} />
      {spaceHolds.length > 0 && (
        <ul className="list" aria-label="Held spaces">
          {spacePages.rows.map((h) => (
            <li key={h.spaceId}>
              <span className="list-main">
                <span className="list-icon"><Icon name="lock" /></span>
                <span className="list-text">
                  <span className="list-title">{h.title}</span>
                  <span className="muted">{[h.reason, h.heldBy && `by ${h.heldBy}`].filter(Boolean).join(' · ')}</span>
                </span>
              </span>
              <time className="muted list-meta" dateTime={h.heldAt} title={when(h.heldAt)}>{ago(h.heldAt)}</time>
              <Button onClick={() => void releaseSpace.run(h)}>Release</Button>
            </li>
          ))}
        </ul>
      )}
      {spacePages.pager}
      {spaces === null ? (
        <div className="actions"><Button busy={pickSpace.busy} onClick={() => void pickSpace.run()}>Hold a space</Button></div>
      ) : (
        <div className="field">
          <label htmlFor="hold-space">Hold a space</label>
          <select id="hold-space" value="" onChange={(e) => {
            const x = free.find((f) => String(f.id) === e.target.value)
            if (x) setSpace({ id: x.id, title: x.title })
          }}>
            <option value="">Choose a space</option>
            {free.map((x) => <option key={x.id} value={x.id}>{x.title}</option>)}
          </select>
        </div>
      )}
      <Dialog open={picked !== null || space !== null} title="Legal hold" onClose={() => { setPicked(null); setSpace(null); setReason('') }}>
        <form className="stack" onSubmit={(e) => { e.preventDefault(); void put.run() }}>
          <p className="field-value">{space ? space.title : picked?.label}</p>
          <Field label="Reason" maxLength={500} value={reason} onChange={(e) => setReason(e.target.value)} autoFocus />
          <ErrorText error={put.error} />
          <div className="actions"><Button kind="primary" type="submit" busy={put.busy}>Put on hold</Button></div>
        </form>
      </Dialog>
    </div>
  )
}
