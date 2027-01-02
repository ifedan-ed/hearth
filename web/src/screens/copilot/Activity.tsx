// An answer's activity as drawn (activity.ts groups it): by the person's
// choice (Settings, Copilot, "Show steps"; fold.ts)
//   - collapsed (the default; Maintainer, 2026-12-02: "don't show tool calls
//     or workings in the chat"): while the answer is written, one live
//     line (three dots, the step in plain words, a chevron) that opens
//     the Summary (Summary.tsx: the timeline of what was done); once
//     written, nothing above the answer, and a quiet Summary beside its
//     tools (StepsMenu) that opens the same sheet;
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
import { Summary } from './Summary'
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

/** workings are every thought and step of a turn, in order, results'
 * steps too (the Summary's rows: "Made a page"). */
const workings = (t: Turn) => t.items.filter((it) => it.step || (it.kind === 'answer' && it.reasoning))

/** Activity is one run of thoughts and steps. */
export function Activity({ turn, items, now, writing }: ActivityProps) {
  const mode = useSteps()
  const [open, setOpen] = useFold(foldOf(turn, mode), mode === 'expanded')
  const [summary, setSummary] = useState(false)
  // The line counts failed steps only when the whole answer failed, and
  // says how long it took only when no confirmation waited in between.
  const failed = shownRun(turn)?.state === 'failed'
  const timed = !turn.items.some((it) => it.kind === 'action')
  if (mode === 'collapsed') {
    // Finished: nothing here; Summary under the answer (StepsMenu).
    if (!now && !summary) return null
    // Working: the one live line, which opens the Summary; that stays
    // open as the answer's words begin.
    return (
      <div className={now ? 'cp-activity cp-activity-now' : undefined} role="status">
        {now && <button type="button" className="cp-live" aria-haspopup="dialog" onClick={() => setSummary(true)}>
          <span className="cp-dots" aria-hidden><span /><span /><span /></span>
          <span className="cp-activity-line">{nowOf(items)}</span>
          <Icon name="chevron" size={16} />
        </button>}
        {summary && <Summary items={workings(turn)} live={writing} onClose={() => setSummary(false)} />}
      </div>
    )
  }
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
          {/* A failed step is not listed (Maintainer, 2026-12-02: "No need for
              errors"): the Copilot was told why and went another way. */}
          {items.filter((it) => it.step?.state !== 'failed').map((it) => it.step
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
 * StepsMenu is what the answer's tools offer of its workings: with steps
 * collapsed, one quiet Summary (its title the one line of what was done)
 * that opens the Summary sheet; while the person keeps
 * steps hidden, the ⋯ button whose menu's Show steps opens them (as the
 * line and the list) above the answer, and hides them again.
 */
export function StepsMenu({ turn }: { turn: Turn }) {
  const mode = useSteps()
  const [open, setOpen] = useFold(foldOf(turn, mode), false)
  const [at, setAt] = useState<HTMLElement | null>(null)
  const [summaryOpen, setSummaryOpen] = useState(false)
  if (mode === 'expanded') return null
  if (mode === 'collapsed') {
    const runs = workings(turn)
    if (runs.length === 0) return null
    const timed = !turn.items.some((it) => it.kind === 'action')
    return (
      <>
        <button type="button" className="cp-activity-head cp-details" aria-haspopup="dialog" title={lineOf(runs, shownRun(turn)?.state === 'failed', timed)}
          onClick={() => setSummaryOpen(true)}>Summary</button>
        {summaryOpen && <Summary items={runs} live={false} onClose={() => setSummaryOpen(false)} />}
      </>
    )
  }
  if (!hasActivity(turn.items)) return null
  return (
    <>
      <IconButton icon="more" label="More" aria-haspopup="menu" onClick={(e) => setAt(e.currentTarget)} />
      {at && <Suspense fallback={null}><AnswerMenu anchor={at} open={open} onToggle={setOpen} onClose={() => setAt(null)} /></Suspense>}
    </>
  )
}
