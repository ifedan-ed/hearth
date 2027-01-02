// Talk's panels: a chat's details (members, name, description, picture,
// who can find it and its link, adding, leaving), starting a chat with the
// people picker or a conversation with nobody yet, browsing the open
// conversations and a conversation link's page. Their own chunk, fetched
// when one of them is first opened (or its button pointed at): nothing
// here is on screen when a chat first draws.
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { navigate } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { AppSidebar } from '../../ui/layout'
import { Pager } from '../../ui/pager'
import { RowMenu } from '../../ui/rowmenu'
import { useServerOf } from '../../people/elsewhere'
import { NoAccess } from '../../shell/noaccess'
import { Copy } from '../../ui/copy'
import { Avatar, Button, Dialog, Empty, ErrorText, IconButton, Loading, Switch, toast, useAction } from '../../ui/ui'
import { deleteChat, leaveChat } from './deletechat'
import { addMembers, join, noteToSelf, reread, setAbout, setAccess, setPicture, startConversation } from './members'
import { canWrite, deliver, inOrder, sealGen, state, type Room } from './store'
import { call } from './crypt'
import { RoomAvatar, roomName, type MakingWhat } from './Talk'
import '../../ui/shared.css'
import './panels.css'

// MEMBERS is how many members Chat details draws at once.
const MEMBERS = 500

// startChat opens (or finds) a direct room or makes a group (here, with
// the dialogs that do it: the chat's first use stays small).
// standard: the room's kind as chosen (undefined: the kind's default).
async function startChat(kind: 'direct' | 'group', members: number[], name = '', standard?: boolean) {
  const r = await api<{ id: number }>('POST', '/talk/rooms', { kind, members, name, ...(standard === undefined ? {} : { standard }) })
  await reread()
  return r.id
}

// startFar starts a chat with somebody of another server.
async function startFar(address: string, encrypted: boolean) {
  const r = await api<{ id: number }>('POST', '/talk/far', { address, encrypted })
  await reread()
  return r.id
}

// sendNotice sends a line about the room (kind 5, docs/talk-format.md),
// making the room's next key first when a message would. Here, with the
// controls that send one (the Copilot's switch, how long messages stay),
// not in the store: the chat's first use stays small.
export async function sendNotice(id: number, payload: Record<string, unknown>, again?: null) {
  // After the room's messages written before it (inOrder).
  await inOrder(id, async () => {
    const room = state.rooms.find((r) => r.id === id)
    if (!room) return
    const gen = sealGen(room)
    const generation = canWrite(room) ? undefined : await (await import('./generation')).makeGeneration(id, gen)
    const sealed = await call('seal', { room: id, gen, kind: 5, ref: 0, payload: { v: 1, ...payload } })
    await call('outboxPut', { client: sealed.client, room: id, body: sealed.body, at: Date.now() })
    await deliver(id, sealed.client, sealed.body, generation, 0, undefined, again === null ? again : () => void sendNotice(id, payload, null).catch((e: Error) => toast(e.message)))
  })
}

// setMuted mutes the chat for oneself on every device (Hearth keeps it):
// no notifications from it, and its unread count shown quietly. Only Chat
// details offers it, so it lives in this lazy chunk.
export async function setMuted(id: number, on: boolean) {
  try {
    await api('PUT', `/talk/rooms/${id}/mute`, { on })
    await reread()
  } catch (e) {
    toast(e instanceof Error ? e.message : 'Not saved')
  }
}

// hide puts a direct chat or Note to self out of one's list (every
// device) until a new message comes in it; New chat or Note to self
// brings it back sooner. A group is left instead. away: it is the chat on
// screen, which closes.
export async function hide(id: number, away = true) {
  try {
    await api('PUT', `/talk/rooms/${id}/hide`)
    await reread()
    if (away) navigate('/talk')
  } catch (e) {
    toast(e instanceof Error ? e.message : 'Not hidden')
  }
}

