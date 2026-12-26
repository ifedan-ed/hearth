// Approvals: what waits for one's answer (approve or reject, with a
// comment), what one asked for, with each approver's answer, and the
// comments held for review on pages one manages (HeldComments).
import { useState } from 'react'
import { api } from '../../api/client'
import { useData } from '../../lib/data'
import { Link } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { useRows } from '../../ui/pager'
import { Badge, Button, Empty, ErrorText, Loading, Page, toast, useAction } from '../../ui/ui'
import { HeldRow, type HeldComment } from './held'
import type { Approval } from './sapi'
import { NotNow, steady } from './SpacesScreen'

const purpose: Record<string, string> = { publish: 'Publish', content: 'Approve', signoff: 'Sign off' }
const statusTone: Record<string, 'neutral' | 'accent' | 'warn' | 'ok'> = { pending: 'warn', approved: 'ok', rejected: 'neutral', cancelled: 'neutral' }
const statusName: Record<string, string> = { pending: 'Waiting', approved: 'Approved', rejected: 'Rejected', cancelled: 'Withdrawn' }
const when = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

export default function Approvals({ onChanged }: { onChanged: () => void }) {
  const { data, error, reload } = useData(() => steady(() => api<{ approvals: Approval[] }>('GET', '/space-approvals')))
  const held = useData(() => steady(() => api<{ comments: HeldComment[] }>('GET', '/space-comments/held')))
  useUsable(data !== null && held.data !== null)
  const heldList = held.data?.comments ?? []
  const mine = data?.approvals.filter((a) => a.mine) ?? []
  const rest = data?.approvals.filter((a) => !a.mine) ?? []
  const words = (a: Approval) => `${a.title} ${a.spaceTitle} ${a.requester}`
  const heldPages = useRows(heldList, () => '', '', { name: 'comments' })
  const minePages = useRows(mine, words, 'Search what waits for you')
  const restPages = useRows(rest, words, 'Search the others', { name: 'others' })
  const changed = () => {
    void reload()
    onChanged()
  }
  return (
    <Page title="Approvals">
      {(error && !data) || (held.error && !held.data) ? <NotNow retry={() => Promise.all([reload(), held.reload()])} /> : !data || !held.data ? <Loading /> : data.approvals.length === 0 && heldList.length === 0 ? <Empty icon="approve" text="Nothing to approve" /> : (
        <>
          {heldList.length > 0 && <h2 className="space-section">Comments</h2>}
          {heldPages.rows.map((c) => <HeldRow key={c.id} c={c} api="/space-comments" onChanged={() => { void held.reload(); onChanged() }} />)}
          {heldPages.pager}
          {mine.length > 0 && <h2 className="space-section">Waiting for you</h2>}
          {minePages.find}
          {minePages.rows.map((a) => <ApprovalRow key={a.id} a={a} onChanged={changed} />)}
          {minePages.pager}
          {rest.length > 0 && <h2 className="space-section">Others</h2>}
          {restPages.find}
          {restPages.rows.map((a) => <ApprovalRow key={a.id} a={a} onChanged={changed} />)}
          {restPages.pager}
        </>
      )}
    </Page>
  )
}

function ApprovalRow({ a, onChanged }: { a: Approval; onChanged: () => void }) {
  const [comment, setComment] = useState('')
  const decide = useAction(async (approve: boolean) => {
    await api('POST', `/space-approvals/${a.id}/decide`, { approve, comment })
    toast(approve ? 'Approved' : 'Rejected')
    onChanged()
  })
  return (
    <article className="space-approval" aria-label={`${purpose[a.purpose]} ${a.title}`}>
      <div className="space-approval-head">
        <Badge tone="accent">{purpose[a.purpose]}</Badge>
        <Link href={a.link}>{a.title}</Link>
        <span className="muted">{a.spaceTitle}</span>
        <Badge tone={statusTone[a.status]}>{statusName[a.status]}</Badge>
      </div>
      <span className="muted">
        {a.requester || 'Someone'} · {when.format(new Date(a.createdAt))}
        {a.dueAt && ` · due ${when.format(new Date(a.dueAt))}`}
        {a.mode === 'all' && ' · everyone must approve'}
      </span>
      {a.message && <p>{a.message}</p>}
      {a.responses.length > 0 && (
        <ul className="responses">
          {a.responses.map((r, i) => <li key={i}>{r.name}: {r.decision === 'approved' ? 'approved' : 'rejected'}{r.comment && ` (${r.comment})`}</li>)}
        </ul>
      )}
      {a.mine && (
        <div className="stack">
          <textarea className="space-textarea" rows={2} aria-label={`Comment on ${a.title}`} placeholder="Comment" value={comment} onChange={(e) => setComment(e.target.value)} />
          <ErrorText error={decide.error} />
          <div className="actions">
            <Button onClick={() => void decide.run(false)} busy={decide.busy}>Reject</Button>
            <Button kind="primary" onClick={() => void decide.run(true)} busy={decide.busy}>Approve</Button>
          </div>
        </div>
      )}
    </article>
  )
}
