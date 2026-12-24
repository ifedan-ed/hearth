// Talk: the person's chats beside the open one; on a phone one of them at a
// time (/talk, /talk/r/<id>). Nothing here holds a key or opens a message:
// store.ts keeps the state and the worker (worker.ts) does every seal and
// open. The screen asks nothing of the person about keys: a new device, a
// new sign-in, the first visit all just open (docs/plans/talk.md).
import { lazy, memo, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type MouseEvent, type RefObject } from 'react'
import { api, type Schemas } from '../../api/client'
import { ago } from '../../lib/format'
import { goBack, Link, match, navigate, useSearch } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import type { ScreenProps } from '../../shell/modules'
import { useFileDrop } from '../../lib/filedrop'
import { Icon } from '../../ui/icons'
import { captureDrop } from '../files/dropcapture'
import { AppFrame } from '../../ui/layout'
import { NoAccess } from '../../shell/noaccess'
import { Avatar, Badge, Button, Empty, IconButton, Loading, toast } from '../../ui/ui'
import { useScrollWindow } from '../../ui/scrollwindow'
import { asksCopilot, closeRoom, older, open, openRoom, retry, send, typing, useRoomMessages, useTalk, watchRead, wire, type Call, type Msg, type Reaction, type Room } from './store'
import { useReadingPlace } from './anchor'
import { box as picBox } from './media/box'
import { touched, useHold, useSwipeReply } from './gestures'
import { usePicture } from './pictureJobs'
import { OpenCard } from './openctx'
import type { Opening } from './opening'
import type { Card } from './media/types'
import { hasMarks, MessageText, plainText, useLoaded, useMarkdown, usePlainText } from './text'
import { BotName, Poll } from './bots/Message'
import { isVote } from './bots/poll'
import './talk.css'

// warm starts fetching a chunk the person is about to open (the pointer
// over its button, or the focus on it) as a hint only. A fetch cut off
// (the page left meanwhile, the network gone) is not the page's error:
// the real opening (lazy, or the click's own import) loads it again and
// reports its own failure. Left unhandled, a cut-off hint was a page
// error (the phone audit, leaving /talk while a hover's chunk loaded).
export const warm = (load: () => Promise<unknown>) => () => { load().catch(() => {}) }
// warmOn is warm on being pointed at and on taking the focus, the pair a
// button that opens a chunk carries.
const warmOn = (load: () => Promise<unknown>) => {
  const w = warm(load)
  return { onPointerEnter: w, onFocus: w }
}

// The emoji picker and its host (reacting.tsx) are their own chunks,
// fetched when a button that opens them is first pointed at or focused,
// so they are there by the press.
const loadPicker = () => import('./reacting')
// A chat's pinned bar, and with it the pins' list and their live updates.
const PinBar = lazy(() => import('./pinbar'))
// The list search's message matches (Standard chats, on the server).
const FoundMessages = lazy(() => import('./found'))
const EmojiHost = lazy(loadPicker)
// A chat's menu in the list.
const loadMenu = () => import('./listmenu')
const ListMenu = lazy(loadMenu)
const Reactions = lazy(() => import('./Reactions'))

// Keep the component's inferred props when several share a lazy chunk.
function named<M, P>(load: () => Promise<M>, pick: (m: M) => React.ComponentType<P>) {
  return lazy(async () => ({ default: pick(await load()) }))
}

// The chat's details and New chat are their own chunk (panels.tsx),
// warmed when their buttons are pointed at or focused.
const loadPanels = () => import('./panels')
const Details = named(loadPanels, (m) => m.Details)
const JoinLink = named(loadPanels, (m) => m.JoinLink)
// New's menu and what it opens: one loader for them all.
const Making = named(loadPanels, (m) => m.Making)

// Calls (call/): the call's code, and LiveKit's client inside it, load
// when a call button is pressed (warmed when one is pointed at), never
// with Talk.
const loadCall = () => import('./call')
// A call's line in the chat and the strip of a call going on: a chunk of
// their own, fetched by the first chat that has a call.
const loadLines = () => import('./call/lines')
const CallStrip = named(loadLines, (m) => m.CallStrip)
const CallLine = named(loadLines, (m) => m.CallLine)

// GIFs, stickers and xkcd: the picker and the drawing of media in
// messages are chunks of their own (media/), fetched on first use.
const loadMedia = () => import('./media/Picker')
const MediaPicker = lazy(loadMedia)
// The media's chunk is held as a plain component once loaded, not as a
// lazy one: a lazy component waits once more at each new row even when
// its chunk is there, and its empty stand-in had no size, so every
// picture's row grew a frame later. A chat whose first page carries
// media is drawn when the chunk is in (Messages); after that each row
// draws its media in the same frame as itself.
type RichView = typeof import('./media/Rich').default
let RichNow: RichView | null = null
let richLoad: Promise<RichView> | null = null
const loadRich = () => (richLoad ??= import('./media/Rich').then((m) => (RichNow = m.default)))

// useRich gives the media's component once its chunk is in (null until
// then), fetching it when need is first true.
function useRich(need: boolean): RichView | null {
  useLoaded(need && !RichNow, loadRich)
  return RichNow
}

// RichSlot draws a message's media; while the chunk is still on its way
// (a first picture arriving live) a box of the picture's size stands in.
function RichSlot({ room, rich }: { room: number; rich: Msg['rich'] & object }) {
  const R = useRich(true)
  if (R) return <R room={room} rich={rich} />
  const p = rich.pic
  return <span className="talk-pic loading" style={p && !rich.xkcd ? picBox(p.w, p.h, ...(rich.sticker ? [160, 160] : [])) : undefined} />
}

