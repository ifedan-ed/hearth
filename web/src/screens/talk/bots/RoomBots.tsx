// A Standard chat's bots, in its details (internal/talkbots rooms.go): a
// section that opens in place and loads nothing until opened. Everyone in
// the chat sees which bots are in it (an outgoing bot is sent what they
// write); its owner makes and deletes its webhooks, whose address is
// shown once, and adds or takes out the bots an admin let into any chat.
// Its own chunk, with the details.
import { useCallback, useEffect, useState } from 'react'
import { api, type Schemas } from '../../../api/client'
import { Copy } from '../../../ui/copy'
import { Button, ErrorText, Field, Loading, ask, useAction } from '../../../ui/ui'
import { Section } from '../media/Sections'
import type { Room } from '../store'
import './bots.css'

type Bots = Schemas['TalkBotsRoomBots']

// hookUrl is a webhook's address as an outside service calls it.
const hookUrl = (path: string) => `${location.origin}${path}`

function BotsList({ room }: { room: Room }) {
  const [bots, setBots] = useState<Bots | null>(null)
  const [failed, setFailed] = useState<unknown>(null)
  const [name, setName] = useState('')
  const [made, setMade] = useState('')
  const load = useCallback(async () => setBots(await api<Bots>('GET', `/talk/rooms/${room.id}/bots`)), [room.id])
  useEffect(() => {
    void load().catch(setFailed)
  }, [load])
  const make = useAction(async () => {
    const r = await api<Schemas['TalkBotsSecret']>('POST', `/talk/rooms/${room.id}/hooks`, { name: name.trim() })
    setMade(r.hook ?? '')
    setName('')
    await load()
  })
  const change = useAction(async (method: 'PUT' | 'DELETE', path: string, what?: string) => {
    if (what && !(await ask(`Delete ${what}?`, 'Delete'))) return
    await api(method, path)
    await load()
  })
  if (!bots) return failed ? <ErrorText error={failed} /> : <Loading />
  const hooks = bots.bots.filter((b) => b.kind === 'webhook')
  const outgoing = bots.bots.filter((b) => b.kind === 'outgoing')
  return (
    <div className="stack">
      {!bots.bots.length && <span className="muted">None</span>}
      {bots.bots.length > 0 && (
        <ul className="talk-bots" aria-label="Bots">
          {[...hooks, ...outgoing].map((b) => (
            <li key={b.id}>
              <span className="talk-bots-name">{b.name}</span>
              <span className="talk-bots-note">{b.kind === 'webhook' ? 'Webhook' : b.in ? 'Bot' : 'Not in this chat'}{!b.enabled && ' · Off'}</span>
              {bots.manage && b.kind === 'webhook' && (
                <Button onClick={() => void change.run('DELETE', `/talk/rooms/${room.id}/hooks/${b.id}`, b.name)}>Delete</Button>
              )}
              {bots.manage && b.kind === 'outgoing' && (b.in
                ? <Button onClick={() => void change.run('DELETE', `/talk/rooms/${room.id}/bots/${b.id}`)}>Remove</Button>
                : <Button icon="plus" onClick={() => void change.run('PUT', `/talk/rooms/${room.id}/bots/${b.id}`)}>Add</Button>)}
            </li>
          ))}
        </ul>
      )}
      <ErrorText error={change.error} />
      {bots.manage && (
        <form className="field-row" onSubmit={(e) => (e.preventDefault(), void make.run())}>
          <Field label="New webhook" value={name} maxLength={100} onChange={(e) => setName(e.target.value)} />
          <Button type="submit" busy={make.busy} disabled={!name.trim()}>Make</Button>
        </form>
      )}
      <ErrorText error={make.error} />
      {made && <Copy value={hookUrl(made)} label="Webhook address" />}
    </div>
  )
}

export default function RoomBots({ room }: { room: Room }) {
  return <Section title="Bots">{() => <BotsList room={room} />}</Section>
}
