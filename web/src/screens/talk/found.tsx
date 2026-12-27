// What stands over the chat list, when there is any: who asks to chat from
// another server (far.tsx), or the list's message matches: what the server finds for the list's
// search in the person's Standard chats. Its own chunk, fetched when the
// person first types in Search chats or somebody asks.
import { useEffect, useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { Link } from '../../lib/router'
import Asking from './far'
import { useTalk } from './store'
import { shortTime } from './Talk'

export default function OverChats({ q }: { q: string }) {
  const { asking } = useTalk()
  return q ? <FoundMessages q={q} /> : <Asking asking={asking} />
}

// FoundMessages is what the server finds for the list's search in the
// person's Standard chats (asked after a pause), over the chats whose
// names match; each opens its chat (or thread). Encrypted chats are only
// searched on the device, inside a chat.
function FoundMessages({ q }: { q: string }) {
  const [found, setFound] = useState<Schemas['TalkFound'][]>([])
  useEffect(() => {
    let live = true
    const h = setTimeout(() => {
      void api<Schemas['TalkSearchOutputBody']>('GET', `/talk/search?q=${encodeURIComponent(q)}&limit=8`).then((r) => live && setFound(r.found ?? [])).catch(() => live && setFound([]))
    }, 250)
    return () => {
      live = false
      clearTimeout(h)
    }
  }, [q])
  // Never the server's words for a chat this device knows as Encrypted.
  const { rooms } = useTalk()
  const shown = found.filter((f) => !rooms.some((r) => r.id === f.room && !r.standard))
  if (!shown.length) return null
  return (
    <div className="talk-found-msgs" role="list" aria-label="Messages">
      <h3 className="talk-found-h">Messages</h3>
      {shown.map((f) => (
        <Link key={`${f.room}:${f.seq}`} href={`/talk/r/${f.room}${f.thread ? `?thread=${f.thread}` : ''}`} role="listitem" className="talk-found-msg">
          <span className="talk-row-top"><span className="talk-row-name">{f.roomName || 'Chat'}</span><time className="talk-row-time" dateTime={f.at}>{shortTime(f.at)}</time></span>
          <span className="talk-found-snip">{f.snippet.split(/(<<.*?>>)/s).map((p, i) => (p.startsWith('<<') && p.endsWith('>>') ? <mark key={i}>{p.slice(2, -2)}</mark> : p))}</span>
        </Link>
      ))}
    </div>
  )
}