// Media, Files and Voice messages: a chunk of their own, with the media
// drawing they share.
const MediaSections = lazy(() => import('./media/Sections'))
// A Standard chat's bots (bots/RoomBots.tsx).
const RoomBots = lazy(() => import('./bots/RoomBots'))
// How long messages stay (expiry.tsx), and who a group's owner takes out
// and bans (bans.tsx).
const Expiry = lazy(() => import('./expiry'))
const Bans = lazy(() => import('./bans'))
const TakeOut = lazy(() => import('./bans').then((m) => ({ default: m.TakeOut })))

type Person = Schemas['Person']
type Openness = Schemas['TalkOpenness']
type OpenRoom = Schemas['TalkOpenRoom']

// OPEN_NONE: invited people only.
const OPEN_NONE: Openness = { org: false }

// openValue and openOf turn who can find a conversation into the one
// select's value and back: "" invited people only, "org" everyone,
// "team:<id>" a team's members.
const openValue = (o: Openness) => (o.org ? 'org' : o.team ? `team:${o.team}` : '')
const openOf = (v: string): Openness => (v === 'org' ? { org: true } : v.startsWith('team:') ? { org: false, team: Number(v.slice(5)) } : OPEN_NONE)

// linkUrl is a conversation link as someone opens it: a Standard one's
// opens to guests with no account too (signed in, it joins as before).
const linkUrl = (token: string, standard = false) => `${location.origin}/talk/${standard ? 'guest' : 'join'}/${token}`

// KindPick chooses a new room's kind: Encrypted (sealed on the devices)
// or Standard (the server can read it: search, history for whoever joins,
// guests by link, the Copilot, bots). Fixed once the room is made.
function KindPick({ standard, onChange }: { standard: boolean; onChange: (standard: boolean) => void }) {
  return (
    <div className="talk-kind-field">
      <span id="talk-kind-label">Kind</span>
      <div className="segmented" role="tablist" aria-labelledby="talk-kind-label">
        {([[false, 'Encrypted', 'lock'], [true, 'Standard', 'lockOpen']] as const).map(([v, label, icon]) => (
          <button key={label} type="button" role="tab" aria-selected={standard === v} onClick={() => onChange(v)}>
            <Icon name={icon} size={16} />{label}
          </button>
        ))}
      </div>
    </div>
  )
}

// useTeams is the person's teams, for opening a conversation to one.
function useTeams(): Schemas['TalkTeam'][] {
  const [teams, setTeams] = useState<Schemas['TalkTeam'][]>([])
  useEffect(() => {
    let live = true
    void api<{ teams: Schemas['TalkTeam'][] }>('GET', '/talk/teams').then((r) => live && setTeams(r.teams)).catch(() => {})
    return () => {
      live = false
    }
  }, [])
  return teams
}

// OpenSelect chooses who can find a conversation.
function OpenSelect({ value, onChange, disabled }: { value: Openness; onChange: (o: Openness) => void; disabled?: boolean }) {
  const teams = useTeams()
  const v = openValue(value)
  return (
    <select aria-label="Who can find it" value={v} disabled={disabled} onChange={(e) => onChange(openOf(e.target.value))}>
      <option value="">Invited people only</option>
      <option value="org">Everyone</option>
      {teams.map((t) => <option key={t.id} value={`team:${t.id}`}>{t.name}</option>)}
      {value.team && !teams.some((t) => t.id === value.team) && <option value={v}>A team</option>}
    </select>
  )
}

// PicturePick chooses a picture file (images only).
function PicturePick({ label, onPick }: { label: string; onPick: (f: File) => void }) {
  const input = useRef<HTMLInputElement>(null)
  return (
    <>
      <Button type="button" icon="photos" onClick={() => input.current?.click()}>{label}</Button>
      <input ref={input} type="file" accept="image/*" hidden onChange={(e) => {
        const f = e.target.files?.[0]
        e.target.value = ''
        if (f) onPick(f)
      }} />
    </>
  )
}