// Threads and send later (thread.tsx, later.tsx): the thread panel, the
// Threads view, the send button's menu, a custom time and the scheduled
// messages; each a chunk of its own, fetched when first opened (or its
// button pointed at).
const loadThread = () => import('./thread')
const ThreadPanel = named(loadThread, (m) => m.ThreadPanel)
const ThreadsView = named(loadThread, (m) => m.ThreadsView)
const loadLater = () => import('./later-ui')
const SendLater = named(loadLater, (m) => m.SendLater)
const ScheduledPanel = named(loadLater, (m) => m.ScheduledPanel)
// Recording a voice message (voice.tsx): fetched when the microphone is
// first pointed at or pressed.
const loadVoice = () => import('./voice')
const Recorder = named(loadVoice, (m) => m.Recorder)
// The composer's + menu (plus.tsx): what can be put into the chat.
const loadPlus = () => import('./plus')
const PlusMenu = named(loadPlus, (m) => m.PlusMenu)
// A message's actions (actions.tsx): fetched when a message is first
// pointed at, focused or tapped.
const loadActions = () => import('./actions')
const Actions = lazy(loadActions)
// The composer's formatting (ui/markdown/write/format.tsx): the bar, and the shortcuts
// and the reading of pasted formatting, which it puts on a field that
// takes the focus.
const loadFormat = () => import('./composing')
const FormatBar = named(loadFormat, (m) => m.FormatBar)
// Where the device keeps whether the bar is shown ("1", or nothing).
const FORMAT = 'hearth.talk.format'
// The smart picker ("/" in an empty composer, or the + menu).
const SmartPicker = lazy(() => import('./picker'))
// What says where a dragged file goes: fetched on the first drag, as Home does.
const DropOverlay = named(() => import('../../ui/dropzone'), (m) => m.DropOverlay)
// A card's file or a file made in the chat, opened over the chat.
const Opened = lazy(() => import('./opening'))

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
  // A Standard chat's guest address opened signed in joins as a member.
  const link = match('/talk/join/:token', path)?.token ?? match('/talk/guest/:token', path)?.token
  const threads = path === '/talk/threads'
  const st = useTalk()
  const [making, setMaking] = useState<MakingWhat | null>(null)
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  useEffect(() => {
    wire()
    void open(user.id)
  }, [user.id])
  useEffect(() => {
    document.title = 'Talk - Hearth Suite'
  }, [])
  const ready = st.status === 'ready'
  useUsable(ready)
  const room = roomId ? st.rooms.find((r) => r.id === roomId) : undefined
  const guest = user.kind === 'guest'
  // Keep the address for retry, but show the list's error and Try again
  // even when a phone opened straight into a chat, a link or Threads.
  const failed = st.status === 'error'
  return (
    <AppFrame className={`talk${!failed && (roomId || link || threads) ? ' has-room' : ''}`}>
      <div className="talk-body">
        <section className="talk-list-col" aria-label="Chats">
          <RoomList rooms={st.rooms} me={user.id} status={st.status} selected={roomId} threads={threads}
            onNew={(e) => {
              const r = e.currentTarget.getBoundingClientRect()
              setMenu({ x: r.left, y: r.bottom + 4 })
            }} />
        </section>
        <section className="talk-room-col" aria-label={room ? roomName(room) : 'Chat'}>
          {failed ? null : threads ? <Suspense fallback={<Loading />}><ThreadsView rooms={st.rooms} ready={ready} /></Suspense>
            : link ? <Suspense fallback={<Loading />}>{ready ? <JoinLink token={link} /> : <Loading />}</Suspense>
            : roomId && room ? <RoomPane key={roomId} room={room} me={user.id} copilot={boot.copilot && !guest} calls={st.calls} /> : roomId ? ready ? <NoAccess what="chat" /> : <Loading />
              : <div className="talk-none"><span className="talk-none-mark"><Icon name="chat" size={40} /></span></div>}
        </section>
      </div>
      {(menu || making) && <Suspense fallback={null}><Making menu={menu} making={making} guest={guest} closeMenu={() => setMenu(null)} onMake={setMaking} /></Suspense>}
    </AppFrame>
  )
}

const ROW = 68

// Both list counters show 99+ but announce the full unread count.
function unread(n: number, muted = false) {
  return n > 0 && <span className={`talk-unread${muted ? ' muted' : ''}`} aria-label={`${n} unread`}>{n > 99 ? '99+' : n}</span>
}

// RoomList is the person's chats, most recent first, filtered as typed.
function RoomList({ rooms, me, status, selected, threads, onNew }: {
  rooms: Room[]; me: number; status: string; selected: number | null; threads: boolean; onNew: (e: MouseEvent<HTMLButtonElement>) => void
}) {
  // Replies unread in the threads the person is in, over every room.
  const threadUnread = useMemo(() => rooms.reduce((n, r) => n + r.threadUnread, 0), [rooms])
  const [q, setQ] = useState('')
  const query = q.trim()
  const shown = useMemo(() => {
    const t = query.toLowerCase()
    return t ? rooms.filter((r) => roomName(r).toLowerCase().includes(t)) : rooms
  }, [rooms, query])
  const box = useRef<HTMLDivElement>(null)
  const win = useScrollWindow(box, shown.length, ROW)
  // The menu open on a chat, where, and what had the focus before it.
  const [menu, setMenu] = useState<RowMenuAt | null>(null)
  return (
    <>
      <div className="talk-list-title">
        <h2>Chats</h2>
        <IconButton icon="plus" label="New" aria-haspopup="menu" {...warmOn(loadPanels)} onClick={onNew} />
      </div>
      <div className="talk-list-head">
        <div className="search-field">
          <Icon name="search" size={18} />
          <input type="search" placeholder="Search chats" aria-label="Search chats" value={q} onChange={(e) => setQ(e.target.value)} />
        </div>
      </div>
      <Link href="/talk/threads" className={`talk-row talk-threads-row${threads ? ' active' : ''}${threadUnread ? ' unread' : ''}`} aria-current={threads ? 'page' : undefined}
        {...warmOn(loadThread)}>
        <Icon name="comment" size={20} />
        <span className="talk-row-name">Threads</span>
        {unread(threadUnread)}
      </Link>
      {status === 'error' && <div className="talk-list-error"><span role="alert">Could not open Talk</span><Button onClick={() => location.reload()}>Try again</Button></div>}
      {query && <Suspense fallback={null}><FoundMessages q={query} /></Suspense>}
      {(status === 'opening' || status === 'idle') && !rooms.length ? <ListSkeleton /> : shown.length === 0 && status === 'ready' ? (
        <div className="talk-list-empty"><Empty icon="chat" text={q ? 'No chat matches' : 'No chats yet'}>{!q && <Button kind="primary" icon="plus" aria-haspopup="menu" onClick={onNew}>New</Button>}</Empty></div>
      ) : (
        <div ref={box} className="talk-list" role="list" aria-label="Chats">
          <div style={{ height: win.padTop }} />
          {shown.slice(win.start, win.end).map((r) => <RoomRow key={r.id} r={r} active={r.id === selected} onMenu={setMenu} twin={!!r.peer && rooms.some((o) => o !== r && o.peer?.user === r.peer!.user)} />)}
          <div style={{ height: win.padBottom }} />
        </div>
      )}
      {menu && <Suspense fallback={null}><ListMenu room={menu.room} at={menu.at} me={me} open={menu.room.id === selected}
        close={() => (menu.from.focus(), setMenu(null))} /></Suspense>}
    </>
  )
}

