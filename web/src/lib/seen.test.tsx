// What is remembered of a screen, and when it is drawn (seen.ts, data.ts).
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useData } from './data'
import { forget, see, seen, useSeen } from './seen'

let roots: Root[] = []
beforeEach(() => vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true))
afterEach(async () => { for (const r of roots) await act(async () => r.unmount()); roots = [] })

// renderHook draws a component that is only the hook.
async function renderHook<T, P extends object>(hook: (p: P) => T, props = {} as P) {
  const result = { current: undefined as T }
  function Of(p: P) { result.current = hook(p); return null }
  const root = createRoot(document.createElement('div'))
  roots.push(root)
  const rerender = (p: P) => act(async () => root.render(<Of {...p} />))
  await rerender(props)
  return { result, rerender, unmount: () => act(async () => root.render(null)) }
}

// later is an answer given when the test says so.
function later<T>() {
  let give = (_: T) => {}, refuse = (_: unknown) => {}
  const p = new Promise<T>((yes, no) => { give = yes; refuse = no })
  return { p, give, refuse }
}

describe('memory', () => {
  it('is bounded, the longest unused going first', () => {
    for (let i = 0; i < 80; i++) see('m' + i, i)
    expect(seen('m0')).toBe(0)
    see('m80', 80)
    expect(seen('m0')).toBe(0)
    expect(seen('m1')).toBeUndefined()
  })
  it('forgets a part of Hearth', () => {
    see('forms:all', 1)
    see('tasks', 2)
    forget('forms:')
    expect([seen('forms:all'), seen('tasks')]).toEqual([undefined, 2])
  })
  it('forgets null', () => {
    see('x', [1])
    see('x', null)
    expect(seen('x')).toBeUndefined()
  })
})

describe('useSeen', () => {
  it('never draws one key as another, and says what to remember', async () => {
    const { result, rerender } = await renderHook(({ k }) => useSeen<number[] | null>(k, null, (v) => v?.filter((n) => n > 0)), { k: 'a' })
    act(() => result.current[1]([1, -1]))
    expect(result.current[0]).toEqual([1, -1])
    await rerender({ k: 'b' })
    expect(result.current[0]).toBeNull()
    act(() => result.current[1]((now) => [...(now ?? []), 2]))
    await rerender({ k: 'a' })
    expect(result.current[0]).toEqual([1])
    await rerender({ k: 'b' })
    expect(result.current[0]).toEqual([2])
  })
  it('keeps an answer that came late with its own key', async () => {
    const { result, rerender } = await renderHook(({ k }) => useSeen<string | null>(k, null), { k: 'one' })
    const set = result.current[1]
    await rerender({ k: 'two' })
    act(() => result.current[1]('of two'))
    act(() => set('of one'))
    expect(result.current[0]).toBe('of two')
    expect(seen('one')).toBe('of one')
  })
})

describe('useData with a key', () => {
  it('draws what was seen at once, and the answer after', async () => {
    const first = await renderHook(() => useData(() => Promise.resolve('old'), [], 'd'))
    expect(first.result.current.data).toBe('old')
    await first.unmount()
    const answer = later<string>()
    const again = await renderHook(() => useData(() => answer.p, [], 'd'))
    expect(again.result.current.data).toBe('old')
    await act(async () => answer.give('new'))
    expect(again.result.current.data).toBe('new')
  })
  it('reloads what is shown now, also from an action begun before', async () => {
    const answers: Record<string, ReturnType<typeof later<string>>> = { all: later(), ann: later() }
    const { result, rerender } = await renderHook(({ q }) => useData(() => answers[q].p, [q], `users:${q}`), { q: 'all' })
    await act(async () => answers.all.give('everyone'))
    const before = result.current.reload
    await rerender({ q: 'ann' })
    act(() => void before())
    await act(async () => answers.ann.give('Ann'))
    expect(result.current.data).toBe('Ann')
  })
  it('draws nothing again of what was refused', async () => {
    see('gone', 'old')
    const { result, unmount } = await renderHook(() => useData(() => Promise.reject(Object.assign(new Error('no'), { status: 404 })), [], 'gone'))
    expect(result.current.error).toBeTruthy()
    await unmount()
    expect(seen('gone')).toBeUndefined()
    // The server away says nothing about the thing.
    see('away', 'old')
    const away = await renderHook(() => useData(() => Promise.reject(new TypeError('network')), [], 'away'))
    expect(away.result.current.error).toBeTruthy()
    expect(seen('away')).toBe('old')
  })
  it('without a key keeps what is on screen while other deps load, and remembers nothing', async () => {
    const answers: Record<string, ReturnType<typeof later<string>>> = { a: later(), b: later() }
    const { result, rerender } = await renderHook(({ q }) => useData(() => answers[q].p, [q]), { q: 'a' })
    await act(async () => answers.a.give('A'))
    await rerender({ q: 'b' })
    expect(result.current.data).toBe('A')
    await act(async () => answers.b.give('B'))
    expect(result.current.data).toBe('B')
  })
})