// setCopilot lets the Copilot into a room or sends it out, then says so
// in the room (a notice), so the history shows who did it when; the
// room's mark itself comes from the server (its event refreshes the list).
async function setCopilot(id: number, on: boolean) {
  await api('PUT', `/talk/rooms/${id}/copilot`, { on })
  await sendNotice(id, { notice: 'copilot', on })
}

// removeGuest takes a guest by link out of a Standard chat (its owner).
async function removeGuest(room: number, guest: number) {
  try {
    await api('DELETE', `/talk/rooms/${room}/guests/${guest}`)
  } catch (e) {
    toast(e instanceof Error ? e.message : 'Not removed')
    throw e
  }
}

// Details is the chat's members and what can be done with them.
export function Details({ room, me, copilot, onClose }: { room: Room; me: number; copilot: boolean; onClose: () => void }) {
  // The Copilot's switch: either person of a direct chat, a group's owner.
  const mayCopilot = copilot && (room.kind === 'direct' || room.role === 'owner')
  const doCopilot = useAction(async (on: boolean) => {
    await setCopilot(room.id, on)
  })
  const [d, setD] = useState<Schemas['TalkDetails'] | null>(null)
  const [failed, setFailed] = useState<unknown>(null)
  const [page, setPage] = useState(1)
  const [adding, setAdding] = useState(false)
  const [out, setOut] = useState<{ user: number; name: string } | null>(null)
  // Until changed here, each is what the chat has now: someone else may
  // change it meanwhile, and only what was changed here is saved.
  const [newName, setName] = useState<string | null>(null)
  const [newDescription, setDescription] = useState<string | null>(null)
  const name = newName ?? room.name
  const description = newDescription ?? room.description ?? ''
  const owner = room.role === 'owner'
  // A group of another server is looked after there.
  const mayRemove = owner && room.kind === 'group' && !room.elsewhere
  useEffect(() => {
    let live = true
    void api<Schemas['TalkDetails']>('GET', `/talk/rooms/${room.id}`).then((x) => live && setD(x), (e) => live && setFailed(e))
    return () => {
      live = false
    }
  }, [room.id, room.members])
  const doAbout = useAction(async () => {
    await setAbout(room.id, name, description)
    setName(null)
    setDescription(null)
    toast('Saved')
  })
  const doPicture = useAction(async (f: File | null) => {
    await setPicture(room.id, f)
  })
  const doAccess = useAction(async (open: Openness, link: 'keep' | 'new' | 'off') => {
    await setAccess(room, open, link)
  })
  return (
    <AppSidebar label="Chat details" title={roomName(room)} subtitle={room.kind === 'direct' ? 'Direct chat' : room.kind === 'self' ? undefined : room.members === 1 ? '1 member' : `${room.members} members`} onClose={onClose}>
      <div className="stack talk-details">
        {room.kind === 'group' && (
          <>
            <div className="talk-details-picture">
              <RoomAvatar r={room} size={64} />
              {!room.elsewhere && <PicturePick label={room.picture ? 'Change picture' : 'Add picture'} onPick={(f) => void doPicture.run(f)} />}
              {!!room.picture && !room.elsewhere && <Button type="button" onClick={() => void doPicture.run(null)}>Remove</Button>}
            </div>
          </>
        )}
        {/* A group of another server is looked after there. */}
        {room.elsewhere && room.description && <p className="talk-join-desc">{room.description}</p>}
        {room.kind === 'group' && !room.elsewhere && (
          <>
            <ErrorText error={doPicture.error} />
            <form className="stack" onSubmit={(e) => (e.preventDefault(), void doAbout.run())}>
              <input className="talk-name-field" aria-label="Chat name" value={name} maxLength={200} onChange={(e) => setName(e.target.value)} />
              <textarea className="talk-description" aria-label="Description" placeholder="Description" value={description} maxLength={2000} rows={3} onChange={(e) => setDescription(e.target.value)} />
              <div className="actions">
                <Button type="submit" busy={doAbout.busy} disabled={!name.trim() || (name === room.name && description === (room.description ?? ''))}>Save</Button>
              </div>
            </form>
            <ErrorText error={doAbout.error} />
            <h2 className="talk-details-h">Who can find it</h2>
            <OpenSelect value={room.open} disabled={!owner || doAccess.busy} onChange={(o) => void doAccess.run(o, 'keep')} />
            <h2 className="talk-details-h">Link</h2>
            {room.link ? (
              <div className="stack">
                <Copy value={linkUrl(room.link, room.standard)} label="Copy link" />
                {owner && <div className="actions">
                  <Button type="button" onClick={() => void doAccess.run(room.open, 'new')}>New link</Button>
                  <Button type="button" onClick={() => void doAccess.run(room.open, 'off')}>Remove link</Button>
                </div>}
              </div>
            ) : owner ? (
              <div className="actions"><Button type="button" icon="plus" busy={doAccess.busy} onClick={() => void doAccess.run(room.open, 'new')}>Make a link</Button></div>
            ) : <span className="muted">None</span>}
            <ErrorText error={doAccess.error} />
          </>
        )}
        {/* Mute: for oneself, on every device (Hearth keeps it). */}
        <div className="talk-details-row">
          <strong>Mute</strong>
          <Switch checked={room.muted} label="Mute" onChange={(v) => void setMuted(room.id, v)} />
        </div>
        {copilot && (
          <div className="talk-details-row">
            <strong>Copilot</strong>
            <Switch checked={room.copilot} label="Copilot" disabled={!mayCopilot || doCopilot.busy} onChange={(v) => void doCopilot.run(v)} />
          </div>
        )}
        <ErrorText error={doCopilot.error} />
        <Suspense fallback={<div className="talk-details-row" />}><Expiry room={room} /></Suspense>
        <h2 className="talk-details-h">Members</h2>
        {d === null ? failed ? <ErrorText error={failed} /> : <Loading /> : (
          <>
          <ul className="talk-members">
            {d.members.slice((page - 1) * MEMBERS, page * MEMBERS).map((x) => (
              <li key={x.user}>
                <Avatar name={x.displayName || x.username} size={32} />
                <span className="talk-member-name">{x.displayName || x.username}{x.user === me && ' (you)'}</span>
                {x.username.startsWith('@') && x.displayName !== x.username.slice(1) && <span className="talk-member-note">{x.username.slice(1)}</span>}
                {x.pending && <span className="talk-member-note">Not set up yet</span>}
                {x.guest && <span className="talk-member-note">Guest</span>}
                {x.role === 'owner' && room.kind === 'group' && <span className="talk-member-note">Owner</span>}
                {mayRemove && x.user !== me && <IconButton icon="x" label={`Remove ${x.displayName || x.username}`} onClick={() => setOut({ user: x.user, name: x.displayName || x.username })} />}
              </li>
            ))}
            {(d.guests ?? []).map((g) => (
              <li key={`g${g.id}`}>
                <Avatar name={g.name} size={32} />
                <span className="talk-member-name">{g.name}</span>
                <span className="talk-member-note">Guest</span>
                {owner && <IconButton icon="x" label={`Remove ${g.name}`} onClick={() => void removeGuest(room.id, g.id).then(() => setD({ ...d, guests: (d.guests ?? []).filter((x) => x.id !== g.id) }), () => {})} />}
              </li>
            ))}
          </ul>
          <Pager page={page} size={MEMBERS} shown={d.members.slice((page - 1) * MEMBERS, page * MEMBERS).length} total={d.members.length} onPage={setPage} />
          </>
        )}
        <Suspense fallback={<Loading />}><MediaSections room={room.id} /></Suspense>
        {mayRemove && <Suspense fallback={null}><Bans room={room} /></Suspense>}
        {room.standard && !room.far && room.kind !== 'self' && <Suspense fallback={null}><RoomBots room={room} /></Suspense>}
        {room.kind === 'group' && (
          <div className="actions">
            {!room.elsewhere && <Button icon="plus" onClick={() => setAdding(true)}>Add people</Button>}
            <Button onClick={() => void leaveChat(room, me, true)}>Leave</Button>
            <Button onClick={() => void deleteChat(room, true)}>Delete chat</Button>
          </div>
        )}
        {(room.kind === 'direct' || room.kind === 'self') && (
          <div className="actions">
            <Button onClick={() => void hide(room.id)}>Hide chat</Button>
            <Button onClick={() => void deleteChat(room, true)}>Delete chat</Button>
          </div>
        )}
      </div>
      <PeoplePicker open={adding} title="Add people" action="Add" far={room.standard || room.far || !room.gen} exclude={new Set(d?.members.map((x) => x.user))} onClose={() => setAdding(false)}
        onPick={async (people) => {
          await addMembers(room, people.map((p) => p.id))
          setAdding(false)
        }} />
      {out && <Suspense fallback={null}><TakeOut room={room} who={out} onClose={() => setOut(null)} /></Suspense>}
    </AppSidebar>
  )
}

