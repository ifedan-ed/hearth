// Rename many: the dialog behind Files' selection bar Rename when more
// than one file or folder is selected. The new names come from a pattern
// ({name}, {n}) or a find and replace (renameMany.ts), are shown beside
// the old ones, and nothing is renamed while any of them has a problem.
// Each rename is an ordinary move of one item, in an order that never
// collides with a name still held by another selected item; the list
// says which failed and why. Loaded only when opened.
import { useMemo, useState } from 'react'
import { Button, Dialog, ErrorText } from '../../ui/ui'
import { ApiError } from '../../api/client'
import { filesApi, type Item } from './fapi'
import { join } from './paths'
import { initialRule, order, plan, type Rule } from './renameMany'
import './image/editor.css'
import '../../ui/shared.css'

// How many new names the preview lists before "and n more".
const SHOWN = 50

export function RenameMany({ items, dir, names, onDone, onClose }: { items: Item[]; dir: string; names: string[]; onDone: () => void; onClose: () => void }) {
  const [rule, setRule] = useState<Rule>(initialRule)
  const set = (p: Partial<Rule>) => setRule((r) => ({ ...r, ...p }))
  const chosen = useMemo(() => new Set(items.map((i) => i.name.toLowerCase())), [items])
  const others = useMemo(() => names.filter((n) => !chosen.has(n.toLowerCase())), [names, chosen])
  const steps = useMemo(() => plan(items, rule, others), [items, rule, others])
  const problems = steps.filter((s) => s.problem).length
  const changes = steps.filter((s) => s.from !== s.to).length
  const [progress, setProgress] = useState<{ done: number; failed: Map<string, string>; finished: boolean } | null>(null)
  const [error, setError] = useState<unknown>(null)

  const run = async () => {
    const failed = new Map<string, string>()
    const moves = order(plan(items, rule, others))
    setProgress({ done: 0, failed, finished: false })
    let done = 0
    for (const m of moves) {
      try {
        await filesApi.move(join(dir, m.from), join(dir, m.to))
      } catch (e) {
        failed.set(m.step.item.name, e instanceof ApiError ? e.message : 'Could not be renamed')
      }
      done++
      setProgress({ done, failed, finished: false })
    }
    setProgress({ done, failed, finished: true })
    onDone()
  }

  return (
    <Dialog open wide title={`Rename ${items.length} items`} onClose={onClose}>
      {!progress ? (
        <form className="stack batch" onSubmit={(e) => { e.preventDefault(); run().catch(setError) }}>
          <div className="segmented" role="tablist" aria-label="Rename by">
            {([['pattern', 'Pattern'], ['replace', 'Find and replace']] as const).map(([v, l]) => (
              <button key={v} type="button" role="tab" aria-selected={rule.mode === v} onClick={() => set({ mode: v })}>{l}</button>
            ))}
          </div>
          {rule.mode === 'pattern' ? (
            <>
              <label className="batch-field"><span>New name <span className="muted">({'{name}'}, {'{n}'})</span></span>
                <input className="ed-input" value={rule.pattern} maxLength={240} onChange={(e) => set({ pattern: e.target.value })} /></label>
              <div className="batch-row">
                <label className="batch-field"><span>Start</span><input className="ed-input" type="number" inputMode="numeric" min={0} value={rule.start} onChange={(e) => set({ start: Number(e.target.value) || 0 })} /></label>
                <label className="batch-field"><span>Digits</span><input className="ed-input" type="number" inputMode="numeric" min={1} max={9} value={rule.digits} onChange={(e) => set({ digits: Number(e.target.value) || 1 })} /></label>
              </div>
            </>
          ) : (
            <>
              <div className="batch-row">
                <label className="batch-field"><span>Find</span><input className="ed-input" value={rule.find} onChange={(e) => set({ find: e.target.value })} /></label>
                <label className="batch-field"><span>Replace with</span><input className="ed-input" value={rule.replace} onChange={(e) => set({ replace: e.target.value })} /></label>
              </div>
              <label className="ed-check"><input type="checkbox" checked={rule.matchCase} onChange={(e) => set({ matchCase: e.target.checked })} />Match case</label>
            </>
          )}
          <ul className="batch-items" aria-label="New names">
            {steps.slice(0, SHOWN).map((s) => (
              <li key={s.item.id} className={s.problem ? 'failed' : ''}>
                <span className="batch-name">{s.from}</span>
                <span className="batch-state rename-to">{s.problem ?? s.to}</span>
              </li>
            ))}
            {steps.length > SHOWN && <li className="muted">{steps.length - SHOWN} more</li>}
          </ul>
          <ErrorText error={error} />
          <div className="actions">
            <Button kind="ghost" type="button" onClick={onClose}>Cancel</Button>
            <Button kind="primary" type="submit" disabled={problems > 0 || changes === 0}>Rename</Button>
          </div>
        </form>
      ) : (
        <div className="stack batch">
          <progress max={Math.max(changes, 1)} value={Math.min(progress.done, changes)} aria-label="Progress" />
          <p className="muted" data-testid="rename-count">{progress.finished ? `${changes - progress.failed.size} renamed` : `${Math.min(progress.done, changes)} of ${changes}`}{progress.failed.size ? ` · ${progress.failed.size} failed` : ''}</p>
          {progress.failed.size > 0 && (
            <ul className="batch-items">
              {[...progress.failed].map(([name, why]) => <li key={name} className="failed"><span className="batch-name">{name}</span><span className="batch-state">{why}</span></li>)}
            </ul>
          )}
          <div className="actions"><Button kind="primary" disabled={!progress.finished} onClick={onClose}>Close</Button></div>
        </div>
      )}
    </Dialog>
  )
}
