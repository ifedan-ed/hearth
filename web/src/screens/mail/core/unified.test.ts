import { describe, expect, it } from 'vitest'
import { mergeParts } from './unified'

const items = (acct: string, ats: number[]) => ats.map((at, i) => ({ ref: `${acct}:${i}`, at }))

describe('unified inbox', () => {
  it('merges complete accounts newest first', () => {
    const m = mergeParts([
      { account: 'a', items: items('a', [90, 50, 10]), hasMore: false },
      { account: 'b', items: items('b', [80, 20]), hasMore: false },
    ])
    expect(m.refs).toEqual(['a:0', 'b:0', 'a:1', 'b:1', 'a:2'])
    expect(m.loadNext).toEqual([])
  })
  it('stops where an account with more could still hide newer mail', () => {
    // b has more beyond 60: a's mail at 50 and 10 must wait, because b's
    // next page may hold mail from 59 down.
    const m = mergeParts([
      { account: 'a', items: items('a', [90, 50, 10]), hasMore: false },
      { account: 'b', items: items('b', [80, 60]), hasMore: true },
    ])
    expect(m.refs).toEqual(['a:0', 'b:0', 'b:1'])
    expect(m.loadNext).toEqual(['b'])
  })
  it('pages the account that holds the list back, not the others', () => {
    const m = mergeParts([
      { account: 'a', items: items('a', [90, 70]), hasMore: true },
      { account: 'b', items: items('b', [80, 30]), hasMore: true },
    ])
    expect(m.refs).toEqual(['a:0', 'b:0', 'a:1'])
    expect(m.loadNext).toEqual(['a'])
  })
  it('an account not loaded yet holds everything back', () => {
    const m = mergeParts([
      { account: 'a', items: items('a', [90]), hasMore: false },
      { account: 'b', items: [], hasMore: true },
    ])
    expect(m.refs).toEqual([])
    expect(m.loadNext).toEqual(['b'])
  })
})
