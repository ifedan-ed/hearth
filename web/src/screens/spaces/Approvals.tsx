// Approvals: what waits for one's answer (approve or reject, with a
// comment), and what one asked for, with each approver's answer.
import { useState } from 'react'
import { api } from '../../api/client'
import { useData } from '../../lib/data'
import { Link } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Badge, Button, Empty, ErrorText, Loading, Page, toast, useAction } from '../../ui/ui'
import type { Approval } from './sapi'

const purpose: Record<string, string> = { publish: 'Publish', content: 'Approve', signoff: 'Sign off' }
const statusTone: Record<string, 'neutral' | 'accent' | 'warn' | 'ok'> = { pending: 'warn', approved: 'ok', rejected: 'neutral', cancelled: 'neutral' }
const statusName: Record<string, string> = { pending: 'Waiting', approved: 'Approved', rejected: 'Rejected', cancelled: 'Withdrawn' }
const when = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

export default function Approvals({ onChanged }: { onChanged: () => void }) {
  const { data, reload } = useData(() => api<{ approvals: Approval[] }>('GET', '/space-approvals'))
  useUsable(data !== null)
  const mine = data?.approvals.filter((a) => a.mine) ?? []
  const rest = data?.approvals.filter((a) => !a.mine) ?? []
  const changed = () => {
    void reload()
    onChanged()
  }
  return (
    <Page title="Approvals">
      {!data ? <Loading /> : data.approvals.length === 0 ? <Empty icon="approve" text="Nothing to approve" /> : (
        <>
          {mine.length > 0 && <h2 className="space-section">Waiting for you</h2>}
          {mine.map((a) => <ApprovalRow key={a.id} a={a} onChanged={changed} />)}
          {rest.length > 0 && <h2 className="space-section">Others</h2>}
          {rest.map((a) => <ApprovalRow key={a.id} a={a} onChanged={changed} />)}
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
