// The activity feed: who did what, newest first. One file's in its
// details pane (ActivitySection), everyone's reachable files in Files'
// Activity view (Lists.tsx, all).
import { type Schemas } from '../../../api/client'
import { ago, when } from '../../../lib/format'
import { PAGE, useSteps } from '../../../ui/pager'
import { Avatar, Loading } from '../../../ui/ui'
import { NotNow } from '../../../ui/waiting'
import { filesApi, type Item } from '../fapi'

// What each recorded action reads as after the person's name.
const actionText: Record<string, string> = {
  created: 'created', changed: 'changed', deleted: 'deleted', moved: 'moved', renamed: 'renamed', copied: 'copied', restored: 'restored',
  restored_version: 'restored a version of', commented: 'commented on', virus_found: 'had a virus refused in',
  shared: 'shared', unshared: 'stopped sharing',
}

export function ActivitySection({ item }: { item: Item }) {
  return <Feed path={item.path} />
}

// Feed lists the activity of one path (path) or of everything (all), a
// page at a time.
export function Feed({ path, all }: { path?: string; all?: boolean }) {
  const { rows: items, error, pager, reload } = useSteps<Schemas['Activity']>(`activity:${path ?? ''}`, async (cursor) => {
    const rows = (await filesApi.activity(Number(cursor), path)).items
    return { rows, next: rows.length === PAGE ? String(rows[PAGE - 1].id) : '' }
  }, { own: !all })
  if (error) return <NotNow error={error} retry={reload} />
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
      {pager}
    </>
  )
}