type RowMenuAt = { room: Room; at: { x: number; y: number }; from: HTMLElement }

// ListSkeleton stands for the list while it first loads: rows of the
// same size, so nothing moves when the chats come.
function ListSkeleton() {
  return (
    <div className="talk-list" aria-busy="true" aria-label="Loading">
      {[0, 1, 2, 3, 4, 5].map((i) => (
        <div key={i} className="talk-row talk-row-skeleton" aria-hidden>
          <span className="talk-sk talk-sk-av" />
          <span className="talk-row-text"><span className="talk-sk talk-sk-line" /><span className="talk-sk talk-sk-line short" /></span>
        </div>
      ))}
    </div>
  )
}

// RoomRow is one chat in the list: its picture, name, time, last line and
// unread count. Memoised: a message elsewhere does not redraw it.
// twin: the person has a second direct chat with the same person, of the
// other kind (decisions.md, "Two direct chats per pair"); both rows then
// carry their kind's mark, so the two of one name read apart. A Standard
// chat is marked in any case.
const RoomRow = memo(function RoomRow({ r, active, twin, onMenu }: { r: Room; active: boolean; twin: boolean; onMenu: (m: RowMenuAt) => void }) {
  const kind = r.standard ? 'Standard' : twin ? 'Encrypted' : ''
  const name = roomName(r)
  const preview = usePlainText(r.preview)
  const line = r.typing.length ? typingLine(r) : r.waiting ? 'Waiting for a member to share the keys' : preview ? `${r.previewMine ? 'You: ' : ''}${preview}` : ''
  // The menu: a right click, a press and hold, the menu key or Shift+F10
  // (at the row's end), and the … button.
  const row = useRef<HTMLDivElement>(null)
  const show = (at?: { x: number; y: number }) => {
    const b = row.current!.getBoundingClientRect()
    onMenu({ room: r, at: at ?? { x: b.right - 48, y: b.bottom - 16 }, from: row.current!.querySelector('a')! })
  }
  const count = r.unread || +!!r.unreadMark
  return (
    <div ref={row} role="listitem" className="talk-row-box" {...useHold(show)}
      onKeyDown={(e) => {
        if (e.key !== 'ContextMenu' && !(e.shiftKey && e.key === 'F10')) return
        e.preventDefault()
        show()
      }}>
    <Link href={`/talk/r/${r.id}`} className={`talk-row${active ? ' active' : ''}${count ? ' unread' : ''}`} aria-current={active ? 'true' : undefined}>
      <RoomAvatar r={r} size={44} />
      <span className="talk-row-text">
        <span className="talk-row-top">
          <span className="talk-row-name">{name}</span>
          {kind && <span className="talk-kind-mark" title={kind}><Icon name={r.standard ? 'lockOpen' : 'lock'} size={14} label={kind} /></span>}
          {r.favourite && <Icon name="starFilled" size={14} />}
          {r.muted && <span className="talk-muted-mark" title="Muted"><Icon name="bellOff" size={14} label="Muted" /></span>}
          {r.last && <time className="talk-row-time" dateTime={r.lastAt}>{shortTime(r.lastAt)}</time>}
        </span>
        <span className="talk-row-bottom">
          <span className={`talk-row-line${r.typing.length ? ' typing' : ''}`}>{line}</span>
          {unread(count, r.muted)}
        </span>
      </span>
    </Link>
    <IconButton icon="more" label={`Actions for ${name}`} aria-haspopup="menu" className="icon-btn talk-row-more" {...warmOn(loadMenu)} onClick={() => show()} />
    </div>
  )
})

