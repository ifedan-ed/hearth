// The Summary of an answer's workings (Maintainer, 2026-12-02, after the
// phone apps of other assistants: "don't show tool calls or workings in
// the chat"): a sheet on a phone, a dialog on a computer, opened from
// the one live line while the answer is written or from Summary under
// it. A vertical timeline: each step that worked as its past-tense phrase
// (ToolStep.did, the server's words) over its own line (the query, the
// file), each thought as a dot row (its first line, the whole of it a
// press away), and while it works and no step runs, "Thinking…" last; a result's
// outcome ("made") is its card in the chat, not repeated here. Failed
// steps are left out: the Copilot was told why and went another way;
// what could not be done at all, its answer says in plain words. It reads
// the turn's items as they come, so it moves on while open.
//
// In the stream helpers' chunk with Activity.tsx.
import { Icon, type IconName } from '../../ui/icons'
import { Dialog } from '../../ui/ui'
import type { ChatItem, ToolStep } from './capi'
import './summary.css'

/** iconOf is a step's mark in the timeline, by what kind of tool it is. */
function iconOf(s: ToolStep): IconName {
  if (/web|pubmed|arxiv|preprint|paper/.test(s.tool)) return 'globe'
  if (/search|find/.test(s.tool)) return 'search'
  if (/mail/.test(s.tool)) return 'mail'
  if (/event|calendar|task|invit/.test(s.tool)) return 'calendar'
  if (/figure|chart|picture|image|svg|page|presentation|report|infographic/.test(s.tool)) return 'image'
  return 'file'
}

const cap = (s: string) => (s ? s[0].toUpperCase() + s.slice(1) : s)

/** Row is one line of the timeline. */
function Row({ it }: { it: ChatItem }) {
  const s = it.step
  if (s) {
    const done = s.state === 'done'
    return (
      <li className={`cp-sum-row cp-step-${s.state}`} data-state={s.state} data-tool={s.tool}>
        <span className="cp-sum-mark"><Icon name={iconOf(s)} size={18} /></span>
        <span className="cp-sum-text">
          <span className="cp-sum-title">{done && s.did ? cap(s.did) : s.label}</span>
          {done && s.did && <span className="cp-sum-sub">{[s.label, s.view === undefined && s.note].filter(Boolean).join(' · ')}</span>}
        </span>
      </li>
    )
  }
  // Its first line is the row; the rest, if any, a press away.
  const [first, ...more] = (it.reasoning ?? '').trim().split('\n')
  const rest = more.join('\n').trim()
  return (
    <li className="cp-sum-row cp-sum-thought">
      <span className="cp-sum-mark"><span className="cp-sum-dot" /></span>
      <span className="cp-sum-text">
        {rest ? (
          <details>
            <summary className="cp-sum-title">{first || 'Thought'}</summary>
            <p className="cp-sum-sub cp-sum-whole">{rest}</p>
          </details>
        ) : <span className="cp-sum-title">{first || 'Thought'}</span>}
      </span>
    </li>
  )
}

/** shown are the timeline's items: thoughts and steps, not failed ones. */
export function shownOf(items: ChatItem[]): ChatItem[] {
  return items.filter((it) => (it.step ? it.step.state !== 'failed' : !!it.reasoning))
}

export function Summary({ items, live, onClose }: { items: ChatItem[]; live: boolean; onClose: () => void }) {
  const rows = shownOf(items)
  return (
    <Dialog open title="Summary" onClose={onClose}>
      <ol className="cp-sum" aria-live={live ? 'polite' : undefined}>
        {rows.map((it) => <Row key={it.id + (it.step ? '' : 'r')} it={it} />)}
        {/* While it works and no step runs: what it does now. */}
        {live && rows[rows.length - 1]?.step?.state !== 'running' && (
          <li className="cp-sum-row cp-sum-thought"><span className="cp-sum-mark"><span className="cp-sum-dot" /></span>
            <span className="cp-sum-text"><span className="cp-sum-title cp-sum-muted">Thinking…</span></span></li>
        )}
      </ol>
    </Dialog>
  )
}
