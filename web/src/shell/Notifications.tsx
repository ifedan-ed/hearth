// The notifications popover under the header's bell: the list, newest
// first and by pages, with mark-all-read and dismiss. It loads, with its styles, when
// the bell is first opened; the unread count is the shell's (Shell.tsx).
// While open it follows the event stream: a new notification, and what
// was read, dismissed or cleared in another tab or on a phone. When the
// stream was down (the tab slept, Hearth restarted), it reads the list
// again.
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { api, wordsOf, type Schemas } from '../api/client'
import { on, onCatchUp } from '../lib/events'
import { ago } from '../lib/format'
import { Link } from '../lib/router'
import { Button, Empty, ErrorText, IconButton, Loading, toast } from '../ui/ui'
import { applyChange } from './bellChange'
import './notifications.css'

// The row of pages is a chunk the screens with long lists share. This file
// comes with the header's menus on every page, so it is asked for only when
// the bell is opened, beside the list (speed.spec).
const loadPager = () => import('../ui/pager')
const Pager = lazy(() => loadPager().then((m) => ({ default: m.Pager })))

// FULL is how many notifications the server gives at a time
// (internal/httpapi settings.go): as many as that, and more may follow.
const FULL = 50

export default function Notifications({ setUnread, close }: { setUnread: (n: number) => void; close: () => void }) {
  const [items, setItems] = useState<Schemas['Notification'][] | null>(null)
  const [more, setMore] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const reload = useRef(async () => {})
  // The pages by where each begins: after the last of the page before.
  const [starts, setStarts] = useState([0])
  const before = starts[starts.length - 1]
  useEffect(() => void loadPager().catch(() => {}), [])
  useEffect(() => {
    // live: still the page shown; a late answer is another page's.
    let live = true
    const load = () => api<Schemas['NotificationsOutputBody']>('GET', `/notifications?before=${before}`).then((r) => {
      if (!live) return
      setItems(r.items ?? [])
      setMore((r.items ?? []).length === FULL)
      setUnread(r.unread)
      setError(null)
    }).catch((e) => { if (live) setError(e) })
    reload.current = load
    void load()
    const offs = [
      on('notification', (n) => { if (!before) setItems((xs) => [n, ...(xs ?? [])]) }),
      on('notifications', (c) => setItems((xs) => xs && applyChange(xs, c, new Date().toISOString()))),
      onCatchUp(() => void load()),
    ]
    return () => {
      live = false
      offs.forEach((off) => off())
    }
  }, [setUnread, before])
  // A page dismissed to the last, with more to come: what follows it.
  useEffect(() => { if (more && items?.length === 0) void reload.current() }, [items, more])
  const not = (e: unknown) => toast(wordsOf(e))
  const readAll = async () => {
    try {
      await api('POST', '/notifications/read', {})
    } catch (e) {
      return not(e)
    }
    setItems((xs) => xs?.map((x) => ({ ...x, readAt: x.readAt ?? new Date().toISOString() })) ?? null)
    setUnread(0)
  }
  const dismiss = async (id: number) => {
    try {
      await api('DELETE', `/notifications/${id}`)
    } catch (e) {
      return not(e)
    }
    setItems((xs) => xs?.filter((x) => x.id !== id) ?? null)
  }
  return (
    <div className="popover notes" data-surface="popover" role="dialog" aria-label="Notifications">
      <div className="notes-head">
        <strong>Notifications</strong>
        {items && items.some((x) => !x.readAt) && <Button kind="ghost" onClick={readAll}>Mark all read</Button>}
      </div>
      {items === null ? error ? <Empty icon="info" text="Hearth could not load this just now"><Button onClick={() => void reload.current()}>Try again</Button></Empty> : <Loading /> : items.length === 0 ? <p className="muted notes-empty">No notifications</p> : (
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
      {items && <ErrorText error={error} />}
      {items && (more || starts.length > 1) && (
        <Suspense>
          <Pager uneven page={starts.length} more={more} shown={items.length}
            onPage={(p) => setStarts(p > starts.length ? [...starts, items[items.length - 1].id] : starts.slice(0, p))} />
        </Suspense>
      )}
    </div>
  )
}