// RoomAvatar is a chat's picture (a conversation's own, when it has one),
// with the person's presence on a direct chat. link: the token of the link
// someone not in it yet came by (its picture is theirs to see).
export function RoomAvatar({ r, size, link }: { r: Pick<Room, 'id' | 'kind' | 'picture' | 'peer' | 'name'>; size: number; link?: string }) {
  const state = r.peer?.presence?.state
  const icon = r.kind === 'self' ? 'notes' : 'users'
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

// Capture the drop or paste synchronously. Its files can wait for the
// same uploader the Add menu uses.
const loadAttachments = () => import('./attach')

// shortTime is a list's time: the hour today, the day this week, the date.
export function shortTime(iso: string): string {
  const d = new Date(iso)
  const now = new Date()
  if (d.toDateString() === now.toDateString()) return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  if (now.getTime() - d.getTime() < 6 * 86_400_000) return d.toLocaleDateString([], { weekday: 'short' })
  return d.toLocaleDateString([], { day: 'numeric', month: 'short' })
}

// typingLine is who is writing, as the list and the header say it: the
// Copilot answering in a Standard room is "user" 0.
const typingLine = (r: Room) => (r.typing.includes(0) ? 'Copilot is writing…' : 'typing…')

// presenceLine is what a direct chat's header says under the name.
function presenceLine(r: Room): string {
  const p = r.peer?.presence
  if (r.typing.length) return typingLine(r)
  if (r.kind === 'self') return ''
  if (r.kind !== 'direct') return r.members === 1 ? '1 member' : `${r.members} members`
  if (!p || !p.state) return ''
  if (p.state === 'online') return 'Online'
  if (p.state === 'away') return 'Away'
  return p.lastSeen ? `Last seen ${ago(p.lastSeen)}` : 'Offline'
}

// RoomPane is the open chat: its header, messages and composer.
// copilot: the Copilot is available to this person (the room's own
// switch is room.copilot).
export function RoomPane({ room, me, copilot, calls }: { room: Room; me: number; copilot: boolean; calls?: boolean }) {
  const msgs = useRoomMessages(room.id)
  // The chat's pins (pinbar.tsx, its own chunk): the bar tells which
  // messages are pinned, for their actions' Pin or Unpin.
  const [pinnedSeqs, setPinnedSeqs] = useState<Set<number>>(() => new Set())
  const [details, setDetails] = useState(false)
  // Finding words among the messages loaded (they are opened here only).
  const [finding, setFinding] = useState<string | null>(null)
  // The message a reply quotes, shown over the composer until sent.
  const [quote, setQuote] = useState<Quote | null>(null)
  const onQuote = useCallback((q: Quote) => {
    setQuote(q)
    requestAnimationFrame(() => composer.current?.focus())
  }, [])
  // The Copilot's draft of a reply to a message, into the composer (a
  // Standard room the Copilot is in; bot.ts).
  const onDraft = useCallback((seq: number) => {
    const el = composer.current
    if (el) void import('./bot').then((b) => b.draftReply(room.id, seq, el)).catch((e: Error) => toast(e.message || 'No draft'))
  }, [room.id])
  // The thread open beside the chat (?thread=<root>), or a new one.
  const search = useSearch()
  const linked = Number(new URLSearchParams(search).get('thread'))
  // ?details=1 (the list's menu) opens Chat details.
  useEffect(() => {
    if (search.includes('details=')) {
      setDetails(true)
      navigate(`/talk/r/${room.id}`, true)
    }
  }, [search, room.id])
  const [making, setMaking] = useState(false)
  const thread: number | 'new' | null = making ? 'new' : linked || null
  const openThreadAt = useCallback((root: number) => {
    setMaking(false)
    navigate(`/talk/r/${room.id}?thread=${root}`)
  }, [room.id])
  const closeThreadPanel = () => {
    setMaking(false)
    if (linked) navigate(`/talk/r/${room.id}`, true)
  }
  // What a card or the + menu opened over the chat (opening.tsx); drawn
  // here, outside every message (openctx.ts says why).
  const [opened, setOpened] = useState<Opening | null>(null)
  const openCard = useCallback((card: Card) => setOpened({ card }), [])
  const closeOpened = useCallback(() => setOpened(null), [])
  // The + menu and the send button's menu, by where they were opened.
  const [plus, setPlus] = useState<DOMRect | null>(null)
  const [later, setLater] = useState<{ anchor: DOMRect; text: string } | null>(null)
  const [scheduled, setScheduled] = useState(false)
  // The smart picker: open, or open at AI image (the picture chip).
  const [picker, setPicker] = useState<boolean | 'image'>(false)
  // An AI picture being made for this chat (making.ts), shown as a chip.
  const picture = usePicture(room.id)
  const gifs = () => composer.current && setMedia({ anchor: composer.current.getBoundingClientRect(), tab: 'gifs' })
  const [picking, setPicking] = useState<Picking | null>(null)
  const [media, setMedia] = useState<Media | null>(null)
  const composer = useRef<HTMLTextAreaElement>(null)
  // Stable, so a message row's props stay equal and it does not redraw.
  const onMore = useCallback((seq: number, anchor: DOMRect) => setPicking({ seq, anchor }), [])
  useEffect(() => {
    void openRoom(room.id)
    return () => closeRoom(room.id)
  }, [room.id])
  // Files dropped on the chat or pasted into the composer go as Upload
  // from device does (attach.ts, fetched then); a folder cannot.
  const zone = useFileDrop((dt) => {
    const dropped = captureDrop(dt)
    if (dropped.length) void loadAttachments().then((a) => a.sendDropped(room.id, dropped))
  })
  return (
    <OpenCard.Provider value={openCard}>
    <div className="talk-room" {...zone.area}>
      {zone.over !== null && <Suspense fallback={null}><DropOverlay text="Attach" /></Suspense>}
      <header className="talk-room-head" data-ring-above>
        <span className="only-phone"><IconButton icon="chevronLeft" label="Back to chats" className="icon-btn talk-back" onClick={() => goBack('/talk')} /></span>
        {/* The name opens the details too, as a phone's chat apps do (the
            info button is the keyboard's way). */}
        <div className="talk-room-who" onPointerEnter={warm(loadPanels)} onClick={() => setDetails(true)}>
          <RoomAvatar r={room} size={40} />
          <span className="talk-room-title">
            <h1>{roomName(room)}{room.standard && <span className="talk-kind-mark" title="Standard"><Icon name="lockOpen" size={16} label="Standard" /></span>}</h1>
            <span className="talk-room-sub">{presenceLine(room)}</span>
          </span>
        </div>
        {room.copilot && <span className="talk-copilot-mark" title="Copilot is in this chat"><Badge tone="accent"><Icon name="sparkles" size={14} />Copilot</Badge></span>}
        {calls && room.kind !== 'self' && !room.call && <span className="talk-call-pill">
          <IconButton icon="video" label="Video call" {...warmOn(loadCall)} onClick={() => void loadCall().then((c) => c.startCall(room.id, true))} />
          <IconButton icon="phone" label="Call" {...warmOn(loadCall)} onClick={() => void loadCall().then((c) => c.startCall(room.id, false))} />
        </span>}
        <IconButton icon="search" label="Find in chat" aria-pressed={finding !== null} className="icon-btn hide-phone" onClick={() => setFinding(finding === null ? '' : null)} />
        <IconButton icon={room.favourite ? 'starFilled' : 'star'} label={room.favourite ? 'Remove from favourites' : 'Add to favourites'} aria-pressed={room.favourite}
          className={`icon-btn hide-phone talk-fav${room.favourite ? ' on' : ''}`} onClick={() => void loadPanels().then((p) => p.setFavourite(room.id, !room.favourite))} />
        <IconButton icon="info" label="Chat details" aria-pressed={details} {...warmOn(loadPanels)} onClick={() => setDetails(!details)} />
      </header>
      {finding !== null && (
        <div className="talk-find" data-ring-above>
          <div className="search-field">
            <Icon name="search" size={18} />
            <input type="search" autoFocus placeholder="Find in chat" aria-label="Find in chat" value={finding} onChange={(e) => setFinding(e.target.value)}
              onKeyDown={(e) => e.key === 'Escape' && setFinding(null)} />
          </div>
        </div>
      )}
      {calls && room.call && <Suspense fallback={null}><CallStrip room={room} me={me} /></Suspense>}
      <Suspense fallback={null}><PinBar room={room.id} pinned={!!room.pinned} onPinned={setPinnedSeqs} /></Suspense>
      <Messages room={room} me={me} pinned={pinnedSeqs} msgs={msgs.messages} through={thread ? 0 : msgs.maxSeq} calls={msgs.calls} reacts={msgs.reacts} more={msgs.more} loading={msgs.loading} onMore={onMore}
        onThread={openThreadAt} onQuote={onQuote} find={finding ?? ''}
        onDraft={copilot && room.standard && room.copilot ? onDraft : undefined} />
      {room.waiting && <div className="talk-waiting" role="status">Waiting for a member to share the keys</div>}
      {room.scheduled > 0 && (
        <button type="button" className="talk-scheduled-bar" {...warmOn(loadLater)} onClick={() => setScheduled(true)}>
          <Icon name="scheduled" size={16} />{room.scheduled === 1 ? '1 scheduled message' : `${room.scheduled} scheduled messages`}
        </button>
      )}
      {picture && (
        <button type="button" className="talk-scheduled-bar talk-picture-chip" onClick={() => setPicker('image')}>
          {picture.state === 'making' ? <span className="talk-chip-spin" aria-hidden /> : <Icon name="sparkles" size={16} />}
          {picture.state === 'making' ? 'Making picture' : picture.state === 'made' ? 'Picture ready' : 'Picture not made'}
        </button>
      )}
      <Composer room={room} field={composer} onEmoji={(anchor) => setPicking({ anchor })} onMedia={setMedia} copilot={copilot} quote={quote} onQuoteDone={() => setQuote(null)}
        onPlus={setPlus} onLater={(anchor, text) => setLater({ anchor, text })} onPicker={() => setPicker(true)} />
      {plus && <Suspense fallback={null}><PlusMenu anchor={plus} room={room} onClose={() => setPlus(null)} onOpen={setOpened} onThread={() => setMaking(true)} onGifs={gifs} /></Suspense>}
      {picker && <Suspense fallback={null}><SmartPicker room={room} start={picker === 'image' ? 'image' : undefined} onClose={() => setPicker(false)} onGifs={gifs}
        commandField={room.standard ? composer : undefined} /></Suspense>}
      {later && (
        <Suspense fallback={null}>
          <SendLater {...later} room={room} onClose={() => setLater(null)}
            field={composer} onList={() => setScheduled(true)} />
        </Suspense>
      )}
      {scheduled && <Suspense fallback={null}><ScheduledPanel room={room} onClose={() => setScheduled(false)} /></Suspense>}
      {thread && <Suspense fallback={null}><ThreadPanel key={thread} room={room} me={me} root={thread} copilot={copilot} onClose={closeThreadPanel} onOpen={openThreadAt} /></Suspense>}
      {media && (
        <Suspense fallback={null}>
          <MediaPicker room={room.id} {...media} onClose={() => setMedia(null)} />
        </Suspense>
      )}
      {picking && (
        <Suspense fallback={null}>
          <EmojiHost {...picking} room={room.id} me={me} reacts={picking.seq ? msgs.reacts.get(picking.seq) : undefined}
            composer={composer} onClose={() => setPicking(null)} />
        </Suspense>
      )}
      {details && <Suspense fallback={null}><Details room={room} me={me} copilot={copilot} onClose={() => setDetails(false)} /></Suspense>}
      {opened && <Suspense fallback={null}><Opened what={opened} onClose={closeOpened} /></Suspense>}
    </div>
    </OpenCard.Provider>
  )
}

const GROUP_GAP = 5 * 60_000

// Messages draws the room's messages, newest at the foot. The scroller is
// reversed (column-reverse), so the newest stay in view as they come and
// an older page added above moves nothing; each row's size is kept by the
// browser once drawn (content-visibility), so long histories scroll at
// full speed.
function Messages({ room, me, msgs, through, calls, reacts, more, loading, onMore, onThread, onQuote, find, onDraft, pinned }: {
  room: Room; me: number; msgs: Msg[]; through: number; calls: Map<number, Call>; reacts: Map<number, Reaction[]>; more: boolean; loading: boolean; onMore: (seq: number, at: DOMRect) => void
  onThread?: (root: number) => void; onQuote: (q: Quote) => void; find: string; onDraft?: (seq: number) => void
  // pinned: the chat's pinned messages.
  pinned?: Set<number>
}) {
  // On a touch screen a tap on a message shows its reaction button (no
  // hover there); one message at a time.
  const [active, setActive] = useState(0)
  const top = useRef<HTMLDivElement>(null)
  const box = useRef<HTMLDivElement>(null)
  const inner = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const el = top.current
    if (!el || !more) return
    // Embedded, the messages do not scroll on their own (the panel they
    // are in does, talk.css): older ones load as the panel brings the top
    // into view.
    const io = new IntersectionObserver((es) => es.some((e) => e.isIntersecting) && void older(room.id), { root: box.current, rootMargin: '400px 0px 0px 0px' })
    io.observe(el)
    return () => io.disconnect()
  }, [room.id, more, msgs.length])
  // A message of one's own brings the view back to the foot.
  const last = msgs[msgs.length - 1]
  useLayoutEffect(() => {
    if (last && last.sender === me && box.current) box.current.scrollTop = 0
  }, [last, me])
  // Runs of one sender's messages (first: the run's first, last: its
  // last, which carries the avatar), days apart, and pictures sent one
  // after another in one run drawn as one grid (on the first's row).
  const rows = useMemo(() => {
    const out: Array<{ m: Msg; first: boolean; last: boolean; day: string | null; grid?: Msg[] }> = []
    const words = find.trim().toLowerCase()
    let prev: Msg | undefined
    for (const m of msgs) {
      if (words && ![plainText(m.text), m.rich?.file?.name, m.rich?.card?.title].some((text) => text?.toLowerCase().includes(words))) continue
      const d = new Date(m.at)
      const day = !prev || new Date(prev.at).toDateString() !== d.toDateString() ? dayLabel(d) : null
      const first = !!day || !prev || prev.sender !== m.sender || !!prev.notice || d.getTime() - new Date(prev.at).getTime() > GROUP_GAP
      const before = out[out.length - 1]
      if (!first && before && picOnly(m) && picOnly(before.m) && !before.m.pending && !m.pending) {
        // These rows belong to this pass. Append each picture once.
        before.grid ??= []
        before.grid.push(m)
      } else {
        if (before && first) before.last = true
        out.push({ m, first, last: false, day })
      }
      prev = m
    }
    if (out.length) out[out.length - 1].last = true
    return out
  }, [msgs, find])
  // Away from the foot, the message being read stays where it is whatever
  // changes below or above it (anchor.ts).
  useReadingPlace(box, inner, [rows, reacts, calls])
  // A first page with pictures waits for the media's chunk (useRich), so
  // it is drawn once, at its size; later rows never wait.
  // The same for a first page with Markdown and its renderer (text.tsx).
  const [needRich, needMd] = useMemo(() => [msgs.some((m) => !!m.rich), msgs.some((m) => hasMarks(m.text))], [msgs])
  const richIn = useRich(needRich)
  const drawn = useRef(false)
  const mdIn = useMarkdown(needMd)
  const hold = ((needRich && !richIn) || (needMd && !mdIn)) && !drawn.current
  if (msgs.length && !hold) drawn.current = true
  const edge = useRef<HTMLDivElement>(null)
  // Never infer a read from a fetched page, a placeholder, or a filter.
  // The last sequence also includes edits and reactions folded into rows.
  const seen = !hold && !find && !room.waiting && (room.unreadMark || through > room.readSeq) &&
    (last ? last.ok && !last.pending : !loading && !more) ? through : 0
  useEffect(() => {
    if (seen && edge.current) return watchRead(room.id, seen, edge.current)
  }, [room.id, seen])
  // Others' messages carry their avatar in a group (not in a direct chat,
  // where the header says who).
  const avatars = room.kind !== 'direct' && room.kind !== 'self'
  const peerRead = room.kind === 'direct' ? room.peerRead ?? 0 : 0
  const names = useNames(room)
  // Who asked the Copilot for an answer (its message is sent by their
  // device), as its line says.
  const askedBy = (m: Msg) => (m.sender === me ? 'you' : room.kind !== 'direct' ? names.get(m.sender) ?? '' : roomName(room))
  return (
    <div ref={box} className="talk-messages" role="log" aria-label="Messages" aria-live="polite">
      <div ref={inner} className="talk-messages-inner">
        <div ref={top} className="talk-top">{loading && msgs.length > 0 && <Loading />}</div>
        {((loading && !msgs.length) || hold) && <MessagesSkeleton />}
        {/* An empty chat's picture and name: not in a panel, which has its own title. */}
        {!loading && !msgs.length && !find && <div className="talk-start"><RoomAvatar r={room} size={64} /><strong>{roomName(room)}</strong></div>}
        {!hold && rows.map(({ m, first, last, day, grid }) => (
          <MessageRow key={rowKey(m)} m={m} mine={m.sender === me} first={first} last={last} day={day} grid={grid}
            name={m.sender <= 0 ? m.botName || m.from || '' : m.bot || m.notice ? askedBy(m) : room.kind !== 'direct' ? names.get(m.sender) ?? '' : ''}
            reacts={m.seq ? reacts.get(m.seq) : undefined} me={me} room={room.id} active={active === m.seq} setActive={setActive} onMore={onMore}
            call={m.notice === 'call' ? calls.get(m.seq) : undefined} onThread={onThread} onQuote={onQuote} avatar={avatars}
            read={m.sender === me && !!m.seq && peerRead >= m.seq} from={room.kind === 'direct' && m.sender !== me ? roomName(room) : undefined}
            onDraft={m.sender !== me ? onDraft : undefined} pinned={pinned && pinned.has(m.seq)} />
        ))}
        <div ref={edge} className="talk-read-edge" aria-hidden />
      </div>
    </div>
  )
}

