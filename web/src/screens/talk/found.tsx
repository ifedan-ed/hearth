// The chat list's message matches: what the server finds for the list's
// search in the person's Standard chats. Its own chunk, fetched when the
// person first types in Search chats.
import { useEffect, useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { Link } from '../../lib/router'
import { shortTime } from './Talk'

// FoundMessages is what the server finds for the list's search in the
// person's Standard chats (asked after a pause), over the chats whose
// names match; each opens its chat (or thread). Encrypted chats are only
// searched on the device, inside a chat.
export default function FoundMessages({ q }: { q: string }) {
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
  if (!found.length) return null
  return (
    <div className="talk-found-msgs" role="list" aria-label="Messages">
      <h3 className="talk-found-h">Messages</h3>
      {found.map((f) => (
        <Link key={`${f.room}:${f.seq}`} href={`/talk/r/${f.room}${f.thread ? `?thread=${f.thread}` : ''}`} role="listitem" className="talk-found-msg">
          <span className="talk-row-top"><span className="talk-row-name">{f.roomName || 'Chat'}</span><time className="talk-row-time" dateTime={f.at}>{shortTime(f.at)}</time></span>
          <span className="talk-found-snip">{f.snippet.split(/(<<.*?>>)/s).map((p, i) => (p.startsWith('<<') && p.endsWith('>>') ? <mark key={i}>{p.slice(2, -2)}</mark> : p))}</span>
        </Link>
      ))}
    </div>
  )
}
