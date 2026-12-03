import { describe, expect, it } from 'vitest'
import type { Chat, ChatItem, ChatTurn, RunInfo, TurnEvent } from './capi'
import { answersOf, applyLive, fromChat, settle, startLive, turnsOf, versionsOf, waiting, withOlder, withSource } from './thread'

const run = (id: number, prompt: number, model = 'standin'): RunInfo => ({ id, prompt, model, state: 'done', steps: 1, tokensIn: 1, tokensOut: 1, createdAt: '' })
const meta = (message: number, r: number, extra: Partial<ChatTurn> = {}): ChatTurn => ({ message, run: r, runs: [run(r, message)], versions: [message], attachments: [], ...extra })
const user = (id: number, text: string): ChatItem => ({ kind: 'user', id: String(id), text })
const answer = (id: number, text: string, r: number): ChatItem => ({ kind: 'answer', id: String(id), text, run: r })

// chat builds a window: turns of (question id, run id), each "qN" / "aN".
function chat(pairs: [number, number][], more = false, extra: Partial<Chat> = {}): Chat {
  const items: ChatItem[] = []
  for (const [q, r] of pairs) items.push(user(q, `q${q}`), answer(q + 1000, `a${q}`, r))
  return { id: 7, title: 'T', pinned: false, archived: false, createdAt: 'x', updatedAt: 'x', items, turns: pairs.map(([q, r]) => meta(q, r)), sources: [], more, busy: false, ...extra }
}

describe('a chat as turns', () => {
  it('groups items under their question, with its choices', () => {
    const t = fromChat(chat([[1, 10], [2, 20]]))
    expect(t.turns.map((x) => x.key)).toEqual([1, 2])
    expect(t.turns[1].items.map((i) => i.text)).toEqual(['a2'])
    expect(t.info?.id).toBe(7)
    // Steps and actions stay in the run's order, under its question.
    const steps = turnsOf([user(1, 'q'), { kind: 'step', id: 's', step: { id: 's', tool: 'x', label: 'x', state: 'done' } }, answer(5, 'a', 10)], [meta(1, 10)])
    expect(steps[0].items.map((i) => i.kind)).toEqual(['step', 'answer'])
  })

  it('puts older windows above without doubling turns', () => {
    const t = fromChat(chat([[5, 50], [6, 60]], true))
    const older = withOlder(t, chat([[3, 30], [4, 40], [5, 50]], false))
    expect(older.turns.map((x) => x.key)).toEqual([3, 4, 5, 6])
    expect(older.more).toBe(false)
    // The turns already drawn keep their objects (they are not drawn again).
    expect(older.turns[2]).toBe(t.turns[0])
  })

  it('settles a turn: the server copy replaces from the cut, the rest is kept as it was', () => {
    const t = fromChat(chat([[1, 10], [2, 20], [3, 30]]))
    // An edit of turn 2 (index 1): turn 3 goes, the new version comes.
    const after = settle(t, 1, chat([[9, 90]], true))
    expect(after.turns.map((x) => x.key)).toEqual([1, 9])
    expect(after.turns[0]).toBe(t.turns[0])
    // A regenerated last answer: the same question, its new run.
    const again = settle(t, 2, { ...chat([[3, 31]]), turns: [meta(3, 31, { runs: [run(30, 3), run(31, 3)] })] })
    expect(again.turns.map((x) => x.key)).toEqual([1, 2, 3])
    expect(answersOf(again.turns[2])).toEqual({ at: 2, of: 2, prev: 30, next: undefined })
  })
})

