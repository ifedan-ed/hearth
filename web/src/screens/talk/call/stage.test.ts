// Who is large in a call's speaker view (stage.ts).
import { describe, expect, it } from 'vitest'

import { arrange, mainOf } from './stage'

const tile = (name: string, o: { local?: boolean; speaking?: boolean; spoke?: number; screen?: boolean } = {}) =>
  ({ name, screen: !!o.screen, p: { isLocal: !!o.local, isSpeaking: !!o.speaking, lastSpokeAt: o.spoke ? new Date(o.spoke) : undefined } })

describe('the large tile of a call', () => {
  it('is the first other person before anyone spoke, and oneself when alone', () => {
    expect(mainOf([tile('ada'), tile('ben'), tile('me', { local: true })])?.name).toBe('ada')
    expect(mainOf([tile('me', { local: true })])?.name).toBe('me')
    expect(mainOf([])).toBeUndefined()
  })

  it('is the one speaking, and stays theirs while they pause', () => {
    const speaking = [tile('ada'), tile('ben', { speaking: true, spoke: 2000 }), tile('cara', { spoke: 1000 }), tile('me', { local: true })]
    expect(mainOf(speaking)?.name).toBe('ben')
    // Ben pauses: nobody is speaking, and he spoke last.
    const paused = [tile('ada'), tile('ben', { spoke: 2000 }), tile('cara', { spoke: 1000 }), tile('me', { local: true })]
    expect(mainOf(paused)?.name).toBe('ben')
    // One's own voice never takes the large tile.
    expect(mainOf([tile('ada', { spoke: 500 }), tile('me', { local: true, speaking: true, spoke: 9000 })])?.name).toBe('ada')
  })

  it('is a shared screen before any speaker', () => {
    expect(mainOf([tile('ada', { speaking: true, spoke: 3000 }), tile('ben'), tile('ben', { screen: true }), tile('me', { local: true })])?.screen).toBe(true)
  })
})

describe('the pages of a large grid', () => {
  const keyed = (name: string, o: Parameters<typeof tile>[1] = {}) => ({ ...tile(name, o), key: name })
  const keys = (ts: { key: string }[]) => ts.map((t) => t.key)

  it('keeps everyone where they were, oneself and screens first, newcomers last', () => {
    const tiles = [keyed('ada'), keyed('ben'), keyed('me', { local: true }), keyed('cara')]
    expect(keys(arrange([], tiles, 2))).toEqual(['me', 'ada', 'ben', 'cara'])
    expect(keys(arrange(['me', 'ben', 'ada'], [...tiles, keyed('ada-screen', { screen: true })], 2))).toEqual(['ada-screen', 'me', 'ben', 'ada', 'cara'])
  })

  it('brings the one speaking onto the first page in the place of who spoke longest ago', () => {
    const tiles = [keyed('me', { local: true }), keyed('ada', { spoke: 50 }), keyed('ben', { spoke: 10 }), keyed('cara'), keyed('dan', { speaking: true, spoke: 99 })]
    // Page one is me, ada, ben; dan speaks from page two and takes ben's
    // place (ben spoke longest ago); ben goes to dan's.
    expect(keys(arrange(['me', 'ada', 'ben', 'cara', 'dan'], tiles, 3))).toEqual(['me', 'ada', 'dan', 'cara', 'ben'])
    // Already on the first page: nothing moves.
    expect(keys(arrange(['me', 'dan', 'ada', 'ben', 'cara'], tiles, 3))).toEqual(['me', 'dan', 'ada', 'ben', 'cara'])
  })

  it('keeps the last to speak on the first page after they stop', () => {
    const tiles = [keyed('me', { local: true }), keyed('ada', { spoke: 5 }), keyed('ben', { spoke: 7 }), keyed('cara', { spoke: 9 })]
    expect(keys(arrange(['me', 'ada', 'ben', 'cara'], tiles, 2))).toEqual(['me', 'cara', 'ben', 'ada'])
  })
})
