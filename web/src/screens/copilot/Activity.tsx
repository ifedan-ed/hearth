// An answer's activity as drawn (activity.ts groups it): by the person's
// choice (Settings, Copilot, "Show steps"; fold.ts)
//   - collapsed (the default): one quiet line saying what was done
//     ("Searched PubMed, read 4 papers · 12 s"), which opens into the
//     whole list of thoughts and steps, failed ones too;
//   - expanded: the list, under the same line, which folds it;
//   - hidden: nothing, until the answer's ⋯ menu shows it (StepsMenu).
// Each answer keeps the person's last choice in this browser (fold.ts,
// "a:<run>", one for all its runs of activity). While an answer is being
// written, the activity at its end is one live line (the step running,
// or "Thinking"), never a list that grows down the screen, unless the
// person opened it.
//
// This module is in the stream helpers' chunk (stream/helpers.ts), with
// its styles, off the Copilot's first-use code: opening a chat waits for
// that chunk anyway, and an answer being written fetches it long before
// its first step.
import { lazy, Suspense, useState } from 'react'
import { Icon } from '../../ui/icons'
import { IconButton } from '../../ui/ui'
import type { ChatItem } from './capi'
import { hasActivity, lineOf, nowOf } from './activity'
import { useFold, useSteps } from './fold'
import { shownRun, type Turn } from './thread'
import { Step } from './views/Step'
import './activity.css'

export type ActivityProps = {
  // turn: the turn it is in; items: the run's thoughts and steps.
  turn: Turn
  items: ChatItem[]
  // now: this activity is where the answer being written is; writing:
  // the answer is being written (its thoughts read "Thinking").
  now: boolean
  writing: boolean
}

// foldOf is a turn's key in fold.ts: its run's (a new question's, until
// the server names its run). Hidden has keys of its own: an answer
// opened while steps were collapsed does not stay open once the person
// hides them, only one shown from its ⋯ menu does.
const foldOf = (t: Turn, mode: string) => `${mode === 'hidden' ? 'h' : 'a'}:${t.meta?.run ?? t.key}`

/** Activity is one run of thoughts and steps. */
export function Activity({ turn, items, now, writing }: ActivityProps) {
  const mode = useSteps()
  const [open, setOpen] = useFold(foldOf(turn, mode), mode === 'expanded')
  // The line counts failed steps only when the whole answer failed, and
  // says how long it took only when no confirmation waited in between.
  const failed = shownRun(turn)?.state === 'failed'
  const timed = !turn.items.some((it) => it.kind === 'action')
  if (mode === 'hidden' && !open) return now ? <div className="cp-thinking" aria-label="Thinking"><span /><span /><span /></div> : null
  if (now && !open) {
    return (
      <div className="cp-activity cp-activity-now" role="status">
        <span className="cp-spin" aria-hidden />
        <span className="cp-activity-line">{nowOf(items)}</span>
      </div>
    )
  }
  return (
    <div className="cp-activity">
      <button type="button" className="cp-activity-head" aria-expanded={open} onClick={() => setOpen(!open)}>
        <span className="cp-activity-line">{now ? nowOf(items) : lineOf(items, failed, timed)}</span>
        <Icon name={open ? 'chevronUp' : 'chevronDown'} size={16} />
      </button>
      {open && (
        <div className="cp-activity-list">
          {items.map((it) => it.step
            ? <Step key={it.id} step={it.step} />
            : (
              <details key={it.id + 'r'} className="cp-reasoning">
                <summary>{writing && !it.text ? 'Thinking' : 'Thought'}</summary>
                <p>{it.reasoning}</p>
              </details>
            ))}
        </div>
      )}
    </div>
  )
}

// The menu itself: its own chunk, fetched when ⋯ is first pressed.
const AnswerMenu = lazy(() => import('./AnswerMenu'))

/**
 * StepsMenu is the answer's ⋯ button while the person keeps steps hidden
 * and the answer has some: its menu's Show steps opens them (as the
 * line and the list) above the answer, and hides them again.
 */
export function StepsMenu({ turn }: { turn: Turn }) {
  const mode = useSteps()
  const [open, setOpen] = useFold(foldOf(turn, mode), false)
  const [at, setAt] = useState<HTMLElement | null>(null)
  if (mode !== 'hidden' || !hasActivity(turn.items)) return null
  return (
    <>
      <IconButton icon="more" label="More" aria-haspopup="menu" onClick={(e) => setAt(e.currentTarget)} />
      {at && <Suspense fallback={null}><AnswerMenu anchor={at} open={open} onToggle={setOpen} onClose={() => setAt(null)} /></Suspense>}
    </>
  )
}