// Making is the chat list's New: its menu while open, then what was
// picked (onMake(null) closes it).
export function Making({ menu, making, guest, closeMenu, onMake }: {
  menu: { x: number; y: number } | null; making: MakingWhat | null; guest: boolean; closeMenu: () => void; onMake: (m: MakingWhat | null) => void
}) {
  const done = () => onMake(null)
  return (
    <>
      {menu && <NewMenu at={menu} guest={guest} close={closeMenu} onMake={onMake} />}
      {making === 'chat' && <NewChat open onClose={done} />}
      {making === 'conversation' && <NewConversation onClose={done} />}
      {making === 'browse' && <Browse onClose={done} />}
    </>
  )
}

// NewMenu is the menu of New: a chat with people, a conversation with
// nobody yet, the open conversations, Note to self (all a guest has).
function NewMenu({ at, guest, close, onMake }: { at: { x: number; y: number }; guest: boolean; close: () => void; onMake: (m: MakingWhat) => void }) {
  return (
    <RowMenu at={at} close={close} actions={[
      { label: 'New chat', icon: 'chat', hidden: guest, run: () => onMake('chat') },
      { label: 'New conversation', icon: 'users', hidden: guest, run: () => onMake('conversation') },
      { label: 'Browse conversations', icon: 'search', hidden: guest, run: () => onMake('browse') },
      { label: 'Note to self', icon: 'notes', run: () => void noteToSelf().then((id) => navigate(`/talk/r/${id}`)) },
    ]} />
  )
}