describe('the turn being written', () => {
  const stream = (events: TurnEvent[], from = startLive(0, 'Hello')) => events.reduce(applyLive, from)

  it('builds the answer, its steps and its end', () => {
    const l = stream([
      { type: 'run', run: run(10, 4) },
      { type: 'reasoning', text: 'Look ' },
      { type: 'reasoning', text: 'first.' },
      { type: 'step', step: { id: 'c1', tool: 'search_files', label: 'Searching', state: 'running' } },
      { type: 'step', step: { id: 'c1', tool: 'search_files', label: 'Searching', state: 'done', note: '2 found' } },
      { type: 'text', text: 'Found ' },
      { type: 'text', text: 'it [1].' },
      { type: 'done', firstMs: 420 },
    ])
    expect(l.turn.question.id).toBe('4')
    expect(l.turn.meta?.run).toBe(10)
    expect(l.turn.items.map((i) => i.kind)).toEqual(['answer', 'step', 'answer'])
    expect(l.turn.items[0].reasoning).toBe('Look first.')
    expect(l.turn.items[1].step?.note).toBe('2 found')
    expect(l.turn.items[2].text).toBe('Found it [1].')
    expect(l.turn.items[2].model).toBe('standin')
    expect(l.done && l.firstMs === 420).toBe(true)
  })

  it('keeps words written before a tool call out of the answer', () => {
    // Maintainer, 2026-12-02: no workings in the chat. Words a round wrote
    // before its tool call join its reasoning (the Summary's), so only
    // the last round's words are the answer.
    const l = stream([
      { type: 'run', run: run(10, 4) },
      { type: 'reasoning', text: 'Columns first.' },
      { type: 'text', text: "I'll read the file first." },
      { type: 'step', step: { id: 'c1', tool: 'read_file', label: 'Reading sales.csv', state: 'running' } },
      { type: 'step', step: { id: 'c1', tool: 'read_file', label: 'Reading sales.csv', state: 'done' } },
      { type: 'text', text: 'Here is the chart.' },
      { type: 'done' },
    ])
    expect(l.turn.items.map((i) => i.kind)).toEqual(['answer', 'step', 'answer'])
    expect(l.turn.items[0].text).toBe('')
    expect(l.turn.items[0].reasoning).toBe("Columns first.\n\nI'll read the file first.")
    expect(l.turn.items[2].text).toBe('Here is the chart.')
  })

  it('keeps an answered-again question and its other answers', () => {
    const t = fromChat(chat([[3, 30]]))
    const live = startLive(0, '', t.turns[0].question)
    live.turn = { ...live.turn, key: 3, meta: t.turns[0].meta }
    const l = applyLive(live, { type: 'run', run: run(31, 3, 'standin-large') })
    expect(l.turn.question.id).toBe('3')
    expect(l.turn.meta?.runs.map((r) => r.id)).toEqual([30, 31])
  })

  it('shows an action and its outcome in place, and an error', () => {
    const a = { id: 3, tool: 'create_task', summary: 'Add', fields: [], state: 'pending' as const }
    let l = stream([{ type: 'action', action: a }, { type: 'done', waiting: true }])
    expect(waiting(l.turn)).toBe(true)
    l = stream([{ type: 'action', action: { ...a, state: 'done' } }], l)
    expect(l.turn.items.length).toBe(1)
    expect(waiting(l.turn)).toBe(false)
    expect(stream([{ type: 'error', error: 'The model failed' }])).toMatchObject({ done: true, error: 'The model failed' })
  })

  it('never changes the turn it started from', () => {
    const from = startLive(0, 'Hi')
    const items = from.turn.items
    stream([{ type: 'text', text: 'x' }], from)
    expect(from.turn.items).toBe(items)
    expect(items.length).toBe(0)
  })
})

describe('versions and answers', () => {
  it('says where a turn is among its siblings', () => {
    const [t] = turnsOf([user(5, 'q')], [meta(5, 50, { versions: [2, 5, 8], runs: [run(40, 5), run(50, 5)] })])
    expect(versionsOf(t)).toEqual({ at: 2, of: 3, prev: 2, next: 8 })
    expect(answersOf(t)).toEqual({ at: 2, of: 2, prev: 40, next: undefined })
    const [one] = turnsOf([user(1, 'q')], [meta(1, 10)])
    expect(versionsOf(one)).toBeNull()
    expect(answersOf(one)).toBeNull()
  })
  it('keeps sources in order, one per number', () => {
    const s = withSource([{ n: 2, kind: 'file', title: 'b', link: '/b' }], { n: 1, kind: 'file', title: 'a', link: '/a' })
    expect(withSource(s, { n: 2, kind: 'file', title: 'B', link: '/b' }).map((x) => x.title)).toEqual(['a', 'B'])
  })
})
