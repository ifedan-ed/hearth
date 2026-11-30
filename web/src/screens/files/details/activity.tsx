// The activity feed: who did what, newest first. One file's in its
// details pane (ActivitySection), everyone's reachable files in Files'
// Activity view (Lists.tsx, all).
import { useEffect, useState } from 'react'
import { type Schemas } from '../../../api/client'
import { ago, when } from '../../../lib/format'
import { Avatar, Button, Loading } from '../../../ui/ui'
import { filesApi, type Item } from '../fapi'

// What each recorded action reads as after the person's name.
const actionText: Record<string, string> = {
  created: 'created', changed: 'changed', deleted: 'deleted', moved: 'moved', copied: 'copied', restored: 'restored',
  restored_version: 'restored a version of', commented: 'commented on', virus_found: 'had a virus refused in',
  shared: 'shared', unshared: 'stopped sharing',
}

// PAGE is the server's page size: a full page means there may be more.
const PAGE = 50

export function ActivitySection({ item }: { item: Item }) {
  return <Feed path={item.path} />
}

// Feed lists the activity of one path (path) or of everything (all), a
// page at a time.
export function Feed({ path, all }: { path?: string; all?: boolean }) {
  const [items, setItems] = useState<Schemas['Activity'][] | null>(null)
  const [more, setMore] = useState(false)
  const load = async (before: number) => {
    const r = await filesApi.activity(before, path)
    setItems((xs) => (before ? [...(xs ?? []), ...r.items] : r.items))
    setMore(r.items.length === PAGE)
  }
  useEffect(() => {
    setItems(null)
    void load(0)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [path])
  if (!items) return <Loading />
  if (!items.length) return <p className="muted">No activity</p>
  return (
    <>
      <ul className="feed">
        {items.map((a) => {
          const who = a.actorName || a.actor || 'Someone'
          return (
            <li key={a.id}>
              <Avatar name={who} size={28} />
              <span className="what">
                <strong style={{ fontWeight: 500 }}>{who}</strong> {actionText[a.action] ?? a.action} {all ? <strong style={{ fontWeight: 500 }}>{a.path}</strong> : a.name}
                {a.action === 'shared' && a.details?.with ? (a.details.with === 'link' ? ' as a link' : ` with ${String(a.details.with)}`) : null}
                {a.details?.comment ? <span className="muted">: {String(a.details.comment)}</span> : null}
              </span>
              <time dateTime={a.at} title={when(a.at)}>{ago(a.at)}</time>
            </li>
          )
        })}
      </ul>
      {more && <Button onClick={() => load(items[items.length - 1].id)}>More</Button>}
    </>
  )
}
