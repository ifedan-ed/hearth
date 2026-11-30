import { describe, expect, it } from 'vitest'
import { observable, ObservableMap, raw, subscribe } from './reactive'

const tick = () => new Promise((r) => setTimeout(r, 0))

describe('the mail store', () => {
  it('reports writes at any depth, once per burst', async () => {
    const s = observable({ a: { b: [1, 2] }, n: 0 })
    let calls = 0
    const stop = subscribe(() => calls++)
    s.a.b.push(3)
    s.n = 5
    delete (s as { n?: number }).n
    await tick()
    stop()
    expect(calls).toBe(1)
    expect(raw(s.a.b)).toEqual([1, 2, 3])
  })
  it('stays quiet when nothing changed', async () => {
    const s = observable({ n: 1 })
    let calls = 0
    const stop = subscribe(() => calls++)
    s.n = 1
    await tick()
    stop()
    expect(calls).toBe(0)
  })
  it('unwraps for cloning', () => {
    const s = observable({ list: [{ x: 1 }] })
    expect(structuredClone(raw(s.list[0]))).toEqual({ x: 1 })
  })
  it('maps report their writes', async () => {
    const m = new ObservableMap<string, number>()
    let calls = 0
    const stop = subscribe(() => calls++)
    m.set('a', 1)
    m.delete('a')
    m.delete('missing')
    await tick()
    stop()
    expect(calls).toBe(1)
  })
})
