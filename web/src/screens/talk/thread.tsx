// Threads on screen (docs/plans/talk.md, "Threads and send later"): the
// thread panel beside the chat (a root, its replies, a composer for
// replies; or a new thread's title and first message), and the Threads
// view, the threads the person is in with their unread replies. Their own
// chunk: nothing here draws with the chat.
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { goBack, navigate } from '../../lib/router'
import { useTitle } from '../../lib/title'
import { Icon } from '../../ui/icons'
import { AppSidebar } from '../../ui/layout'
import { Button, Empty, ErrorText, IconButton, Loading, useAction } from '../../ui/ui'
import { call } from './crypt'
import { closeThread, lineOf, send, useRoomMessages, type Msg, type Room } from './store'
import { openThread, useThread } from './threadload'
import { Composer, MessageRow, RoomAvatar, roomName, rowKey, shortTime, useNames } from './Talk'
import plainText from './md/plain'
import './thread.css'

const EmojiHost = lazy(() => import('./reacting'))
const loadLater = () => import('./later-ui')
const SendLater = lazy(() => loadLater().then((m) => ({ default: m.SendLater })))

// ThreadPanel is one thread beside its chat: root, replies, composer; or,
// with root "new", a new thread (a title and the first message).
export function ThreadPanel({ room, me, root, copilot, onClose, onOpen }: {
  room: Room; me: number; root: number | 'new'; copilot: boolean; onClose: () => void; onOpen: (root: number) => void
}) {
  if (root === 'new') return <NewThread room={room} onClose={onClose} onOpen={onOpen} />
  return <OpenThread room={room} me={me} root={root} copilot={copilot} onClose={onClose} />
}