// rowKey keeps one row per message from its pending copy to the one the
// server numbered: the client id it was sealed with is in both. A new key
// on delivery drew the row again from nothing (and a long message's line
// was laid out twice: the chat jumped by its height and back).
export const rowKey = (m: Msg) => (m.client ? `c${m.client}` : `s${m.seq}`)

// picOnly: a message that is only a picture (no words), which a run of
// them draws as one grid.
const picOnly = (m: Msg) => !!m.rich?.pic && !m.rich.sticker && !m.rich.xkcd && !m.text && !m.reply && !m.thread

// dayLabel is a day separator's words: Today, Yesterday, a weekday this
// week, the date before.
function dayLabel(d: Date): string {
  const now = new Date()
  const days = Math.round((new Date(now.toDateString()).getTime() - new Date(d.toDateString()).getTime()) / 86_400_000)
  if (days === 0) return 'Today'
  if (days === 1) return 'Yesterday'
  if (days < 7) return d.toLocaleDateString([], { weekday: 'long' })
  return d.toLocaleDateString([], { weekday: 'long', day: 'numeric', month: 'long', year: d.getFullYear() === now.getFullYear() ? undefined : 'numeric' })
}

// MessagesSkeleton stands for a chat's first page while it loads.
function MessagesSkeleton() {
  return (
    <div className="talk-msg-skeleton" aria-busy="true" aria-label="Loading">
      {[60, 40, 72, 30, 55].map((w, i) => <span key={i} className={`talk-sk talk-sk-bubble${i % 2 ? ' mine' : ''}`} style={{ width: `${w}%` }} />)}
    </div>
  )
}