// NewConversation makes a conversation with nobody else in it yet: a
// name, a description and a picture if wanted, and who can find it.
// People are added later from its details.
function NewConversation({ onClose }: { onClose: () => void }) {
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [open, setOpen] = useState<Openness>(OPEN_NONE)
  const [standard, setStandard] = useState(true)
  const [pic, setPic] = useState<File | null>(null)
  const preview = usePreview(pic)
  const act = useAction(async () => {
    const id = await startConversation(name.trim(), description.trim(), open, standard)
    if (pic) await setPicture(id, pic).catch(() => toast('The picture was not added'))
    onClose()
    navigate(`/talk/r/${id}`)
  })
  return (
    <Dialog open title="New conversation" onClose={onClose}>
      <form className="stack" onSubmit={(e) => (e.preventDefault(), void act.run())}>
        <div className="talk-details-picture">
          {preview ? <img className="talk-picture" src={preview} alt="" width={56} height={56} /> : <span className="talk-group-avatar talk-pick-empty"><Icon name="users" size={28} /></span>}
          <PicturePick label={pic ? 'Change picture' : 'Add picture'} onPick={setPic} />
          {pic && <Button type="button" onClick={() => setPic(null)}>Remove</Button>}
        </div>
        <input className="talk-name-field" autoFocus aria-label="Name" placeholder="Name" maxLength={200} value={name} onChange={(e) => setName(e.target.value)} />
        <textarea className="talk-description" aria-label="Description" placeholder="Description" maxLength={2000} rows={3} value={description} onChange={(e) => setDescription(e.target.value)} />
        <label className="talk-open-field"><span>Who can find it</span><OpenSelect value={open} onChange={setOpen} /></label>
        <KindPick standard={standard} onChange={setStandard} />
        <ErrorText error={act.error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={act.busy} disabled={!name.trim()}>Create</Button>
        </div>
      </form>
    </Dialog>
  )
}

// usePreview is a picked picture's address while it is shown.
function usePreview(f: File | null): string {
  const [url, setUrl] = useState('')
  useEffect(() => {
    if (!f) return setUrl('')
    const u = URL.createObjectURL(f)
    setUrl(u)
    return () => URL.revokeObjectURL(u)
  }, [f])
  return url
}

// Browse lists the open conversations the person may join and is not in
// (everyone's, their teams'), filtered by name on the server.
function Browse({ onClose }: { onClose: () => void }) {
  const [q, setQ] = useState('')
  const [rooms, setRooms] = useState<OpenRoom[] | null>(null)
  const [failed, setFailed] = useState<unknown>(null)
  useEffect(() => {
    let live = true
    const h = setTimeout(() => {
      void api<{ rooms: OpenRoom[] }>('GET', `/talk/open?q=${encodeURIComponent(q.trim())}`).then((r) => live && (setRooms(r.rooms), setFailed(null)), (e) => live && setFailed(e))
    }, q ? 150 : 0)
    return () => {
      live = false
      clearTimeout(h)
    }
  }, [q])
  const act = useAction(async (id: number) => {
    const room = await join({ room: id })
    onClose()
    navigate(`/talk/r/${room}`)
  })
  return (
    <Dialog open title="Browse conversations" onClose={onClose}>
      <div className="stack">
        <div className="search-field">
          <Icon name="search" size={18} />
          <input type="search" autoFocus placeholder="Find conversations" aria-label="Find conversations" value={q} onChange={(e) => setQ(e.target.value)} />
        </div>
        {failed ? <ErrorText error={failed} /> : rooms === null ? <Loading /> : rooms.length === 0 ? <Empty icon="chat" text={q ? 'No conversation matches' : 'No open conversations'} /> : (
          <ul className="talk-open-list" aria-label="Open conversations">
            {rooms.map((r) => (
              <li key={r.id}>
                <RoomAvatar r={{ ...r, kind: 'group', peer: undefined }} size={40} />
                <span className="talk-open-text">
                  <span className="talk-open-name">{r.name}</span>
                  <span className="talk-open-sub">{[r.team, r.members === 1 ? '1 member' : `${r.members} members`].filter(Boolean).join(' · ')}</span>
                  {r.description && <span className="talk-open-desc">{r.description}</span>}
                </span>
                <Button busy={act.busy} onClick={() => void act.run(r.id)} aria-label={`Join ${r.name}`}>Join</Button>
              </li>
            ))}
          </ul>
        )}
        <ErrorText error={act.error} />
      </div>
    </Dialog>
  )
}

// JoinLink is a conversation link's page: what it leads to, and Join (or
// Open, for someone in it already).
export function JoinLink({ token }: { token: string }) {
  const [r, setR] = useState<OpenRoom | null>(null)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    let live = true
    void api<OpenRoom>('GET', `/talk/links/${token}`).then((x) => live && setR(x), (e) => live && setError(e))
    return () => {
      live = false
    }
  }, [token])
  const act = useAction(async () => {
    const room = await join({ token })
    navigate(`/talk/r/${room}`, true)
  })
  if (error) return <NoAccess what="chatLink" error={error} />
  if (r === null) return <Loading />
  return (
    <div className="talk-join" data-surface="card">
      <span className="only-phone talk-join-back"><Button icon="back" onClick={() => navigate('/talk')}>Chats</Button></span>
      <RoomAvatar r={{ ...r, kind: 'group', peer: undefined }} size={72} link={token} />
      <h1>{r.name}</h1>
      <span className="muted">{r.members === 1 ? '1 member' : `${r.members} members`}</span>
      {r.description && <p className="talk-join-desc">{r.description}</p>}
      <ErrorText error={act.error} />
      {r.member ? <Button kind="primary" onClick={() => navigate(`/talk/r/${r.id}`, true)}>Open</Button>
        : <Button kind="primary" busy={act.busy} onClick={() => void act.run()}>Join</Button>}
    </div>
  )
}

