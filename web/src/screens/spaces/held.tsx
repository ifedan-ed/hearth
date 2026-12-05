// A comment held for review (internal/spaces comments.go): its page and
// space, who wrote it, the text, the moderation's scores, and Approve and
// Reject. Spaces' Approvals lists those on pages one manages; the admins'
// Comments screen lists every one (api names whose review is asked).
import { api as call, type Schemas } from '../../api/client'
import { ago, when } from '../../lib/format'
import { Link } from '../../lib/router'
import { Badge, Button, ErrorText, toast, useAction } from '../../ui/ui'
import './held.css'

export type HeldComment = Schemas['HeldComment']

// scoreText lists the categories that scored, highest first.
export function scoreText(scores: Record<string, number> | undefined) {
  return Object.entries(scores ?? {}).filter(([, v]) => v >= 0.05).sort((a, b) => b[1] - a[1])
    .map(([k, v]) => `${k.replace('_', ' ')} ${Math.round(v * 100)}%`).join(' · ')
}

export function HeldRow({ c, api, onChanged }: { c: HeldComment; api: '/space-comments' | '/admin/comments'; onChanged: () => void }) {
  const review = useAction(async (approve: boolean) => {
    await call('POST', `${api}/${c.id}/review`, { approve })
    toast(approve ? 'Approved' : 'Rejected')
    onChanged()
  })
  const scores = scoreText(c.scores)
  return (
    <article className="held-row" aria-label={`Comment on ${c.pageTitle}`}>
      <div className="held-head">
        <Badge tone="warn">Held</Badge>
        <Link href={c.link}>{c.pageTitle}</Link>
        <span className="muted">{c.spaceTitle}</span>
      </div>
      <span className="muted">{c.author || 'Someone'} · <time dateTime={c.createdAt} title={when(c.createdAt)}>{ago(c.createdAt)}</time>{scores && ` · ${scores}`}</span>
      <p className="held-body">{c.body}</p>
      <ErrorText error={review.error} />
      <div className="actions">
        <Button onClick={() => void review.run(false)} busy={review.busy}>Reject</Button>
        <Button kind="primary" onClick={() => void review.run(true)} busy={review.busy}>Approve</Button>
      </div>
    </article>
  )
}
