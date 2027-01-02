// Administration, Talk, Bots (internal/talkbots admin.go): every webhook
// and outgoing bot, each on or off, its secret made anew (shown once), its
// settings changed or the bot deleted; a new bot of either kind. A
// webhook posts into one Standard chat; an outgoing bot is sent the
// messages of the chats it is in (chosen here, or any whose owner adds
// it) and its answers are posted back. Its own chunk, in the Talk page.
import { useEffect, useState } from 'react'
import { api, type Schemas } from '../../../api/client'
import { useData } from '../../../lib/data'
import { useRows } from '../../../ui/find'
import { Copy } from '../../../ui/copy'
import { Button, Dialog, ErrorText, Field, IconButton, Loading, Switch, ask, useAction } from '../../../ui/ui'
import { NotNow } from '../../../ui/waiting'
import './bots.css'

type Bot = Schemas['TalkBotsBot']
type RoomRef = Schemas['TalkBotsRoomRef']
type Secret = Schemas['TalkBotsSecret']

// Form is what the new-bot and change dialogs edit.
type Form = { kind: 'webhook' | 'outgoing'; name: string; url: string; rooms: RoomRef[]; anyRoom: boolean; allowPrivate: boolean; perMinute: number }

const blank = (per: number): Form => ({ kind: 'webhook', name: '', url: '', rooms: [], anyRoom: false, allowPrivate: false, perMinute: per })
const formOf = (b: Bot): Form => ({ kind: b.kind, name: b.name, url: b.url ?? '', rooms: b.kind === 'webhook' && b.room ? [b.room] : b.rooms ?? [],
  anyRoom: b.anyRoom, allowPrivate: b.allowPrivate, perMinute: b.perMinute })

// RoomChoice picks Standard group chats by name: one for a webhook, any
// number for an outgoing bot.
function RoomChoice({ value, one, onChange }: { value: RoomRef[]; one: boolean; onChange: (v: RoomRef[]) => void }) {
  const [q, setQ] = useState('')
  const [found, setFound] = useState<RoomRef[] | null>(null)
  const [failed, setFailed] = useState<unknown>(null)
  useEffect(() => {
    let live = true
    const t = setTimeout(() => {
      void api<Schemas['TalkBotRoomsOutputBody']>('GET', `/admin/talk/bot-rooms?q=${encodeURIComponent(q.trim())}`)
        .then((r) => live && (setFound(r.rooms), setFailed(null))).catch((e) => live && (setFound([]), setFailed(e)))
    }, 200)
    return () => {
      live = false
      clearTimeout(t)
    }
  }, [q])
  const chosen = new Set(value.map((r) => r.id))
  // The chosen first, then what the search found.
  const shown = [...value, ...(found ?? []).filter((r) => !chosen.has(r.id))]
  const toggle = (r: RoomRef) => onChange(one ? [r] : chosen.has(r.id) ? value.filter((x) => x.id !== r.id) : [...value, r])
  return (
    <div className="stack">
      <Field label="Chats" type="search" value={q} maxLength={200} onChange={(e) => setQ(e.target.value)} />
      {found === null ? <Loading /> : (
        <ul className="talk-admin-rooms" aria-label="Chats found">
          {shown.map((r) => (
            <li key={r.id}>
              <label>
                <input type={one ? 'radio' : 'checkbox'} name="talk-bot-rooms" checked={chosen.has(r.id)} onChange={() => toggle(r)} />
                {r.name || 'Chat'}
              </label>
            </li>
          ))}
          {!shown.length && !failed && <li className="muted">None</li>}
        </ul>
      )}
      <ErrorText error={failed} />
    </div>
  )
}

