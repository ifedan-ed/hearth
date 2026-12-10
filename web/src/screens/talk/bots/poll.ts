// Polls in a Standard chat (/poll; internal/talkbots commands.go): the
// server posts the poll, and members vote with the number emoji on it as
// reactions, one vote each, counted from the reactions the room already
// holds (tally.ts, with the poll's drawing in its own chunk).

// POLL_EMOJI are the votes, option by option: the same list as the
// server's (talkbots.PollEmoji).
export const POLL_EMOJI = ['1️⃣', '2️⃣', '3️⃣', '4️⃣', '5️⃣', '6️⃣', '7️⃣', '8️⃣', '9️⃣', '🔟']

export type PollData = { question: string; options: string[] }

// pollOf reads a payload's poll, or nothing when it is not one.
export function pollOf(p: unknown): PollData | undefined {
  const x = p as { question?: unknown; options?: unknown } | undefined
  if (!x || typeof x.question !== 'string' || !Array.isArray(x.options)) return undefined
  const options = x.options.filter((o): o is string => typeof o === 'string').slice(0, POLL_EMOJI.length)
  return options.length >= 2 ? { question: x.question, options } : undefined
}

// isVote says whether a reaction is a poll's vote (kept out of the
// message's row of reactions, since the poll shows its counts).
export const isVote = (emoji: string) => POLL_EMOJI.includes(emoji)
