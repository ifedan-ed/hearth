// Talk: the person's chats beside the open one; on a phone one of them at a
// time (/talk, /talk/r/<id>). Nothing here holds a key or opens a message:
// store.ts keeps the state and the worker (worker.ts) does every seal and
// open. The screen asks nothing of the person about keys: a new device, a
// new sign-in, the first visit all just open (docs/plans/talk.md).
import { lazy, memo, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type MouseEvent, type RefObject } from 'react'
import { api, type Schemas } from '../../api/client'
import { ago } from '../../lib/format'
import { Link, match, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import type { ScreenProps } from '../../shell/modules'
import { Icon } from '../../ui/icons'
import { AppFrame } from '../../ui/layout'
import { Avatar, Badge, Button, Empty, ErrorText, IconButton, Loading } from '../../ui/ui'
import { useScrollWindow } from '../../ui/scrollwindow'
import { asksCopilot, closeRoom, older, open, openRoom, react, send, typing, useRoomMessages, useTalk, wire, type Call, type Msg, type Reaction, type Room } from './store'
import { MessageText, plainText } from './text'
import './talk.css'

// The emoji picker and its host (reacting.tsx) are their own chunks,
// fetched when a button that opens them is first pointed at or focused,
// so they are there by the press.
const loadPicker = () => import('./reacting')
const EmojiHost = lazy(loadPicker)

// The chat's details and New chat are their own chunk (panels.tsx),
// warmed when their buttons are pointed at or focused.
const loadPanels = () => import('./panels')
const Details = lazy(() => loadPanels().then((m) => ({ default: m.Details })))
const JoinLink = lazy(() => loadPanels().then((m) => ({ default: m.JoinLink })))
// New's menu and what it opens: one loader for them all.
const Making = lazy(() => loadPanels().then((m) => ({ default: m.Making })))

// Calls (call/): the call's code, and LiveKit's client inside it, load
// when a call button is pressed (warmed when one is pointed at), never
// with Talk.
const loadCall = () => import('./call')
// A call's line in the chat and the strip of a call going on: a chunk of
// their own, fetched by the first chat that has a call.
const CallStrip = lazy(() => import('./call/lines').then((m) => ({ default: m.CallStrip })))
const CallLine = lazy(() => import('./call/lines').then((m) => ({ default: m.CallLine })))

// GIFs, stickers and xkcd: the picker and the drawing of media in
// messages are chunks of their own (media/), fetched on first use.
const loadMedia = () => import('./media/Picker')
const MediaPicker = lazy(loadMedia)
const Rich = lazy(() => import('./media/Rich'))

// Picking: the picker is open for the composer or for a message's
// reaction; media: the GIFs, stickers and xkcd picker (with /xkcd's words).
type Picking = { anchor: DOMRect; seq?: number }
type Media = { anchor: DOMRect; tab: 'gifs' | 'xkcd'; query?: string }

// roomName is how a room is called in lists and its header.
export function roomName(r: Pick<Room, 'kind' | 'peer' | 'name'>): string {
  if (r.kind === 'direct') return r.peer?.displayName || r.peer?.username || 'Chat'
  if (r.kind === 'self') return 'Note to self'
  return r.name
}

// Making: what the list's New menu opened (a chat with people, a
// conversation with nobody yet, the open conversations to join).
export type MakingWhat = 'chat' | 'conversation' | 'browse'

export default function Talk({ boot, path }: ScreenProps) {
  const user = boot.user!
  const m = match('/talk/r/:id', path)
  const roomId = m ? Number(m.id) : null
  const link = match('/talk/join/:token', path)?.token
  const st = useTalk()
  const [making, setMaking] = useState<MakingWhat | null>(null)
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  useEffect(() => {
    wire()
    void open(user.id)
  }, [user.id])
  useEffect(() => {
    document.title = 'Talk - Hearth'
  }, [])
  useUsable(st.status === 'ready')
  const room = roomId ? st.rooms.find((r) => r.id === roomId) : undefined
  const guest = user.kind === 'guest'
  return (
    <AppFrame className={`talk${roomId || link ? ' has-room' : ''}`}>
      <div className="talk-body">
        <section className="talk-list-col" aria-label="Chats">
          <RoomList rooms={st.rooms} status={st.status} error={st.error} selected={roomId}
            onNew={(e) => {
              const r = e.currentTarget.getBoundingClientRect()
              setMenu({ x: r.left, y: r.bottom + 4 })
            }} />
        </section>
        <section className="talk-room-col" aria-label={room ? roomName(room) : 'Chat'}>
          {link ? <Suspense fallback={<Loading />}>{st.status === 'ready' ? <JoinLink token={link} /> : <Loading />}</Suspense>
            : roomId && room ? <RoomPane key={roomId} room={room} me={user.id} copilot={boot.copilot && !guest} calls={st.calls} /> : roomId && st.status === 'ready' ? (
              <Empty icon="chat" text="This chat is not there" />
            ) : roomId ? <Loading /> : <div className="talk-none"><Icon name="chat" size={48} /></div>}
        </section>
      </div>
      {(menu || making) && <Suspense fallback={null}><Making menu={menu} making={making} guest={guest} closeMenu={() => setMenu(null)} onMake={setMaking} /></Suspense>}
    </AppFrame>
  )
}

const ROW = 68

// RoomList is the person's chats, most recent first, filtered as typed.
function RoomList({ rooms, status, error, selected, onNew }: {
  rooms: Room[]; status: string; error?: string; selected: number | null; onNew: (e: MouseEvent<HTMLButtonElement>) => void
}) {
  const [q, setQ] = useState('')
  const shown = useMemo(() => {
    const t = q.trim().toLowerCase()
    return t ? rooms.filter((r) => roomName(r).toLowerCase().includes(t)) : rooms
  }, [rooms, q])
  const box = useRef<HTMLDivElement>(null)
  const win = useScrollWindow(box, shown.length, ROW)
  return (
    <>
      <div className="talk-list-head">
        <div className="search-field">
          <Icon name="search" size={18} />
          <input type="search" placeholder="Search chats" aria-label="Search chats" value={q} onChange={(e) => setQ(e.target.value)} />
        </div>
        <IconButton icon="plus" label="New" aria-haspopup="menu" onPointerEnter={loadPanels} onFocus={loadPanels} onClick={onNew} />
      </div>
      {status === 'error' && <div className="talk-list-error"><ErrorText error={new Error(error)} /><Button onClick={() => location.reload()}>Try again</Button></div>}
      {(status === 'opening' || status === 'idle') && !rooms.length ? <Loading /> : shown.length === 0 && status === 'ready' ? (
        <div className="talk-list-empty"><Empty icon="chat" text={q ? 'No chat matches' : 'No chats yet'}>{!q && <Button kind="primary" icon="plus" aria-haspopup="menu" onClick={onNew}>New</Button>}</Empty></div>
      ) : (
        <div ref={box} className="talk-list" role="list" aria-label="Chats">
          <div style={{ height: win.padTop }} />
          {shown.slice(win.start, win.end).map((r) => <RoomRow key={r.id} r={r} active={r.id === selected} />)}
          <div style={{ height: win.padBottom }} />
        </div>
      )}
    </>
  )
}

// RoomRow is one chat in the list: its picture, name, time, last line and
// unread count. Memoised: a message elsewhere does not redraw it.
const RoomRow = memo(function RoomRow({ r, active }: { r: Room; active: boolean }) {
  const name = roomName(r)
  const line = r.typing.length ? 'typing…' : r.waiting ? 'Waiting for a member to share the keys' : r.preview ? `${r.previewMine ? 'You: ' : ''}${plainText(r.preview)}` : ''
  return (
    <Link href={`/talk/r/${r.id}`} role="listitem" className={`talk-row${active ? ' active' : ''}${r.unread > 0 ? ' unread' : ''}`} aria-current={active ? 'true' : undefined}>
      <RoomAvatar r={r} size={44} />
      <span className="talk-row-text">
        <span className="talk-row-top">
          <span className="talk-row-name">{name}</span>
          {r.last && <time className="talk-row-time" dateTime={r.lastAt}>{shortTime(r.lastAt)}</time>}
        </span>
        <span className="talk-row-bottom">
          <span className={`talk-row-line${r.typing.length ? ' typing' : ''}`}>{line}</span>
          {r.unread > 0 && <span className="talk-unread" aria-label={`${r.unread} unread`}>{r.unread > 99 ? '99+' : r.unread}</span>}
        </span>
      </span>
    </Link>
  )
})

// RoomAvatar is a chat's picture (a conversation's own, when it has one),
// with the person's presence on a direct chat. link: the token of the link
// someone not in it yet came by (its picture is theirs to see).
export function RoomAvatar({ r, size, link }: { r: Pick<Room, 'id' | 'kind' | 'picture' | 'peer' | 'name'>; size: number; link?: string }) {
  const state = r.peer?.presence?.state
  const icon = r.kind === 'file' ? 'file' : r.kind === 'self' ? 'notes' : 'users'
  return (
    <span className="talk-avatar">
      {r.picture ? <img className="talk-picture" src={pictureUrl(r.id, r.picture, link)} alt="" width={size} height={size} decoding="async" />
        : r.kind !== 'direct' ? <span className="talk-group-avatar" style={{ width: size, height: size }}><Icon name={icon} size={size * 0.5} /></span>
          : <Avatar name={roomName(r)} size={size} />}
      {state && state !== 'offline' && <span className={`talk-presence ${state}`} aria-label={state === 'online' ? 'Online' : 'Away'} />}
    </span>
  )
}

// pictureUrl is a conversation's picture; its stamp makes a new picture a
// new address, so the browser keeps each one. link: for someone not in it
// yet who came by its link.
export const pictureUrl = (room: number, stamp: number, link?: string) =>
  `/api/v1/talk/pictures/${room}?v=${stamp}${link ? `&link=${link}` : ''}`

// shortTime is a list's time: the hour today, the day this week, the date.
function shortTime(iso: string): string {
  const d = new Date(iso)
  const now = new Date()
  if (d.toDateString() === now.toDateString()) return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  if (now.getTime() - d.getTime() < 6 * 86_400_000) return d.toLocaleDateString([], { weekday: 'short' })
  return d.toLocaleDateString([], { day: 'numeric', month: 'short' })
}

// presenceLine is what a direct chat's header says under the name.
function presenceLine(r: Room): string {
  const p = r.peer?.presence
  if (r.typing.length) return 'typing…'
  if (r.kind === 'self') return ''
  if (r.kind !== 'direct') return r.members === 1 ? '1 member' : `${r.members} members`
  if (!p || !p.state) return ''
  if (p.state === 'online') return 'Online'
  if (p.state === 'away') return 'Away'
  return p.lastSeen ? `Last seen ${ago(p.lastSeen)}` : 'Offline'
}

// RoomPane is the open chat: its header, messages and composer.
// copilot: the Copilot is available to this person (the room's own
// switch is room.copilot). embedded: inside another screen's panel (a
// file's chat in its details), which has its own title: no header.
export function RoomPane({ room, me, copilot, embedded, calls }: { room: Room; me: number; copilot: boolean; embedded?: boolean; calls?: boolean }) {
  const msgs = useRoomMessages(room.id)
  const [details, setDetails] = useState(false)
  const [picking, setPicking] = useState<Picking | null>(null)
  const [media, setMedia] = useState<Media | null>(null)
  const composer = useRef<HTMLTextAreaElement>(null)
  // Stable, so a message row's props stay equal and it does not redraw.
  const onMore = useCallback((seq: number, anchor: DOMRect) => setPicking({ seq, anchor }), [])
  useEffect(() => {
    void openRoom(room.id)
    return () => closeRoom(room.id)
  }, [room.id])
  return (
    <div className="talk-room">
      {!embedded && <header className="talk-room-head">
        <span className="only-phone"><IconButton icon="back" label="Back to chats" onClick={() => navigate('/talk')} /></span>
        <RoomAvatar r={room} size={36} />
        <div className="talk-room-title">
          <h1>{roomName(room)}</h1>
          <span className="talk-room-sub">{presenceLine(room)}</span>
        </div>
        {room.copilot && <span className="talk-copilot-mark" title="Copilot is in this chat"><Badge tone="accent"><Icon name="sparkles" size={14} />Copilot</Badge></span>}
        {calls && room.kind !== 'self' && !room.call && <>
          <IconButton icon="phone" label="Call" onPointerEnter={loadCall} onFocus={loadCall} onClick={() => void loadCall().then((c) => c.startCall(room.id, false))} />
          <IconButton icon="video" label="Video call" onPointerEnter={loadCall} onFocus={loadCall} onClick={() => void loadCall().then((c) => c.startCall(room.id, true))} />
        </>}
        <IconButton icon="info" label="Chat details" aria-pressed={details} onPointerEnter={loadPanels} onFocus={loadPanels} onClick={() => setDetails(!details)} />
      </header>}
      {calls && room.call && <Suspense fallback={null}><CallStrip room={room} me={me} /></Suspense>}
      <Messages room={room} me={me} msgs={msgs.messages} calls={msgs.calls} reacts={msgs.reacts} more={msgs.more} loading={msgs.loading} onMore={onMore} />
      {room.waiting && <div className="talk-waiting" role="status">Waiting for a member to share the keys</div>}
      <Composer room={room} field={composer} onEmoji={(anchor) => setPicking({ anchor })} onMedia={setMedia} copilot={copilot} />
      {media && (
        <Suspense fallback={null}>
          <MediaPicker room={room.id} anchor={media.anchor} tab={media.tab} query={media.query} onClose={() => setMedia(null)} />
        </Suspense>
      )}
      {picking && (
        <Suspense fallback={null}>
          <EmojiHost anchor={picking.anchor} seq={picking.seq} room={room.id} me={me} reacts={picking.seq ? msgs.reacts.get(picking.seq) : undefined}
            composer={composer} onClose={() => setPicking(null)} />
        </Suspense>
      )}
      {details && <Suspense fallback={null}><Details room={room} me={me} copilot={copilot} onClose={() => setDetails(false)} /></Suspense>}
    </div>
  )
}

const GROUP_GAP = 5 * 60_000

// Messages draws the room's messages, newest at the foot. The scroller is
// reversed (column-reverse), so the newest stay in view as they come and
// an older page added above moves nothing; each row's size is kept by the
// browser once drawn (content-visibility), so long histories scroll at
// full speed.
function Messages({ room, me, msgs, calls, reacts, more, loading, onMore }: {
  room: Room; me: number; msgs: Msg[]; calls: Map<number, Call>; reacts: Map<number, Reaction[]>; more: boolean; loading: boolean; onMore: (seq: number, at: DOMRect) => void
}) {
  // On a touch screen a tap on a message shows its reaction button (no
  // hover there); one message at a time.
  const [active, setActive] = useState(0)
  const top = useRef<HTMLDivElement>(null)
  const box = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const el = top.current
    if (!el || !more) return
    const io = new IntersectionObserver((es) => es.some((e) => e.isIntersecting) && void older(room.id), { root: box.current, rootMargin: '400px 0px 0px 0px' })
    io.observe(el)
    return () => io.disconnect()
  }, [room.id, more, msgs.length])
  // A message of one's own brings the view back to the foot.
  const last = msgs[msgs.length - 1]
  useLayoutEffect(() => {
    if (last && last.sender === me && box.current) box.current.scrollTop = 0
  }, [last, me])
  const rows = useMemo(() => {
    const out: Array<{ m: Msg; first: boolean; day: string | null }> = []
    let prev: Msg | undefined
    for (const m of msgs) {
      const d = new Date(m.at)
      const day = !prev || new Date(prev.at).toDateString() !== d.toDateString() ? d.toLocaleDateString([], { weekday: 'long', day: 'numeric', month: 'long' }) : null
      const first = !!day || !prev || prev.sender !== m.sender || d.getTime() - new Date(prev.at).getTime() > GROUP_GAP
      out.push({ m, first, day })
      prev = m
    }
    return out
  }, [msgs])
  const names = useNames(room)
  // Who asked the Copilot for an answer (its message is sent by their
  // device), as its line says.
  const askedBy = (m: Msg) => (m.sender === me ? 'you' : room.kind !== 'direct' ? names.get(m.sender) ?? '' : roomName(room))
  return (
    <div ref={box} className="talk-messages" role="log" aria-label="Messages" aria-live="polite">
      <div className="talk-messages-inner">
        <div ref={top} className="talk-top">{loading && <Loading />}</div>
        {rows.map(({ m, first, day }) => (
          <MessageRow key={m.pending || !m.seq ? `c${m.client}` : `s${m.seq}`} m={m} mine={m.sender === me} first={first} day={day}
            name={m.bot || m.notice ? askedBy(m) : room.kind !== 'direct' ? names.get(m.sender) ?? '' : ''} onRetry={() => void send(room.id, m.text)}
            reacts={m.seq ? reacts.get(m.seq) : undefined} me={me} room={room.id} active={active === m.seq} setActive={setActive} onMore={onMore}
            call={m.notice === 'call' ? calls.get(m.seq) : undefined} />
        ))}
      </div>
    </div>
  )
}

