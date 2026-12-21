// A poll's question and options, each a button with its count and its
// share of the votes (bots/Message.tsx loads it with the first poll).
import { Icon } from '../../../ui/icons'
import { react } from '../Reactions'
import type { Msg, Reaction } from '../store'
import { POLL_EMOJI } from './poll'
import { tally, votesOff } from './tally'

// vote gives this person's vote to option i, taking back any other they
// hold; pressing their own vote again takes it back.
async function vote(room: number, m: Msg, reacts: Reaction[] | undefined, me: number, i: number) {
  for (const e of votesOff(m.poll!.options.length, reacts, me, i)) await react(room, m.seq, e)
  await react(room, m.seq, POLL_EMOJI[i])
}

// Poll is a poll's question and options, each a button with its count.
export default function PollView({ m, reacts, me, room }: { m: Msg; reacts?: Reaction[]; me: number; room: number }) {
  const poll = m.poll!
  const t = tally(poll.options.length, reacts, me)
  return (
    <div className="talk-poll" role="group" aria-label={poll.question}>
      <strong className="talk-poll-q"><Icon name="poll" size={16} />{poll.question}</strong>
      {poll.options.map((o, i) => {
        const share = t.total ? Math.round((t.counts[i] / t.total) * 100) : 0
        return (
          <button key={i} type="button" className="talk-poll-opt" aria-pressed={t.mine === i} disabled={!m.seq}
            aria-label={`${o}: ${t.counts[i]}`} onClick={() => void vote(room, m, reacts, me, i)}>
            <span className="talk-poll-fill" style={{ width: `${share}%` }} aria-hidden />
            <span className="talk-poll-e" aria-hidden>{POLL_EMOJI[i]}</span>
            <span className="talk-poll-o">{o}</span>
            <span className="talk-poll-n">{t.counts[i]}</span>
          </button>
        )
      })}
      <span className="talk-poll-total">{t.total === 1 ? '1 vote' : `${t.total} votes`}</span>
    </div>
  )
}