// NewChat starts a chat: one person is a direct chat, more a group. People
// of other servers are added to a group once it is there.
function NewChat({ open, onClose }: { open: boolean; onClose: () => void }) {
  return (
    <PeoplePicker open={open} title="New chat" action="Start" named onClose={onClose}
      onPick={async (people, name, standard, far) => {
        const away = people.filter((p) => p.far)
        const direct = far ?? (people.length === 1 ? away[0]?.username : undefined)
        const id = direct ? await startFar(direct, !standard) : await startChat(people.length === 1 ? 'direct' : 'group', people.filter((p) => !p.far).map((p) => p.id), name, standard)
        if (!direct && away.length) await addMembers({ id, gen: 0 } as Room, away.map((p) => p.id)).catch((e: Error) => toast(e.message))
        onClose()
        navigate(`/talk/r/${id}`)
      }} />
  )
}

// useFarPeople finds people of other servers: those of the connected ones
// by name, anybody by their address typed in full.
function useFarPeople(q: string): Far[] {
  const [found, setFound] = useState<Far[]>([])
  const [typed, setTyped] = useState('')
  const there = useServerOf(typed === q ? typed : '')
  useEffect(() => {
    setFound([])
    if (!q) return
    let live = true
    const h = setTimeout(() => {
      void api<Schemas['PeopleElsewhereOutputBody']>('GET', `/shares/recipients/elsewhere?q=${encodeURIComponent(q)}`).then((r) => live && setFound(r.people), () => {})
      if (q.includes('@')) void api<Schemas['Recipients']>('GET', `/shares/recipients?q=${encodeURIComponent(q)}`).then((r) => live && setTyped(r.remote ?? ''), () => {})
    }, 150)
    return () => {
      live = false
      clearTimeout(h)
    }
  }, [q])
  return there && !found.some((p) => p.address === there) ? [...found, { name: '', address: there }] : found
}

