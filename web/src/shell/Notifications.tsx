// The notifications popover under the header's bell: the list, newest
// first and by pages, with mark-all-read and dismiss. It loads, with its styles, when
// the bell is first opened; the unread count is the shell's (Shell.tsx).
// While open it follows the event stream: a new notification, and what
// was read, dismissed or cleared in another tab or on a phone. When the
// stream was down (the tab slept, Hearth restarted), it reads the list
// again.
import { useEffect, useState } from 'react'
import { api, type Schemas } from '../api/client'
import { on, onCatchUp } from '../lib/events'
import { ago } from '../lib/format'
import { Link } from '../lib/router'
import { PAGE, Pager } from '../ui/pager'
import { Button, IconButton, Loading } from '../ui/ui'
import { applyChange } from './bellChange'
import './notifications.css'

export default function Notifications({ setUnread, close }: { setUnread: (n: number) => void; close: () => void }) {
  const [items, setItems] = useState<Schemas['Notification'][] | null>(null)
  const [more, setMore] = useState(false)
  // The pages by where each begins: after the last of the page before.
  const [starts, setStarts] = useState([0])
  const before = starts[starts.length - 1]
  useEffect(() => {
    const load = () => api<Schemas['NotificationsOutputBody']>('GET', `/notifications?before=${before}`).then((r) => {
      setItems(r.items ?? [])
      setMore((r.items ?? []).length === PAGE)
      setUnread(r.unread)
    })
    void load()
    const offs = [
      on('notification', (n) => { if (!before) setItems((xs) => [n, ...(xs ?? [])]) }),
      on('notifications', (c) => setItems((xs) => xs && applyChange(xs, c, new Date().toISOString()))),
      onCatchUp(() => void load()),
    ]
    return () => offs.forEach((off) => off())
  }, [setUnread, before])
  const readAll = async () => {
    await api('POST', '/notifications/read', {})
    setItems((xs) => xs?.map((x) => ({ ...x, readAt: x.readAt ?? new Date().toISOString() })) ?? null)
    setUnread(0)
  }
  const dismiss = async (id: number) => {
    await api('DELETE', `/notifications/${id}`)
    setItems((xs) => xs?.filter((x) => x.id !== id) ?? null)
  }
  return (
    <div className="popover notes" data-surface="popover" role="dialog" aria-label="Notifications">
      <div className="notes-head">
        <strong>Notifications</strong>
        {items && items.some((x) => !x.readAt) && <Button kind="ghost" onClick={readAll}>Mark all read</Button>}
      </div>
      {items === null ? <Loading /> : items.length === 0 ? <p className="muted notes-empty">No notifications</p> : (
        <ul key={before}>
          {items.map((n) => (
            <li key={n.id} className={n.readAt ? '' : 'unread'}>
              <Link href={n.link || '/'} onClick={close} className="note-text">
                <span>{n.subject}</span>
                <time className="muted">{ago(n.createdAt)}</time>
              </Link>
              <IconButton icon="x" label="Dismiss" onClick={() => dismiss(n.id)} />
            </li>
          ))}
        </ul>
      )}
      {items && <Pager uneven page={starts.length} more={more} shown={items.length}
        onPage={(p) => setStarts(p > starts.length ? [...starts, items[items.length - 1].id] : starts.slice(0, p))} />}
    </div>
  )
}
