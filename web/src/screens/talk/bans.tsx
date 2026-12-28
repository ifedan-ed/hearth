// A group's owner taking somebody out, with or without a ban, and the
// people banned from it (Chat details; internal/talk bans.go). Its own
// chunk, for owners.
import { useCallback, useEffect, useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { Pager } from '../../ui/pager'
import { Avatar, Button, Dialog, Empty, ErrorText, Loading, Switch, useAction } from '../../ui/ui'
import { Section } from './media/Sections'
import { refresh, type Room } from './store'

type Banned = Schemas['TalkBannedPage']

/** TakeOut asks before somebody is removed, and whether they are banned too. */
export function TakeOut({ room, who, onClose }: { room: Room; who: { user: number; name: string }; onClose: () => void }) {
  const [ban, setBan] = useState(false)
  const act = useAction(async () => {
    await api(ban ? 'PUT' : 'DELETE', `/talk/rooms/${room.id}/${ban ? 'bans' : 'members'}/${who.user}`)
    await refresh()
    onClose()
  })
  return (
    <Dialog open title={`Remove ${who.name}`} onClose={onClose}>
      <form className="stack" onSubmit={(e) => (e.preventDefault(), void act.run())}>
        <div className="talk-details-row">
          <strong>Ban from this conversation</strong>
          <Switch checked={ban} label="Ban from this conversation" onChange={setBan} />
        </div>
        <ErrorText error={act.error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="danger" type="submit" busy={act.busy}>Remove</Button>
        </div>
      </form>
    </Dialog>
  )
}

function BannedList({ room }: { room: number }) {
  const [page, setPage] = useState(1)
  const [d, setD] = useState<Banned | null>(null)
  const load = useCallback(async () => setD(await api<Banned>('GET', `/talk/rooms/${room}/bans?page=${page}`)), [room, page])
  const first = useAction(load)
  const unban = useAction(async (user: number) => {
    await api('DELETE', `/talk/rooms/${room}/bans/${user}`)
    await load()
  })
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => void first.run(), [load])
  if (first.error) return <ErrorText error={first.error} />
  if (!d) return <Loading />
  return (
    <>
      {d.people.length === 0 && page === 1 && <Empty icon="users" text="Nobody is banned" />}
      <ul className="talk-members" aria-label="Banned">
        {d.people.map((p) => (
          <li key={p.user}>
            <Avatar name={p.displayName || p.username} size={32} />
            <span className="talk-member-name">{p.displayName || p.username}</span>
            <Button disabled={unban.busy} aria-label={`Unban ${p.displayName || p.username}`} onClick={() => void unban.run(p.user)}>Unban</Button>
          </li>
        ))}
      </ul>
      <ErrorText error={unban.error} />
      <Pager page={page} shown={d.people.length} total={d.people.length ? d.total : undefined} onPage={setPage} />
    </>
  )
}

/** Bans is the section of Chat details with the people banned. */
export default function Bans({ room }: { room: Room }) {
  // Another number of members: somebody may have been banned just now.
  return <Section title="Banned">{() => <BannedList key={room.members} room={room.id} />}</Section>
}