type Far = { name: string; address: string }

// Pick is a person to choose; far: of another server, whom one chats with,
// their username being the address.
type Pick = Person & { far?: boolean }

// farContacts are those of them the words typed fit.
const farContacts = (words: string): Pick[] => state.rooms.flatMap((r) => {
  const p = r.peer
  return r.far && p?.address && !p.state && `${p.displayName} ${p.address}`.toLowerCase().includes(words.toLowerCase())
    ? [{ id: p.user, username: p.address, displayName: p.displayName === p.address ? '' : p.displayName, far: true }] : []
})

// PeoplePicker finds people by name and collects them, with far also those
// of other servers one chats with. named: a new chat, which may be with one
// person of another server not asked yet instead.
function PeoplePicker({ open, title, action, named, far: others = named, exclude, onClose, onPick }: {
  open: boolean; title: string; action: string; named?: boolean; far?: boolean; exclude?: Set<number>; onClose: () => void
  onPick: (people: Pick[], name: string, standard?: boolean, far?: string) => Promise<void>
}) {
  const [q, setQ] = useState('')
  const [found, setFound] = useState<Person[]>([])
  const [picked, setPicked] = useState<Pick[]>([])
  const [far, setFar] = useState<Far | null>(null)
  const [name, setName] = useState('')
  // kind: what the person chose for a new chat; null keeps the default
  // (Encrypted with one person, Standard for a group and with somebody of
  // another server: the phones' apps read no Encrypted chat with those).
  const [kind, setKind] = useState<boolean | null>(null)
  useEffect(() => {
    if (!open) return
    setQ('')
    setFound([])
    setPicked([])
    setFar(null)
    setName('')
    setKind(null)
  }, [open])
  useEffect(() => {
    const t = q.trim()
    if (!t) {
      setFound([])
      return
    }
    let live = true
    const h = setTimeout(() => {
      void api<{ people: Person[] }>('GET', `/people?q=${encodeURIComponent(t)}`).then((r) => live && setFound(r.people)).catch(() => {})
    }, 150)
    return () => {
      live = false
      clearTimeout(h)
    }
  }, [q])
  const contacts = others && q.trim() ? farContacts(q.trim()) : []
  const elsewhere = useFarPeople(named && !picked.length ? q.trim() : '').filter((p) => !contacts.some((c) => c.username === p.address.toLowerCase()))
  const away = picked.some((p) => p.far)
  const group = named && picked.length > 1
  const standard = kind ?? (group || away || !!far)
  const act = useAction(async () => {
    await onPick(picked, name.trim(), named ? standard : undefined, far?.address)
  })
  const shown = [...found, ...contacts].filter((p) => !picked.some((x) => x.id === p.id) && !exclude?.has(p.id))
  return (
    <Dialog open={open} title={title} onClose={onClose}>
      <form className="stack" onSubmit={(e) => (e.preventDefault(), void act.run())}>
        {picked.length > 0 && (
          <div className="talk-chips">
            {picked.map((p) => (
              <span key={p.id} className="talk-chip">
                {p.displayName || p.username}
                <button type="button" aria-label={`Remove ${p.displayName || p.username}`} onClick={() => setPicked(picked.filter((x) => x.id !== p.id))}><Icon name="x" size={16} /></button>
              </span>
            ))}
          </div>
        )}
        {far && (
          <div className="talk-chips">
            <span className="talk-chip">
              {far.name || far.address}
              <button type="button" aria-label={`Remove ${far.name || far.address}`} onClick={() => setFar(null)}><Icon name="x" size={16} /></button>
            </span>
          </div>
        )}
        {!far && <div className="search-field">
          <Icon name="search" size={18} />
          <input type="search" autoFocus placeholder={named ? 'Name or name@server' : 'Find people'} aria-label="Find people" value={q} onChange={(e) => setQ(e.target.value)} />
        </div>}
        {shown.length + elsewhere.length > 0 && (
          <ul className="talk-found" role="listbox" aria-label="People">
            {shown.map((p) => (
              <li key={p.id} role="option" aria-selected={false}>
                <button type="button" onClick={() => (setPicked([...picked, p]), setQ(''))}>
                  <Avatar name={p.displayName || p.username} size={32} />
                  <span>{p.displayName || p.username}</span>
                  {p.displayName && <span className="muted">{p.username}</span>}
                </button>
              </li>
            ))}
            {elsewhere.map((p) => (
              <li key={p.address} role="option" aria-selected={false}>
                <button type="button" onClick={() => (setFar(p), setQ(''))}>
                  <Avatar name={p.name || p.address} size={32} />
                  <span>{p.name || p.address}</span>
                  <span className="muted">{p.name ? p.address : 'Other server'}</span>
                </button>
              </li>
            ))}
          </ul>
        )}
        {group && <input className="talk-name-field" aria-label="Group name" placeholder="Group name" maxLength={200} value={name} onChange={(e) => setName(e.target.value)} />}
        {named && (picked.length > 0 || far) && <KindPick standard={standard} onChange={setKind} />}
        <ErrorText error={act.error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={act.busy} disabled={(!picked.length && !far) || (group && !name.trim())}>{action}</Button>
        </div>
      </form>
    </Dialog>
  )
}

// setFavourite puts the chat among one's favourites (listed first):
// the header's star, which fetches this chunk when pressed.
export async function setFavourite(id: number, on: boolean) {
  try {
    await api('PUT', `/talk/rooms/${id}/favourite`, { on })
    await reread()
  } catch (e) {
    toast(e instanceof Error ? e.message : 'Not saved')
  }
}
