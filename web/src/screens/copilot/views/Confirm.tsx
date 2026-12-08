// The confirmation card: one proposed action, exactly as it will run,
// waiting for the person's Confirm or Decline; afterwards what became of
// it (done with a link to the result, declined, or failed with the
// reason). Every action of every tool uses this one card, so confirming
// always looks and works the same; a tool's own proposal view
// (views/index.ts) may only replace the body that says what will be done.
import { lazy, Suspense } from 'react'
import { Link } from '../../../lib/router'
import { Icon } from '../../../ui/icons'
import { Button } from '../../../ui/ui'
import type { ActionView } from '../capi'
import { views } from './index'
import './action.css'

// A document's text, drawn formatted (DocText.tsx, its own chunk).
const DocText = lazy(() => import('./DocText'))
// A drawing, shown as a picture (Drawing.tsx, its own chunk).
const Drawing = lazy(() => import('./Drawing'))

const stateText: Record<ActionView['state'], string> = { pending: '', done: 'Done', declined: 'Declined', failed: 'Failed' }

export type ConfirmProps = {
  a: ActionView
  // readOnly: a shared chat, where nobody may decide.
  readOnly?: boolean
  decide?: (action: number, yes: boolean) => void
  // busy: a turn is running; the buttons wait for it.
  busy: boolean
}

/** Confirm is the card. */
export function Confirm({ a, readOnly, decide, busy }: ConfirmProps) {
  const Body = views.proposals.for(a.tool)
  return (
    <div className={`cp-action cp-action-${a.state}`} role="group" aria-label={a.summary} data-tool={a.tool}>
      <div className="cp-action-head">
        <Icon name="sparkles" size={18} />
        <strong>{a.summary}</strong>
        {a.state !== 'pending' && <span className={`cp-action-state cp-${a.state}`}>{stateText[a.state]}</span>}
      </div>
      {Body
        ? <Suspense fallback={<Fields a={a} />}><Body action={a} /></Suspense>
        : <Fields a={a} />}
      {a.state === 'pending' && !readOnly && decide && (
        <div className="cp-action-buttons">
          <Button kind="primary" icon="check" disabled={busy} onClick={() => decide(a.id, true)}>Confirm</Button>
          <Button disabled={busy} onClick={() => decide(a.id, false)}>Decline</Button>
        </div>
      )}
      {a.state === 'failed' && a.result && <p className="cp-action-result">{a.result}</p>}
      {a.state === 'done' && a.link && <Link className="cp-action-open" href={a.link}>Open<Icon name="chevron" size={16} /></Link>}
    </div>
  )
}

/**
 * Fields is the generic body: every field of the proposal, as it will be
 * used. A document's text (field.markdown) takes the card's width and is
 * drawn formatted; its Markdown as written stands in while that loads. A
 * drawing (field.picture: an SVG the server cleaned) takes the card's
 * width as a picture; its text is never shown, not even while loading.
 */
export function Fields({ a }: { a: ActionView }) {
  return (
    <dl className="cp-fields">
      {a.fields.map((f) => (
        <div key={f.label} className={f.picture ? 'cp-field cp-field-wide cp-field-picture' : f.markdown ? 'cp-field cp-field-wide cp-field-doc' : 'cp-field'}>
          <dt>{f.label}</dt>
          <dd>{f.picture
            ? <Suspense fallback={null}><Drawing svg={f.value} label={f.label} /></Suspense>
            : f.markdown ? <Suspense fallback={f.value}><DocText text={f.value} /></Suspense> : f.value}</dd>
        </div>
      ))}
    </dl>
  )
}
