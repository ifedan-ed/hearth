// Administration, Talk, Chats (internal/talk admin.go): group chats found
// by name with their owner; a new group chat owned by someone the admin
// chooses, with the members chosen (a service's alerts chat, say), which
// the admin is not in; and a chat's ownership given to one of its members
// (also a chat whose owner left). Both changes are in the audit log. Its
// own chunk, in the Talk page.
import { useEffect, useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { Button, Dialog, ErrorText, Field, IconButton, Loading, ask, useAction } from '../../ui/ui'
import '../../ui/shared.css'

type Chat = Schemas['TalkAdminRoom']
type Person = Schemas['Person']
type Member = Schemas['TalkMember']

const nameOf = (p: { displayName?: string; username: string }) => p.displayName || p.username

// useFound is the people whose names hold q, a moment after typing stops.
function useFound(q: string) {
  const [found, setFound] = useState<Person[]>([])
  useEffect(() => {
    const t = q.trim()
    if (!t) {
      setFound([])
      return
    }
    let live = true
    const h = setTimeout(() => {
      void api<Schemas['PeopleOutputBody']>('GET', `/people?q=${encodeURIComponent(t)}`).then((r) => live && setFound(r.people ?? []), () => live && setFound([]))
    }, 200)
    return () => {
      live = false
      clearTimeout(h)
    }
  }, [q])
  return found
}

// PeopleField finds people by name: one (the owner, replaced when another
// is picked) or several (the members, shown as chips).
function PeopleField({ label, value, one, onChange }: { label: string; value: Person[]; one?: boolean; onChange: (v: Person[]) => void }) {
  const [q, setQ] = useState('')
  const found = useFound(q).filter((p) => !value.some((x) => x.id === p.id))
  return (
    <div className="stack">
      <Field label={label} type="search" value={q} maxLength={200} autoComplete="off" onChange={(e) => setQ(e.target.value)} />
      {value.length > 0 && (
        <div className="chips">
          {value.map((p) => (
            <span key={p.id} className="chip">
              {nameOf(p)}
              <IconButton icon="x" label={`Remove ${nameOf(p)}`} onClick={() => onChange(value.filter((x) => x.id !== p.id))} />
            </span>
          ))}
        </div>
      )}
      {found.length > 0 && (
        <ul className="talk-admin-found" aria-label={`${label}: people found`}>
          {found.map((p) => (
            <li key={p.id}>
              <button type="button" onClick={() => (onChange(one ? [p] : [...value, p]), setQ(''))}>
                {nameOf(p)} {p.displayName && <span className="muted">{p.username}</span>}
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

// NewChat is the dialog that makes a group chat for someone.
function NewChat({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [owner, setOwner] = useState<Person[]>([])
  const [members, setMembers] = useState<Person[]>([])
  const [name, setName] = useState('')
  const [standard, setStandard] = useState(true)
  const dirty = owner.length > 0 || members.length > 0 || !!name.trim()
  const make = useAction(async () => {
    await api('POST', '/admin/talk/rooms', { owner: owner[0].id, name: name.trim(), members: members.map((p) => p.id), standard })
    onDone()
  })
  return (
    <Dialog open title="New chat" onClose={onClose} guard={() => (dirty ? ask('Discard the new chat?', 'Discard') : true)}>
      <form className="stack" onSubmit={(e) => (e.preventDefault(), void make.run())}>
        <Field label="Name" value={name} maxLength={200} required onChange={(e) => setName(e.target.value)} />
        <PeopleField label="Owner" one value={owner} onChange={setOwner} />
        <PeopleField label="Members" value={members.filter((p) => p.id !== owner[0]?.id)} onChange={setMembers} />
        <div className="field">
          <label htmlFor="talk-admin-kind">Kind</label>
          <select id="talk-admin-kind" value={standard ? 'standard' : 'encrypted'} onChange={(e) => setStandard(e.target.value === 'standard')}>
            <option value="standard">Standard</option>
            <option value="encrypted">Encrypted</option>
          </select>
        </div>
        <ErrorText error={make.error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button type="submit" kind="primary" busy={make.busy} disabled={!name.trim() || owner.length !== 1}>Make</Button>
        </div>
      </form>
    </Dialog>
  )
}

// Owner is the dialog that gives a chat to one of its members.
function Owner({ chat, onClose, onDone }: { chat: Chat; onClose: () => void; onDone: () => void }) {
  const [members, setMembers] = useState<Member[] | null>(null)
  const [to, setTo] = useState(chat.owner?.user ?? 0)
  useEffect(() => {
    let live = true
    void api<Schemas['TalkDetails']>('GET', `/admin/talk/rooms/${chat.id}/members`).then((d) => live && setMembers(d.members.filter((m) => !m.guest)), () => live && setMembers([]))
    return () => {
      live = false
    }
  }, [chat.id])
  const save = useAction(async () => {
    await api('PUT', `/admin/talk/rooms/${chat.id}/owner`, { user: to })
    onDone()
  })
  return (
    <Dialog open title={`Owner of ${chat.name || 'Chat'}`} onClose={onClose}>
      <form className="stack" onSubmit={(e) => (e.preventDefault(), void save.run())}>
        {members === null ? <Loading /> : (
          <ul className="talk-admin-members" aria-label="Members">
            {members.map((m) => (
              <li key={m.user}>
                <label>
                  <input type="radio" name="talk-admin-owner" checked={to === m.user} onChange={() => setTo(m.user)} />
                  {nameOf(m)}
                </label>
              </li>
            ))}
            {!members.length && <li className="muted">None</li>}
          </ul>
        )}
        <ErrorText error={save.error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button type="submit" kind="primary" busy={save.busy} disabled={!to || to === chat.owner?.user}>Save</Button>
        </div>
      </form>
    </Dialog>
  )
}

export default function AdminChats() {
  const [q, setQ] = useState('')
  const [chats, setChats] = useState<Chat[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [turn, setTurn] = useState(0)
  const [making, setMaking] = useState(false)
  const [owning, setOwning] = useState<Chat | null>(null)
  useEffect(() => {
    let live = true
    const t = setTimeout(() => {
      void api<Schemas['TalkAdminRoomsOutputBody']>('GET', `/admin/talk/rooms?q=${encodeURIComponent(q.trim())}`)
        .then((r) => live && (setChats(r.rooms), setError(null)), (e) => live && setError(e))
    }, 200)
    return () => {
      live = false
      clearTimeout(t)
    }
  }, [q, turn])
  const again = () => setTurn((n) => n + 1)
  return (
    <section className="stack" aria-label="Chats">
      <div className="talk-admin-chats-head">
        <h2 className="talk-details-h">Chats</h2>
        <Button icon="plus" onClick={() => setMaking(true)}>New chat</Button>
      </div>
      <Field label="Find chats" type="search" value={q} maxLength={200} onChange={(e) => setQ(e.target.value)} />
      <ErrorText error={error} />
      {chats === null ? <Loading /> : !chats.length ? <span className="muted">None</span> : chats.map((c) => (
        <div key={c.id} className="talk-admin-chat" role="group" aria-label={c.name || 'Chat'}>
          <div className="talk-admin-chat-main">
            <strong>{c.name || 'Chat'}</strong>
            <span className="talk-admin-chat-sub">
              {c.owner ? nameOf({ displayName: c.owner.displayName, username: c.owner.username }) : 'No owner'} · {c.members === 1 ? '1 member' : `${c.members} members`} · {c.standard ? 'Standard' : 'Encrypted'}
            </span>
          </div>
          <Button onClick={() => setOwning(c)}>Change owner</Button>
        </div>
      ))}
      {making && <NewChat onClose={() => setMaking(false)} onDone={() => (setMaking(false), again())} />}
      {owning && <Owner chat={owning} onClose={() => setOwning(null)} onDone={() => (setOwning(null), again())} />}
    </section>
  )
}
