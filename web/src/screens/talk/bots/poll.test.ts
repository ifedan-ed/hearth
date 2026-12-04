import { describe, expect, it } from 'vitest'
import { POLL_EMOJI, pollOf } from './poll'
import { tally, votesOff } from './tally'

describe('polls', () => {
  it('reads a poll from a payload', () => {
    expect(pollOf({ question: 'Lunch?', options: ['Pizza', 'Sushi', 3] })).toEqual({ question: 'Lunch?', options: ['Pizza', 'Sushi'] })
    expect(pollOf({ question: 'Lunch?', options: ['Pizza'] })).toBeUndefined()
    expect(pollOf(undefined)).toBeUndefined()
  })

  it('counts each person once', () => {
    const reacts = [{ emoji: POLL_EMOJI[0], users: [1, 2] }, { emoji: POLL_EMOJI[1], users: [2, 3] }, { emoji: '👍', users: [4] }]
    expect(tally(3, reacts, 3)).toEqual({ counts: [2, 1, 0], total: 3, mine: 1 })
    expect(tally(2, undefined, 1)).toEqual({ counts: [0, 0], total: 0, mine: -1 })
  })

  it('takes back the other votes before a new one', () => {
    const reacts = [{ emoji: POLL_EMOJI[0], users: [1] }, { emoji: POLL_EMOJI[2], users: [1, 2] }]
    expect(votesOff(3, reacts, 1, 1)).toEqual([POLL_EMOJI[0], POLL_EMOJI[2]])
    expect(votesOff(3, reacts, 1, 0)).toEqual([POLL_EMOJI[2]])
  })
})
