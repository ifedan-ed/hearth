// A poll's votes, counted from the reactions on it (bots/poll.ts): one
// vote each, moved by taking the other votes back first.
import type { Reaction } from '../store'
import { POLL_EMOJI } from './poll'

// Tally is a poll's votes: per option, and the option of this person.
export type Tally = { counts: number[]; total: number; mine: number }

// tally counts each person once, at the first option they hold (a person
// who managed two at once, from two devices, still counts once).
export function tally(n: number, reacts: Reaction[] | undefined, me: number): Tally {
  const counts = new Array<number>(n).fill(0)
  const seen = new Set<number>()
  let mine = -1
  for (let i = 0; i < n; i++) {
    const users = reacts?.find((r) => r.emoji === POLL_EMOJI[i])?.users ?? []
    for (const u of users) {
      if (seen.has(u)) continue
      seen.add(u)
      counts[i]++
      if (u === me) mine = i
    }
  }
  return { counts, total: seen.size, mine }
}

// votesOff are the vote emoji to take back before voting for option i:
// every other option this person holds.
export function votesOff(n: number, reacts: Reaction[] | undefined, me: number, i: number): string[] {
  const out: string[] = []
  for (let j = 0; j < n; j++) {
    if (j !== i && reacts?.find((r) => r.emoji === POLL_EMOJI[j])?.users.includes(me)) out.push(POLL_EMOJI[j])
  }
  return out
}