// Quote is the message a reply quotes: its number, who wrote it and the
// start of its words (all sealed inside the reply).
export type Quote = { seq: number; from: string; text: string }

// useNames gives the display names of a group's members, for the names
// above their messages.
export function useNames(room: Room): Map<number, string> {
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
// another message, typing or a new message leave it as it is.
// onThread: replying in a thread from this message is offered (the
// chat's own messages, never inside a thread).
// last: the run's last message, which carries the sender's avatar (with
// avatar, in a group); grid: pictures sent right after this one, drawn
// with it; read: the other person of a direct chat has read it; onQuote:
// a reply quoting it is offered.
export const MessageRow = memo(function MessageRow({ m, mine, first, last = true, day, name, reacts, me, room, active, setActive, onMore, call, onThread, onQuote, avatar, read, grid, from, onDraft, pinned }: {
  m: Msg; mine: boolean; first: boolean; last?: boolean; day: string | null; name: string
  reacts?: Reaction[]; me: number; room: number; active: boolean; setActive: (seq: number) => void; onMore: (seq: number, at: DOMRect) => void
  call?: Call; onThread?: (root: number) => void; onQuote?: (q: Quote) => void; avatar?: boolean; read?: boolean; grid?: Msg[]
  // from: the writer's name where the row shows none (a direct chat's), for a quote.
  from?: string
  // onDraft: the Copilot may draft a reply to it (a Standard room's).
  onDraft?: (seq: number) => void
  // pinned: pinned in the chat (undefined where nothing is pinned: no Pin).
  pinned?: boolean
}) {
  const time = new Date(m.at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  const canReact = !!m.seq && !m.pending && m.ok
  // The React button is drawn only for the message under the mouse or in
  // focus (or tapped on a touch screen), not for every message: a page of
  // fifty draws fifty fewer buttons. The message itself takes the focus,
  // so the keyboard reaches it.
  const [hot, setHot] = useState(false)
  // Swiping a message to the right on a touch screen replies quoting it.
  // card: a link's preview, drawn under the words (the apps' order).
  const card = m.rich?.preview
  const media = m.rich && <RichSlot room={room} rich={m.rich} />
  const quoteIt = () => onQuote?.({ seq: m.seq, from: mine ? 'You' : m.botName || name || from || 'Message', text: plainText(m.text || (m.rich ? 'Attachment' : '')).slice(0, 140) })
  const swipe = useSwipeReply(canReact && !!onQuote && m.bot !== 'copilot' ? quoteIt : undefined)
  // byServer: written by the server in a Standard room (the Copilot, a
  // bot, a command's output; sender 0), named by the message itself.
  const byServer = m.sender === 0 && !!m.bot
  // Holding a message (a right click with a mouse) shows its actions, on
  // anyone's message, as a tap does.
  const hold = useHold(canReact ? () => setActive(m.seq) : undefined)
  const separator = day && <div className="talk-day" role="separator"><span>{day}</span></div>
  if (m.notice) {
    // A line about the room: who let the Copilot in or sent it out.
    const who = name === 'you' ? 'You' : name
    return (
      <>
        {separator}
        {m.notice === 'copilot' && <div className="talk-notice" role="note" data-anchor><Icon name="sparkles" size={14} />{`${who} turned Copilot ${m.on ? 'on' : 'off'}`}</div>}
        {byServer && m.text && <div className="talk-notice" role="note" data-anchor><Icon name="bot" size={14} />{m.text}</div>}
        {/* The line's chunk loads with the first call in a chat: until
            then the same line without its state, so nothing moves. */}
        {m.notice === 'call' && (
          <Suspense fallback={<div className="talk-notice talk-call-line" role="note" data-anchor><Icon name={m.video ? 'video' : 'phone'} size={14} />{m.video ? 'Video call' : 'Call'}</div>}>
            <CallLine m={m} call={call} mine={mine} me={me} />
          </Suspense>
        )}
      </>
    )
  }
  const showAvatar = !!avatar && !mine && m.bot !== 'copilot' && !byServer
  // The Copilot's answer stands on the left, named as the Copilot's and,
  // in an Encrypted room, asked by whoever's device sent it; a Standard
  // room's server-written messages (byServer) the same, named as sent.
  const bot = m.bot === 'copilot' || byServer
  // A poll's votes are counted in it, not in the row of reactions.
  const shownReacts = m.poll ? reacts?.filter((r) => !isVote(r.emoji)) : reacts
  const side = mine && !bot
  // A tap on the bubble shows its actions or puts them away. On a message
  // that has none (canReact false) the tap only puts away another's: the
  // row draws Actions only where canReact.
  return (
    <>
      {separator}
      <div className={`talk-msg${side ? ' mine' : ''}${first || bot ? ' first' : ''}${last ? ' last' : ''}${m.pending ? ' pending' : ''}${active ? ' active' : ''}${bot ? ' bot' : ''}${showAvatar ? ' with-av' : ''}`} data-seq={m.seq || undefined} data-anchor
        tabIndex={canReact ? 0 : undefined} onPointerEnter={(e) => e.pointerType === 'mouse' && setHot(true)} onPointerLeave={() => setHot(false)}
        onFocus={() => setHot(true)} onBlur={(e) => !e.currentTarget.contains(e.relatedTarget) && setHot(false)}>
        {byServer ? <BotName m={m} name={name} />
          : bot ? <div className="talk-msg-name"><Icon name="sparkles" size={14} />Copilot<span className="talk-asked">{`asked by ${name}`}</span></div>
          : first && !mine && (name || avatar) && <div className="talk-msg-name">{name || '\u00a0'}{m.guest && <span className="talk-asked">Guest</span>}</div>}
        <div className="talk-msg-line" ref={swipe.ref} {...swipe.handlers} {...hold}>
          {swipe.ready && <span className="talk-swipe-mark" aria-hidden><Icon name="reply" size={18} /></span>}
          {showAvatar && last && <span className="talk-msg-av" aria-hidden><Avatar name={name || '?'} size={28} /></span>}
          <div className={`talk-bubble${grid ? ' talk-bubble-grid' : ''}`} onClick={(e) => !(e.target as Element).closest('a,button') && touched && setActive(active ? 0 : m.seq)}>
            {m.fwd && <RichSlot room={room} rich={{ fwdBy: m.fwd }} />}
            {m.title && <strong className="talk-msg-title">{m.title}</strong>}
            {m.reply && (
              <button type="button" className="talk-quote" onClick={() => document.querySelector(`.talk-messages [data-seq="${m.reply!.seq}"]`)?.scrollIntoView({ block: 'center', behavior: 'smooth' })}>
                <span className="talk-quote-from">{m.reply.from}</span><span className="talk-quote-text">{m.reply.text}</span>
              </button>
            )}
            {grid ? (
              <span className={`talk-grid n${Math.min(grid.length + 1, 4)}`}>
                {[m, ...grid].map((g) => <RichSlot key={rowKey(g)} room={room} rich={g.rich!} />)}
              </span>
            ) : !card && media}
            {!m.ok ? <span className="talk-unreadable">This message could not be opened</span>
              : m.poll ? <Poll m={m} reacts={reacts} me={me} room={room} />
              : m.refused ? <span className="talk-unreadable">{m.text}</span> : m.text && <MessageText text={m.text} />}
            {card && media}
            {m.thread && m.thread.replies > 0 && onThread && (
              <button type="button" className={`talk-thread-chip${m.thread.unread ? ' unread' : ''}`} {...warmOn(loadThread)} onClick={() => onThread(m.seq)}>
                <Icon name="comment" size={16} />{m.thread.replies} {m.thread.replies === 1 ? 'reply' : 'replies'}
                {m.thread.unread > 0 && <span className="talk-unread" aria-label={`${m.thread.unread} unread`}>{m.thread.unread}</span>}
              </button>
            )}
            <span className="talk-msg-meta">
              {m.failed ? <><span className="talk-failed" title={m.failed}>Not sent</span>{!bot && <button className="talk-retry" onClick={() => retry(room, m.client, m.ref)}>Retry</button>}</>
                : m.pending ? (bot && !m.text ? 'Writing' : 'Sending') : <>{m.edited && <span>edited</span>}{time}{mine && !bot && <span className={`talk-tick${read ? ' read' : ''}`} role="img" aria-label={read ? 'Read' : 'Sent'}><Icon name={read ? 'checkAll' : 'check'} size={14} /></span>}</>}
            </span>
          </div>
          {canReact && (hot || active) && (
            <Suspense fallback={null}>
              <Actions m={m} me={me} room={room} pinned={pinned} setActive={setActive} onMore={onMore} onQuote={onQuote && quoteIt} onThread={onThread} onDraft={onDraft} />
            </Suspense>
          )}
        </div>
        {!!shownReacts?.length && (
          <Suspense fallback={<div className="talk-reacts" aria-hidden><span className="talk-react" /></div>}>
            <Reactions room={room} seq={m.seq} viewer={me} reactions={shownReacts} />
          </Suspense>
        )}
      </div>
    </>
  )
})

// isCommand says whether a message is a command: "/word" at its start
// ("/xkcd" is the picker's, not the server's).
function isCommand(text: string): boolean {
  const m = /^\s*\/([a-z]+)(\s|$)/i.exec(text)
  return !!m && m[1].toLowerCase() !== 'xkcd'
}

// Composer is where a message is written. The field is not React state:
// typing redraws nothing outside it, and only an empty field changing to
// a written one (or back) redraws the send button.
// thread: the composer of a thread's panel (its messages are replies);
// onPlus opens the + menu, onLater the send button's menu with the text
// written.
export function Composer({ room, field: ref, onEmoji, onMedia, copilot, thread = 0, onPlus, onLater, onPicker, quote, onQuoteDone }: {
  room: Room; field: RefObject<HTMLTextAreaElement | null>; onEmoji: (at: DOMRect) => void; onMedia?: (m: Media) => void; copilot: boolean
  thread?: number; onPlus?: (at: DOMRect) => void; onLater?: (at: DOMRect, text: string) => void; onPicker?: () => void
  quote?: Quote | null; onQuoteDone?: () => void
}) {
  const [has, setHas] = useState(false)
  const [recording, setRecording] = useState(false)
  // A state worth saying: "@Copilot" in a chat the Copilot is not in
  // sends nothing (not even to the Copilot) and keeps the text.
  const [note, setNote] = useState('')
  // The formatting bar (loadFormat), shown or not as last chosen on
  // this device.
  const [bar, setBar] = useState(() => !!localStorage[FORMAT])
  const coarse = typeof matchMedia === 'function' && matchMedia('(pointer: coarse)').matches
  const grow = () => {
    const el = ref.current
    if (!el) return
    el.style.height = 'auto'
    el.style.height = `${Math.min(el.scrollHeight, 200)}px`
  }
  const submit = () => {
    const el = ref.current
    if (!el?.value.trim()) return
    const text = el.value
    const clear = () => {
      el.value = ''
      setHas(false)
      grow()
    }
    // A command in a Standard chat goes to its route, never into the
    // chat (bots/commands.ts); refused, its text comes back to fix.
    if (room.standard && isCommand(text)) {
      clear()
      void import('./bots/run').then((r) => r.runCommand(room.id, text, thread, el))
      return
    }
    // "/xkcd words" (or a number) opens the xkcd picker with them.
    const x = /^\s*\/xkcd\b\s*(.*)$/is.exec(text)
    if (x && onMedia) {
      clear()
      onMedia({ anchor: el.getBoundingClientRect(), tab: 'xkcd', query: x[1].trim() })
      return
    }
    if (asksCopilot(text) && !room.copilot) {
      setNote(copilot ? 'Copilot is off in this chat' : 'Copilot is not available')
      return
    }
    setNote('')
    clear()
    void send(room.id, text, quote ? { reply: quote } : {}, undefined, thread)
    onQuoteDone?.()
  }
  const onKey = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    // On a computer Enter sends and Shift+Enter is a new line; on a touch
    // screen Enter is a new line and the button sends.
    if (e.key === 'Enter' && !e.shiftKey && !coarse && !e.nativeEvent.isComposing) {
      e.preventDefault()
      submit()
    }
  }
  if (recording) return <Suspense fallback={null}><Recorder room={room.id} thread={thread} onDone={() => setRecording(false)} /></Suspense>
  return (
    <>
    {note && <div className="talk-note" role="status">{note}</div>}
    <form className="talk-composer" onSubmit={(e) => (e.preventDefault(), submit())}>
      {quote && (
        <div className="talk-quote-bar">
          <span className="talk-quote"><span className="talk-quote-from">{quote.from}</span><span className="talk-quote-text">{quote.text}</span></span>
          <IconButton icon="x" label="Cancel reply" type="button" onClick={onQuoteDone} />
        </div>
      )}
      {bar && <Suspense fallback={null}><FormatBar field={ref} /></Suspense>}
      <div className="talk-compose-row">
      {onPlus && <IconButton icon="plus" label="Add" type="button" aria-haspopup="menu" className="icon-btn talk-plus" {...warmOn(loadPlus)} onClick={(e) => onPlus(e.currentTarget.getBoundingClientRect())} />}
      <div className="talk-compose-box">
      <textarea ref={ref} rows={1} aria-label="Message" placeholder={thread ? 'Reply' : 'Message'} onKeyDown={onKey}
        onPaste={(e) => {
          // Files on the clipboard (a screenshot, files copied) are sent.
          const files = Array.from(e.clipboardData.files)
          if (!files.length) return
          e.preventDefault()
          void loadAttachments().then((a) => a.sendDeviceFiles(room.id, files, thread))
        }}
        onFocus={(e) => {
          // The field in use: its shortcuts and its reading of pasted
          // formatting come now (loadFormat, attach).
          void loadFormat().then((f) => f.attach(e.target, room, thread), () => {})
        }}
        onInput={(e) => {
          // "/" alone opens the smart picker.
          if (onPicker && e.currentTarget.value === '/') {
            e.currentTarget.value = ''
            onPicker()
            return
          }
          const v = !!e.currentTarget.value.trim()
          setHas(v)
          if (v) typing(room.id)
          grow()
        }} />
        {onLater && has && <IconButton icon="sendLater" label="Send later" type="button" aria-haspopup="menu" className="icon-btn talk-send-more"
          {...warmOn(loadLater)} onClick={(e) => ref.current && onLater(e.currentTarget.getBoundingClientRect(), ref.current.value)} />}
        <IconButton icon="text" label="Formatting" type="button" aria-pressed={bar}
          onClick={() => setBar(!!(localStorage[FORMAT] = bar ? '' : 1))} />
        <IconButton icon="emoji" label="Emoji" type="button" {...warmOn(loadPicker)} onClick={(e) => onEmoji(e.currentTarget.getBoundingClientRect())} />
        {onMedia && <IconButton icon="gif" label="GIFs and stickers" type="button" {...warmOn(loadMedia)} onClick={(e) => onMedia({ anchor: e.currentTarget.getBoundingClientRect(), tab: 'gifs' })} />}
      </div>
      {!has && typeof MediaRecorder !== 'undefined' ? (
        <IconButton icon="mic" label="Record voice message" type="button" className="icon-btn talk-round" {...warmOn(loadVoice)} onClick={() => setRecording(true)} />
      ) : <IconButton icon="send" label="Send" type="submit" disabled={!has} className="icon-btn talk-round talk-send" />}
      </div>
    </form>
    </>
  )
}
