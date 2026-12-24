// What an interview adds to a Talk call for its interviewers: who this is
// and the time left in the call's top bar, Finish, and shortly before the
// end a quiet word with who is next and two more minutes. The applicant sees
// none of it. Drawn from among the call's controls (LiveView's tools) into
// the call's own parts, as its extras are (talk/call/Extras.tsx).
import { useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Icon } from '../../ui/icons'
import { Avatar, Button, ErrorText, useAction } from '../../ui/ui'
import type { MyItem } from './iapi'
import { bareName } from './names'
import '../talk/call/extras.css'

// SOON: the word comes with this much left.
const SOON = 2 * 60_000

export function RoundTools({ item, next, left, time, ask, scores }: {
  item: MyItem; next?: MyItem; left: number; time: (t: string) => string; ask: (what: 'finish' | 'more') => Promise<unknown>
  // scores: the button of the score sheet beside the call.
  scores: { open: boolean; press: () => void }
}) {
  const at = useRef<HTMLSpanElement>(null)
  const [parts, setParts] = useState<{ top: Element | null; full: Element | null }>({ top: null, full: null })
  useLayoutEffect(() => {
    const full = at.current?.closest('.call-full') ?? null
    setParts({ full, top: full?.querySelector('.call-top') ?? null })
  }, [])
  const act = useAction(ask)
  const s = Math.max(0, Math.ceil(left / 1000))
  const soon = left <= SOON
  const who = item.with.join(' and ')
  const after = next && `Next at ${time(next.start)}: ${next.with.join(' and ') || next.title}`
  return (
    <>
      <span ref={at} hidden />
      <button type="button" className={`call-ctl big${scores.open ? ' active' : ''}`} aria-label="Scores" title="Scores" aria-pressed={scores.open} onClick={scores.press}><Icon name="forms" size={24} /></button>
      {parts.top && createPortal(
        <>
          <span className={`call-room-line iv-line${soon ? ' iv-soon' : ''}`}>
            <Icon name="timer" size={16} /><span>{who}</span>
            <time className="call-timer" aria-label={`${Math.ceil(s / 60)} min left`}>{Math.floor(s / 60)}:{String(s % 60).padStart(2, '0')}</time>
          </span>
          <button type="button" className="btn call-end-all" disabled={act.busy} onClick={() => void act.run('finish')}>Finish</button>
        </>, parts.top)}
      {soon && parts.full && createPortal(
        <div className="call-said iv-said" role="status">
          <div className="call-said-item" data-surface="card">
            {next?.with[0] && <Avatar name={bareName(next.with[0])} size={28} />}
            <span className="call-said-text"><strong>{s ? 'Less than 2 minutes left' : 'Time is up'}</strong>{after && <span className="iv-after">{after}</span>}<ErrorText error={act.error} /></span>
            {!!item.more && <Button busy={act.busy} onClick={() => void act.run('more')}>{`${item.more} more ${item.more === 1 ? 'minute' : 'minutes'}`}</Button>}
          </div>
        </div>, parts.full)}
    </>
  )
}