// NewThread starts a thread: its title and first message are the root.
function NewThread({ room, onClose, onOpen }: { room: Room; onClose: () => void; onOpen: (root: number) => void }) {
  const [title, setTitle] = useState('')
  const [text, setText] = useState('')
  const act = useAction(async () => {
    const seq = await send(room.id, text, { title: title.trim() })
    // With no connection it waits in the chat.
    if (seq) onOpen(seq)
    else onClose()
  })
  return (
    <AppSidebar label="New thread" title="New thread" onClose={onClose}>
      <form className="stack talk-thread-new" onSubmit={(e) => (e.preventDefault(), void act.run())}>
        <input className="talk-name-field" autoFocus aria-label="Thread title" placeholder="Thread title" maxLength={200} value={title} onChange={(e) => setTitle(e.target.value)} />
        <textarea className="talk-thread-first" aria-label="Message" placeholder="Message" rows={4} value={text} onChange={(e) => setText(e.target.value)} />
        <ErrorText error={act.error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={act.busy} disabled={!title.trim() || !text.trim()}>Create</Button>
        </div>
      </form>
    </AppSidebar>
  )
}

const GROUP_GAP = 5 * 60_000

// OpenThread shows a thread and takes replies.
function OpenThread({ room, me, root, copilot, onClose }: { room: Room; me: number; root: number; copilot: boolean; onClose: () => void }) {
  const t = useThread(room.id, root)
  const { reacts } = useRoomMessages(room.id)
  const names = useNames(room)
  const [active, setActive] = useState(0)
  const [picking, setPicking] = useState<{ anchor: DOMRect; seq?: number } | null>(null)
  const [later, setLater] = useState<{ anchor: DOMRect; text: string } | null>(null)
  const field = useRef<HTMLTextAreaElement>(null)
  const box = useRef<HTMLDivElement>(null)
  const onMore = useCallback((seq: number, anchor: DOMRect) => setPicking({ seq, anchor }), [])
  useEffect(() => {
    void openThread(room.id, root)
    return () => closeThread(room.id, root)
  }, [room.id, root])
  // A reply of one's own (or the first ones drawn) brings the view to the
  // end. been: it was there with replies.
  const been = useRef(false)
  const last = t.messages[t.messages.length - 1]
  useEffect(() => {
    if (box.current && (!last || last.sender === me || !been.current)) box.current.scrollTop = box.current.scrollHeight
    if (last && t.root) been.current = true
  }, [last, me, t.root, t.version])
  const nameOf = (m: Msg) => (room.kind !== 'direct' ? names[m.sender] ?? '' : m.sender === me ? '' : roomName(room))
  const rows = useMemo(() => {
    let prev: Msg | undefined
    return t.messages.map((m) => {
      const first = !prev || prev.sender !== m.sender || new Date(m.at).getTime() - new Date(prev.at).getTime() > GROUP_GAP
      prev = m
      return { m, first }
    })
  }, [t.messages])
  const title = t.root?.title || 'Thread'
  return (
    <AppSidebar label="Thread" title={title} subtitle={roomName(room)} onClose={onClose}>
      <div className="talk-thread">
        <div ref={box} className="talk-thread-scroll" role="log" aria-label="Thread">
          {t.error ? <div className="error-text" role="alert">{t.error}</div> : !t.root ? <Loading /> : (
            <>
              <MessageRow m={t.root} mine={t.root.sender === me} first day={null} name={nameOf(t.root)}
                reacts={reacts.get(t.root.seq)} me={me} room={room.id} active={active === t.root.seq ? active : 0} setActive={setActive} onMore={onMore} />
              <div className="talk-thread-count" role="separator">
                <span>{t.messages.length === 1 ? '1 reply' : `${t.messages.filter((m) => !m.pending).length} replies`}</span>
              </div>
              {rows.map(({ m, first }) => (
                <MessageRow key={rowKey(m)} m={m} mine={m.sender === me} first={first} day={null} name={nameOf(m)}
                  reacts={m.seq ? reacts.get(m.seq) : undefined} me={me} room={room.id}
                  active={active === m.seq ? active : 0} setActive={setActive} onMore={onMore} />
              ))}
            </>
          )}
        </div>
        {!t.error && <Composer room={room} field={field} thread={root} copilot={copilot} onEmoji={(anchor) => setPicking({ anchor })}
          onLater={(anchor, text) => setLater({ anchor, text })} />}
      </div>
      {picking && (
        <Suspense fallback={null}>
          <EmojiHost anchor={picking.anchor} seq={picking.seq} room={room.id} me={me} reacts={picking.seq ? reacts.get(picking.seq) : undefined}
            composer={field} onClose={() => setPicking(null)} />
        </Suspense>
      )}
      {later && (
        <Suspense fallback={null}>
          <SendLater anchor={later.anchor} room={room} text={later.text} thread={root} onClose={() => setLater(null)}
            field={field} onList={() => setLater(null)} />
        </Suspense>
      )}
    </AppSidebar>
  )
}

type Item = { room: number; root: number; line: string; replies: number; unread: number; lastAt: string }

// ThreadsView lists the threads the person is in, the most recent reply
// first, with their unread replies; a press opens the thread in its chat.
export function ThreadsView({ rooms, ready }: { rooms: Room[]; ready: boolean }) {
  const [items, setItems] = useState<Item[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  // Read again when the counts move (a reply came, a thread was read).
  const unread = rooms.reduce((n, r) => n + r.threadUnread, 0)
  useTitle('Threads - Talk')
  useEffect(() => {
    if (!ready) return
    let live = true
    void (async () => {
      const got = await api<Schemas['TalkMyThreadsOutputBody']>('GET', '/talk/threads')
      if (got.signers.length) await call('signers', { signers: got.signers })
      const opened = got.threads.length ? await call('open', { messages: got.threads.map((t) => ({ ...t.root, room: t.room })) }) : []
      if (!live) return
      setError(null)
      setItems(got.threads.map((t, i) => {
        const p = opened[i]?.ok ? opened[i].payload : undefined
        return { room: t.room, root: t.root.seq, line: (typeof p?.title === 'string' && p.title) || (p ? plainText(lineOf(p)) : 'Message'), replies: t.replies, unread: t.unread, lastAt: t.lastAt }
      }))
    })().catch((e) => live && setError(e))
    return () => {
      live = false
    }
  }, [ready, unread])
  const byId = useMemo(() => new Map(rooms.map((r) => [r.id, r])), [rooms])
  return (
    <div className="talk-room talk-threads">
      <header className="talk-room-head">
        <span className="only-phone"><IconButton icon="back" label="Back to chats" onClick={() => goBack('/talk')} /></span>
        <Icon name="comment" size={24} />
        <div className="talk-room-title"><h1>Threads</h1></div>
      </header>
      {error ? <ErrorText error={error} /> : items === null ? <Loading /> : items.length === 0 ? <Empty icon="comment" text="No threads yet" /> : (
        <div className="talk-threads-list" role="list" aria-label="Threads">
          {items.map((it) => {
            const r = byId.get(it.room)
            return (
              <button key={`${it.room}/${it.root}`} type="button" role="listitem" className={`talk-row${it.unread ? ' unread' : ''}`}
                onClick={() => navigate(`/talk/r/${it.room}?thread=${it.root}`)}>
                {r ? <RoomAvatar r={r} size={40} /> : <Icon name="chat" size={40} />}
                <span className="talk-row-text">
                  <span className="talk-row-top">
                    <span className="talk-row-name">{it.line}</span>
                    <time className="talk-row-time" dateTime={it.lastAt}>{shortTime(it.lastAt)}</time>
                  </span>
                  <span className="talk-row-bottom">
                    <span className="talk-row-line">{`${r ? roomName(r) : ''} · ${it.replies === 1 ? '1 reply' : `${it.replies} replies`}`}</span>
                    {it.unread > 0 && <span className="talk-unread" aria-label={`${it.unread} unread`}>{it.unread}</span>}
                  </span>
                </span>
              </button>
            )
          })}
        </div>
      )}
    </div>
  )
}