// useNames gives the display names of a group's members, for the names
// above their messages.
function useNames(room: Room): Map<number, string> {
  const [names, setNames] = useState(new Map<number, string>())
  useEffect(() => {
    if (room.kind === 'direct') return
    let live = true
    void api<Schemas['TalkDetails']>('GET', `/talk/rooms/${room.id}`).then((d) => {
      if (live) setNames(new Map(d.members.map((x) => [x.user, x.displayName || x.username])))
    }).catch(() => {})
    return () => {
      live = false
    }
  }, [room.id, room.kind, room.members])
  return names
}

// MessageRow is one message, its reactions under it and, on hover, focus
// or (touch) a tap, the button that adds one. Memoised: a reaction on
// another message, typing or a new message leave it as it is (onRetry
// aside, its props are values or stable functions).
const MessageRow = memo(function MessageRow({ m, mine, first, day, name, onRetry, reacts, me, room, active, setActive, onMore, call }: {
  m: Msg; mine: boolean; first: boolean; day: string | null; name: string; onRetry: () => void
  reacts?: Reaction[]; me: number; room: number; active: boolean; setActive: (seq: number) => void; onMore: (seq: number, at: DOMRect) => void
  call?: Call
}) {
  const time = new Date(m.at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  const canReact = !!m.seq && !m.pending && m.ok
  // The React button is drawn only for the message under the mouse or in
  // focus (or tapped on a touch screen), not for every message: a page of
  // fifty draws fifty fewer buttons. The message itself takes the focus,
  // so the keyboard reaches it.
  const [hot, setHot] = useState(false)
  if (m.notice) {
    // A line about the room: who let the Copilot in or sent it out.
    const who = name === 'you' ? 'You' : name
    return (
      <>
        {day && <div className="talk-day" role="separator"><span>{day}</span></div>}
        {m.notice === 'copilot' && <div className="talk-notice" role="note"><Icon name="sparkles" size={14} />{`${who} turned Copilot ${m.on ? 'on' : 'off'}`}</div>}
        {m.notice === 'call' && <Suspense fallback={null}><CallLine m={m} call={call} mine={mine} me={me} /></Suspense>}
      </>
    )
  }
  // The Copilot's answer stands on the left, named as the Copilot's and
  // asked by whoever's device sent it.
  const bot = m.bot === 'copilot'
  const side = mine && !bot
  return (
    <>
      {day && <div className="talk-day" role="separator"><span>{day}</span></div>}
      <div className={`talk-msg${side ? ' mine' : ''}${first || bot ? ' first' : ''}${m.pending ? ' pending' : ''}${active ? ' active' : ''}${bot ? ' bot' : ''}`} data-seq={m.seq || undefined}
        tabIndex={canReact ? 0 : undefined} onPointerEnter={(e) => e.pointerType === 'mouse' && setHot(true)} onPointerLeave={() => setHot(false)}
        onFocus={() => setHot(true)} onBlur={(e) => !e.currentTarget.contains(e.relatedTarget) && setHot(false)}>
        {bot ? <div className="talk-msg-name"><Icon name="sparkles" size={14} />Copilot<span className="talk-asked">{`asked by ${name}`}</span></div>
          : first && !mine && name && <div className="talk-msg-name">{name}</div>}
        <div className="talk-msg-line">
          <div className="talk-bubble" onClick={(e) => canReact && !(e.target as Element).closest('a,button') && matchMedia('(pointer: coarse)').matches && setActive(active ? 0 : m.seq)}>
            {m.rich && <Suspense fallback={<span className="talk-pic loading" />}><Rich room={room} rich={m.rich} /></Suspense>}
            {m.ok ? m.text && <MessageText text={m.text} /> : <span className="talk-unreadable">This message could not be opened</span>}
            <span className="talk-msg-meta">
              {m.failed ? <><span className="talk-failed" title={m.failed}>Not sent</span>{!bot && <button className="talk-retry" onClick={onRetry}>Retry</button>}</>
                : m.pending ? (bot && !m.text ? 'Writing' : 'Sending') : time}
            </span>
          </div>
          {canReact && (hot || active) && <IconButton icon="react" label="React" className="talk-react-btn" onPointerEnter={loadPicker} onFocus={loadPicker}
            onClick={(e) => (setActive(0), onMore(m.seq, e.currentTarget.getBoundingClientRect()))} />}
        </div>
        {reacts && (
          <div className="talk-reacts" role="group" aria-label="Reactions">
            {reacts.map((r) => {
              const given = r.users.includes(me)
              return (
                <button key={r.emoji} type="button" className="talk-react" aria-pressed={given} aria-label={`${r.emoji} ${r.users.length}`} onClick={() => void react(room, m.seq, r.emoji)}>
                  <span className="talk-react-e">{r.emoji}</span>{r.users.length}
                </button>
              )
            })}
          </div>
        )}
      </div>
    </>
  )
})

// Composer is where a message is written. The field is not React state:
// typing redraws nothing outside it, and only an empty field changing to
// a written one (or back) redraws the send button.
function Composer({ room, field: ref, onEmoji, onMedia, copilot }: {
  room: Room; field: RefObject<HTMLTextAreaElement | null>; onEmoji: (at: DOMRect) => void; onMedia: (m: Media) => void; copilot: boolean
}) {
  const [has, setHas] = useState(false)
  // A state worth saying: "@Copilot" in a chat the Copilot is not in
  // sends nothing (not even to the Copilot) and keeps the text.
  const [note, setNote] = useState('')
  const coarse = typeof matchMedia === 'function' && matchMedia('(pointer: coarse)').matches
  const grow = () => {
    const el = ref.current
    if (!el) return
    el.style.height = 'auto'
    el.style.height = `${Math.min(el.scrollHeight, 200)}px`
  }
  const submit = () => {
    const el = ref.current
    if (!el || !el.value.trim()) return
    const text = el.value
    // "/xkcd words" (or a number) opens the xkcd picker with them.
    const x = /^\s*\/xkcd\b\s*(.*)$/is.exec(text)
    if (x) {
      el.value = ''
      setHas(false)
      grow()
      onMedia({ anchor: el.getBoundingClientRect(), tab: 'xkcd', query: x[1].trim() })
      return
    }
    if (asksCopilot(text) && !room.copilot) {
      setNote(copilot ? 'Copilot is off in this chat' : 'Copilot is not available')
      return
    }
    setNote('')
    el.value = ''
    setHas(false)
    grow()
    void send(room.id, text)
  }
  const onKey = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    // On a computer Enter sends and Shift+Enter is a new line; on a touch
    // screen Enter is a new line and the button sends.
    if (e.key === 'Enter' && !e.shiftKey && !coarse && !e.nativeEvent.isComposing) {
      e.preventDefault()
      submit()
    }
  }
  return (
    <>
    {note && <div className="talk-note" role="status">{note}</div>}
    <form className="talk-composer" onSubmit={(e) => (e.preventDefault(), submit())}>
      <IconButton icon="emoji" label="Emoji" type="button" onPointerEnter={loadPicker} onFocus={loadPicker} onClick={(e) => onEmoji(e.currentTarget.getBoundingClientRect())} />
      <IconButton icon="gif" label="GIFs and stickers" type="button" onPointerEnter={loadMedia} onFocus={loadMedia} onClick={(e) => onMedia({ anchor: e.currentTarget.getBoundingClientRect(), tab: 'gifs' })} />
      <textarea ref={ref} rows={1} aria-label="Message" placeholder={room.kind === 'file' ? 'Message' : `Message ${roomName(room)}`} onKeyDown={onKey}
        onInput={(e) => {
          const v = !!e.currentTarget.value.trim()
          if (v !== has) setHas(v)
          if (v) typing(room.id)
          grow()
        }} />
      <IconButton icon="send" label="Send" type="submit" disabled={!has} className="talk-send" />
    </form>
    </>
  )
}
