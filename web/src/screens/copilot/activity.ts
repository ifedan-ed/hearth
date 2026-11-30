// An answer's activity: the thoughts and tool steps the model went
// through before (and between) its words, which filled the screen
// (Maintainer, 2026-11-29). Pure, so the tests drive it (activity.test.ts);
// Thread.tsx draws it.
//
// A turn's items become blocks in their order: each run of plain steps
// and thoughts is one activity block, folded to one quiet line; the
// answer's words, a proposed action and a step with a view of its own (a
// figure, a presentation: a result, not activity) stand on their own and
// end the run.
import type { ChatItem, ToolStep } from './capi'
import { views } from './views'

/** Block is what a turn draws: an item, or a run of activity. */
export type Block = { kind: 'item'; it: ChatItem } | { kind: 'activity'; items: ChatItem[] }

// result: a step drawn with a view of its own once done, which stays in
// sight (a figure being drawn is activity until it has its picture).
const result = (s: ToolStep) => s.state === 'done' && s.view !== undefined && views.steps.has(s.tool)

/**
 * blocksOf groups a turn's items. An answer's thoughts join the run
 * before its words; its words (or the answer being written, which has
 * none yet) end it.
 */
export function blocksOf(items: ChatItem[]): Block[] {
  const out: Block[] = []
  let run: ChatItem[] | null = null
  const into = (it: ChatItem) => {
    if (!run) out.push({ kind: 'activity', items: (run = []) })
    run.push(it)
  }
  for (const it of items) {
    if (it.kind === 'step' && it.step && !result(it.step)) {
      into(it)
      continue
    }
    if (it.kind === 'answer' && it.reasoning) into(it)
    if (it.kind === 'answer' && !it.text) continue
    run = null
    out.push({ kind: 'item', it })
  }
  return out
}

/** hasActivity says whether a turn has any (the answer menu's Show steps). */
export const hasActivity = (items: ChatItem[]) => blocksOf(items).some((b) => b.kind === 'activity')

/**
 * lineOf is an activity's one line: what its steps did, each tool once
 * and counted ("Searched PubMed, read 4 papers"), from the phrases the
 * server gives each step (ToolStep.did, dids), then how long it took
 * when known (ToolStep.at: when the last step ended). Failed steps are
 * left out, unless the whole answer failed; steps the server gives no
 * phrase (loading more tools) too. With nothing else to say, "Thought"
 * for a model's thinking, or the count of steps.
 */
export function lineOf(items: ChatItem[], failed: boolean, timed: boolean): string {
  const tools = new Map<string, { s: ToolStep; n: number }>()
  let steps = 0, broke = 0, at = 0
  for (const it of items) {
    const s = it.step
    if (!s) continue
    steps++
    at = Math.max(at, s.at ?? 0)
    if (s.state === 'failed') {
      broke++
      continue
    }
    if (!s.did) continue
    const t = tools.get(s.tool)
    if (t) t.n++
    else tools.set(s.tool, { s, n: 1 })
  }
  const did = [...tools.values()].map(({ s, n }) => (n > 1 && s.dids ? s.dids.replace('#', String(n)) : s.did!))
  if (failed && broke) did.push(`${broke} failed`)
  let line = did.join(', ')
  if (!line) line = items.some((it) => it.reasoning) && steps === 0 ? 'Thought' : `${steps} ${steps === 1 ? 'step' : 'steps'}`
  line = line[0].toUpperCase() + line.slice(1)
  return timed && at >= 1000 ? `${line} · ${Math.round(at / 1000)} s` : line
}

/**
 * nowOf is the one live line while an activity is the tail of an answer
 * being written: the step running (or the last one), or "Thinking"
 * while the model thinks.
 */
export function nowOf(items: ChatItem[]): string {
  const last = items[items.length - 1]
  if (last?.kind === 'answer') return 'Thinking'
  return (items.findLast((it) => it.step?.state === 'running') ?? last)?.step?.label ?? 'Thinking'
}
