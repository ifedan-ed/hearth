// What a message the server wrote shows in a Standard chat
// (docs/talk-format.md, "Standard rooms"): its writer's name from the
// payload (a webhook's, an outgoing bot's, a command's) with a small bot
// mark, and a poll.
import { lazy, Suspense } from 'react'
import { Icon } from '../../../ui/icons'
import type { Msg, Reaction } from '../store'
import './bots.css'

// A poll's options and counts: their own chunk, fetched with the first
// poll a chat shows; until then its question stands in its place.
const PollView = lazy(() => import('./PollView'))

// BotName is the line above a message the server wrote in a Standard
// chat: name is the one Talk.tsx gives it (its botName). Over a Copilot's
// answer a device sent (an Encrypted chat) name is who asked for it.
export function BotName({ m, name }: { m: Msg; name?: string }) {
  const copilot = m.bot === 'copilot'
  return (
    <div className="talk-msg-name">
      <Icon name={copilot ? 'sparkles' : 'bot'} size={14} />{m.sender ? 'Copilot' : name || m.botName || 'Bot'}
      {!copilot ? <span className="talk-bot-mark">Bot</span> : !!m.sender && <span className="talk-asked">{`asked by ${name}`}</span>}
    </div>
  )
}

// Poll is a poll message's body.
export function Poll({ m, reacts, me, room }: { m: Msg; reacts?: Reaction[]; me: number; room: number }) {
  return (
    <Suspense fallback={<div className="talk-poll"><strong className="talk-poll-q"><Icon name="poll" size={16} />{m.poll!.question}</strong></div>}>
      <PollView m={m} reacts={reacts} me={me} room={room} />
    </Suspense>
  )
}
