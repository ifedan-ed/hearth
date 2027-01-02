// A Standard chat's guest page (/talk/guest/<token>): someone with the
// chat's link and no account types a name, then reads the chat, its whole
// history, and writes in it (internal/talk guests.go). Its own small app,
// loaded only for this address: no Talk worker, no crypto core, since a
// Standard chat's messages are in the clear (plain.ts). There is no event
// stream for guests: the page asks for what is new every few seconds while
// it is in view. The guest's token stays in this browser (localStorage),
// so coming back opens the chat again; a new link, or the owner removing
// the guest, ends it and the name is asked again.
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type FormEvent, type KeyboardEvent } from 'react'
import { api, ApiError, type Schemas } from '../../../api/client'
import { useUsable } from '../../../lib/usable'
import { Icon } from '../../../ui/icons'
import { Button, ErrorText, Field, Loading } from '../../../ui/ui'
import { plainOpen } from '../plain'
import './guest.css'

type GuestRoom = Schemas['TalkGuestRoom']
type Wire = Schemas['TalkMessage']

// Line is one message as the page draws it.
type Line = { expires?: string; seq: number; sender: number; at: string; text: string; name: string; guest: boolean; bot: boolean; reply?: { seq: number; from: string; text: string } }

// POLL is how often the page asks for new messages while it is in view.
const POLL = 4000

const keyOf = (link: string) => `hearth.talkGuest.${link}`

export default function Guest({ link }: { link: string }) {
  useUsable()
  const [token, setToken] = useState(() => localStorage.getItem(keyOf(link)) ?? '')
  const [room, setRoom] = useState<GuestRoom | null>(null)
  const [peek, setPeek] = useState<Schemas['TalkOpenRoom'] | null>(null)
  // failed: why it did not open; no such link (any more), or try again.
  const [failed, setFailed] = useState<unknown>(null)
  const [tries, setTries] = useState(0)
  const forget = useCallback(() => {
    localStorage.removeItem(keyOf(link))
    setToken('')
    setRoom(null)
  }, [link])
  useEffect(() => {
    document.title = room ? `${room.name} - Hearth Suite` : peek ? `${peek.name} - Hearth Suite` : 'Hearth Suite'
  }, [room, peek])
  // With a token kept from before: the chat; without: what the link opens.
  useEffect(() => {
    if (token) {
      void api<GuestRoom>('GET', '/talk/guest/room', undefined, { headers: { 'X-Talk-Guest': token } }).then(setRoom, (e) => (e instanceof ApiError && e.status === 401 ? forget() : setFailed(e)))
      return
    }
    void api<Schemas['TalkOpenRoom']>('GET', `/talk/guest/${link}`).then(setPeek, setFailed)
  }, [token, link, forget, tries])
  if (failed instanceof ApiError && failed.status === 404) return <main className="tg-page tg-center"><p className="tg-muted">This link is not open</p></main>
  if (failed) {
    return (
      <main className="tg-page tg-center">
        <div className="tg-join">
          <ErrorText error={failed} />
          <Button onClick={() => (setFailed(null), setTries(tries + 1))}>Try again</Button>
        </div>
      </main>
    )
  }
  if (token && room) return <Chat token={token} room={room} onOut={forget} />
  if (token || !peek) return <main className="tg-page tg-center"><Loading /></main>
  return <Join link={link} peek={peek} onJoined={(s) => (localStorage.setItem(keyOf(link), s.token), setToken(s.token), setRoom(s.room))} />
}

// Join asks the visitor's name.
function Join({ link, peek, onJoined }: { link: string; peek: Schemas['TalkOpenRoom']; onJoined: (s: Schemas['TalkGuestSession']) => void }) {
  const [name, setName] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      onJoined(await api<Schemas['TalkGuestSession']>('POST', `/talk/guest/${link}`, { name: name.trim() }))
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <main className="tg-page tg-center">
      <form className="tg-join" onSubmit={(e) => void submit(e)}>
        <span className="tg-avatar"><Icon name="users" size={32} /></span>
        <h1>{peek.name}</h1>
        {peek.description && <p className="tg-muted">{peek.description}</p>}
        <Field label="Your name" autoFocus maxLength={100} autoComplete="name" value={name} onChange={(e) => setName(e.target.value)} />
        <ErrorText error={error} />
        <Button kind="primary" type="submit" busy={busy} disabled={!name.trim()}>Join</Button>
      </form>
    </main>
  )
}

