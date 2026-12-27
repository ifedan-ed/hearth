// Who asks to chat from another server (internal/talk far.go): over the
// chats, with Accept and Decline (found.tsx's chunk).
import { api, type Schemas } from '../../api/client'
import { navigate } from '../../lib/router'
import { Avatar, Button, toast, useAction } from '../../ui/ui'
import { refresh } from './store'
import './far.css'

type Person = Schemas['TalkAsking']

export default function Asking({ asking }: { asking: Person[] }) {
  return (
    <ul className="talk-asking" aria-label="Wants to chat">
      {asking.map((p) => <Row key={p.id} p={p} />)}
    </ul>
  )
}

function Row({ p }: { p: Person }) {
  const name = p.displayName || p.address
  const answer = useAction(async (how: 'accept' | 'decline') => {
    try {
      const r = await api<{ id: number } | undefined>('POST', `/talk/far/${p.id}/${how}`)
      await refresh()
      if (r) navigate(`/talk/r/${r.id}`)
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Not done')
    }
  })
  return (
    <li>
      <Avatar name={name} size={44} />
      <span className="talk-asking-text">
        <strong>{name}</strong>
        <span className="muted">{p.encrypted ? 'wants an Encrypted chat' : 'wants to chat'}</span>
        {p.displayName && <span className="muted">{p.address}</span>}
        <span className="talk-asking-do">
          <Button kind="primary" busy={answer.busy} onClick={() => void answer.run('accept')}>Accept</Button>
          <Button disabled={answer.busy} onClick={() => void answer.run('decline')}>Decline</Button>
        </span>
      </span>
    </li>
  )
}