// BotForm is the new-bot dialog, or the change dialog of bot.
function BotForm({ bot, per, onClose, onDone }: { bot?: Bot; per: number; onClose: () => void; onDone: (s?: Secret) => void }) {
  const [start] = useState<Form>(() => (bot ? formOf(bot) : blank(per)))
  const [f, setF] = useState<Form>(start)
  const dirty = JSON.stringify(f) !== JSON.stringify(start)
  const set = (p: Partial<Form>) => setF({ ...f, ...p })
  const save = useAction(async () => {
    const body = {
      name: f.name.trim(), perMinute: f.perMinute,
      ...(f.kind === 'outgoing' ? { url: f.url.trim(), anyRoom: f.anyRoom, allowPrivate: f.allowPrivate, rooms: f.rooms.map((r) => r.id) } : {}),
    }
    if (bot) {
      await api('PATCH', `/admin/talk/bots/${bot.id}`, body)
      onDone()
    } else {
      onDone(await api<Secret>('POST', '/admin/talk/bots', { ...body, kind: f.kind, ...(f.kind === 'webhook' ? { room: f.rooms[0]?.id } : {}) }))
    }
  })
  const ok = !!f.name.trim() && (f.kind === 'webhook' ? f.rooms.length === 1 : !!f.url.trim()) && f.perMinute >= 1 && f.perMinute <= 600
  return (
    <Dialog open title={bot ? bot.name : 'New bot'} onClose={onClose} guard={() => (dirty ? ask('Discard the changes?', 'Discard') : true)}>
      <form className="stack" onSubmit={(e) => (e.preventDefault(), void save.run())}>
        {!bot && (
          <div className="field">
            <label htmlFor="talk-bot-kind">Kind</label>
            <select id="talk-bot-kind" value={f.kind} onChange={(e) => set({ kind: e.target.value as Form['kind'], rooms: [] })}>
              <option value="webhook">Webhook</option>
              <option value="outgoing">Outgoing bot</option>
            </select>
          </div>
        )}
        <Field label="Name" value={f.name} maxLength={100} required onChange={(e) => set({ name: e.target.value })} />
        {f.kind === 'outgoing' && (
          <>
            <Field label="Address" type="url" inputMode="url" value={f.url} maxLength={2048} placeholder="https://" onChange={(e) => set({ url: e.target.value })} />
            <div className="setting">
              <div className="setting-label"><span>Private network</span></div>
              <Switch checked={f.allowPrivate} label="Private network" onChange={(v) => set({ allowPrivate: v })} />
            </div>
            <div className="setting">
              <div className="setting-label"><span>Owners may add it to any chat</span></div>
              <Switch checked={f.anyRoom} label="Owners may add it to any chat" onChange={(v) => set({ anyRoom: v })} />
            </div>
          </>
        )}
        {(f.kind === 'outgoing' || !bot) && <RoomChoice value={f.rooms} one={f.kind === 'webhook'} onChange={(rooms) => set({ rooms })} />}
        <Field label="Messages a minute" type="number" inputMode="numeric" min={1} max={600} value={f.perMinute}
          onChange={(e) => set({ perMinute: Number(e.target.value) })} />
        <ErrorText error={save.error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button type="submit" kind="primary" busy={save.busy} disabled={!ok}>{bot ? 'Save' : 'Make'}</Button>
        </div>
      </form>
    </Dialog>
  )
}

// Shown is a secret just made: a webhook's address or an outgoing bot's
// signing secret, shown this once.
function Shown({ s, onClose }: { s: Secret; onClose: () => void }) {
  return (
    <Dialog open title={s.bot.name} onClose={onClose}>
      <div className="stack">
        {s.hook ? <Copy value={`${location.origin}${s.hook}`} label="Webhook address" /> : <Copy value={s.secret ?? ''} label="Signing secret" />}
        <div className="actions"><Button kind="primary" onClick={onClose}>Done</Button></div>
      </div>
    </Dialog>
  )
}

// sub is a bot's second line: where it posts, or where it is sent from.
function sub(b: Bot): string {
  if (b.kind === 'webhook') return `Webhook · ${b.room?.name || 'Chat'}`
  let host = b.url ?? ''
  try {
    host = new URL(host).host
  } catch {
    // Shown as it was saved.
  }
  const rooms = b.rooms?.length ?? 0
  const where = b.anyRoom ? 'Any chat' : rooms === 1 ? '1 chat' : `${rooms} chats`
  return `Outgoing · ${host} · ${where}`
}

export default function AdminBots() {
  const { data, error, reload } = useData(() => api<Schemas['TalkBotsOutputBody']>('GET', '/admin/talk/bots'))
  const [editing, setEditing] = useState<Bot | 'new' | null>(null)
  const [shown, setShown] = useState<Secret | null>(null)
  const act = useAction(async (fn: () => Promise<unknown>) => {
    await fn()
    await reload()
  })
  const pages = useRows(data?.bots, (b) => `${b.name} ${sub(b)}`, 'Search bots')
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  return (
    <section className="stack" aria-label="Bots">
      <div className="talk-admin-bots-head">
        <h2 className="talk-details-h">Bots</h2>
        <Button icon="plus" onClick={() => setEditing('new')}>New bot</Button>
      </div>
      {pages.find}
      {!data.bots.length && <span className="muted">None</span>}
      {pages.rows.map((b) => (
        <div key={b.id} className="talk-admin-bot" role="group" aria-label={b.name}>
          <div className="talk-admin-bot-main">
            <strong>{b.name}</strong>
            <span className="talk-admin-bot-sub">{sub(b)}</span>
          </div>
          <div className="talk-admin-bot-acts">
            <Switch checked={b.enabled} label={`${b.name} on`} disabled={act.busy} onChange={(v) => void act.run(() => api('PATCH', `/admin/talk/bots/${b.id}`, { enabled: v }))} />
            <IconButton icon="pencil" label={`Change ${b.name}`} onClick={() => setEditing(b)} />
            <IconButton icon="key" label={`New secret for ${b.name}`} onClick={() => void act.run(async () => {
              if (!(await ask(`Make a new ${b.kind === 'webhook' ? 'address' : 'secret'} for ${b.name}? The old one stops working.`, 'Make new'))) return
              setShown(await api<Secret>('POST', `/admin/talk/bots/${b.id}/secret`))
            })} />
            <IconButton icon="trash" label={`Delete ${b.name}`} onClick={() => void act.run(async () => {
              if (await ask(`Delete ${b.name}?`, 'Delete')) await api('DELETE', `/admin/talk/bots/${b.id}`)
            })} />
          </div>
        </div>
      ))}
      {pages.pager}
      <ErrorText error={act.error} />
      {editing && (
        <BotForm bot={editing === 'new' ? undefined : editing} per={data.perMinute} onClose={() => setEditing(null)}
          onDone={(s) => {
            setEditing(null)
            if (s) setShown(s)
            void reload()
          }} />
      )}
      {shown && <Shown s={shown} onClose={() => setShown(null)} />}
    </section>
  )
}