// lineOf reads a message the page shows (a written one), or null.
function lineOf(m: Wire, people: Record<string, string>): Line | null {
  if (m.kind !== 1) return null
  const p = plainOpen(Uint8Array.from(atob(m.body), (c) => c.charCodeAt(0)))
  if (!p || typeof p.payload.text !== 'string') return null
  const pl = p.payload
  const reply = pl.reply && typeof pl.reply === 'object' ? (pl.reply as { seq?: number; from?: string; text?: string }) : undefined
  const name = m.sender === 0 ? String(pl.botName || 'Bot') : m.sender < 0 ? String(pl.from || people[m.sender] || 'Guest') : people[m.sender] || ''
  return { expires: m.expires, seq: m.seq, sender: m.sender, at: m.at, text: String(pl.text), name, guest: m.sender < 0, bot: m.sender === 0, reply: reply && { seq: Number(reply.seq), from: String(reply.from ?? ''), text: String(reply.text ?? '') } }
}

// apply puts a page of messages into the lines: written ones added,
// edits (kind 2) replacing their message's words, deletions (3) removing it.
function apply(lines: Line[], page: Wire[], people: Record<string, string>): Line[] {
  const out = new Map(lines.map((l) => [l.seq, l]))
  for (const m of [...page].sort((a, b) => a.seq - b.seq)) {
    if (m.kind === 3 && m.ref) out.delete(m.ref)
    else if (m.kind === 2 && m.ref) {
      const was = out.get(m.ref)
      const p = plainOpen(Uint8Array.from(atob(m.body), (c) => c.charCodeAt(0)))
      if (was && p && typeof p.payload.text === 'string') out.set(m.ref, { ...was, text: p.payload.text })
    } else {
      const l = lineOf(m, people)
      if (l) out.set(l.seq, l)
    }
  }
  return [...out.values()].sort((a, b) => a.seq - b.seq)
}

// Chat is the chat itself: its messages and the field to write in.
function Chat({ token, room, onOut }: { token: string; room: GuestRoom; onOut: () => void }) {
  const headers = { 'X-Talk-Guest': token }
  const [lines, setLines] = useState<Line[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const last = useRef(0)
  // first: where the oldest page read begins; more: there are older ones.
  const first = useRef(0)
  const [more, setMore] = useState(false)
  // changes: the edits and deletions read so far. They come after their
  // message, so an older page's messages may have theirs here already.
  const changes = useRef<Wire[]>([])
  const people = useRef(room.people)
  const box = useRef<HTMLDivElement>(null)
  const field = useRef<HTMLTextAreaElement>(null)
  // ask reads what came after a message, the page before one, or (neither
  // given) the newest.
  const ask = useCallback(async (after: number, before = 0) => {
    const headers = { 'X-Talk-Guest': token }
    try {
      const page = await api<Schemas['TalkPage']>('GET', `/talk/guest/messages?limit=100${after ? `&after=${after}` : before ? `&before=${before}` : ''}`, undefined, { headers })
      const msgs = page.messages ?? []
      // Someone who joined since: their name.
      if (msgs.some((m) => m.kind === 1 && m.sender > 0 && !(m.sender in people.current))) {
        people.current = (await api<GuestRoom>('GET', '/talk/guest/room', undefined, { headers }).catch(() => room)).people
      }
      for (const m of msgs) {
        last.current = Math.max(last.current, m.seq)
        first.current = Math.min(first.current || m.seq, m.seq)
        if (m.kind !== 1) changes.current.push(m)
      }
      if (!after) setMore(page.more)
      // Nothing tells a guest that a message expired: its own time does.
      setLines((ls) => {
        const now = apply(ls, [...msgs, ...changes.current], people.current).filter((l) => !l.expires || Date.parse(l.expires) > Date.now())
        // A quote goes with the message it quotes; one gone before the
        // page was read is cut by the server.
        const left = new Set(ls.map((l) => l.seq))
        for (const l of now) left.delete(l.seq)
        return now.map((l) => (l.reply && left.has(l.reply.seq) ? { ...l, reply: undefined } : l))
      })
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) onOut()
    } finally {
      setLoading(false)
    }
  }, [token, room, onOut])
  useEffect(() => {
    void ask(0)
    const t = setInterval(() => document.visibilityState === 'visible' && void ask(last.current), POLL)
    return () => clearInterval(t)
  }, [ask])
  // A new message brings the view to the end; older ones, added above,
  // leave what is read where it is.
  const fromEnd = useRef<number | null>(null)
  const oldest = lines[0]?.seq
  useLayoutEffect(() => {
    if (box.current && fromEnd.current !== null) box.current.scrollTop = box.current.scrollHeight - fromEnd.current
    fromEnd.current = null
  }, [oldest])
  useLayoutEffect(() => {
    if (box.current) box.current.scrollTop = box.current.scrollHeight
  }, [lines[lines.length - 1]?.seq])
  const older = async () => {
    setBusy(true)
    const el = box.current
    fromEnd.current = el && el.scrollHeight - el.scrollTop
    await ask(0, first.current)
    setBusy(false)
  }
  // unsent: the message last tried and the number it was sent under. Its
  // answer may have been lost: tried again, it is the same message.
  const unsent = useRef({ text: '', client: '' })
  const send = async () => {
    const el = field.current
    const written = el?.value ?? ''
    const text = written.trim()
    if (!el || !text || busy) return
    setBusy(true)
    setError(null)
    if (unsent.current.text !== text) unsent.current = { text, client: Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('') }
    try {
      await api('POST', '/talk/guest/messages', unsent.current, { headers })
      unsent.current = { text: '', client: '' }
      // What was typed meanwhile stays.
      if (el.value.startsWith(written)) el.value = el.value.slice(written.length)
      await ask(last.current)
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) onOut()
      else setError(e)
    } finally {
      setBusy(false)
    }
  }
  const onKey = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === 'Enter' && !e.shiftKey && !matchMedia('(pointer: coarse)').matches && !e.nativeEvent.isComposing) {
      e.preventDefault()
      void send()
    }
  }
  return (
    <main className="tg-page tg-chat">
      <header className="tg-head">
        <span className="tg-avatar tg-small"><Icon name="users" size={20} /></span>
        <h1>{room.name}</h1>
      </header>
      <div ref={box} className="tg-messages" role="log" aria-label="Messages" aria-live="polite">
        {loading && <Loading />}
        {more && <Button className="tg-older" disabled={busy} onClick={() => void older()}>Older messages</Button>}
        {lines.map((l, i) => {
          const first = i === 0 || lines[i - 1].sender !== l.sender || lines[i - 1].name !== l.name
          return (
            <div key={l.seq} className={`tg-msg${first ? ' first' : ''}${l.bot ? ' bot' : ''}`}>
              {first && <div className="tg-name">{l.bot && <Icon name="bot" size={14} />}{l.name}{l.guest && <span className="tg-muted"> Guest</span>}</div>}
              <div className="tg-bubble">
                {l.reply && <span className="tg-quote"><strong>{l.reply.from}</strong> {l.reply.text}</span>}
                <span className="tg-text">{l.text}</span>
                <time className="tg-time" dateTime={l.at}>{new Date(l.at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}</time>
              </div>
            </div>
          )
        })}
      </div>
      <ErrorText error={error} />
      <form className="tg-composer" onSubmit={(e) => (e.preventDefault(), void send())}>
        {/* .field: the shared look of a text box, as everywhere else. */}
        <div className="field tg-field"><textarea ref={field} rows={1} aria-label="Message" placeholder="Message" maxLength={16000} onKeyDown={onKey} /></div>
        <button type="submit" className="tg-send" aria-label="Send" disabled={busy}><Icon name="send" size={20} /></button>
      </form>
    </main>
  )
}
