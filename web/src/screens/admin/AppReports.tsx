// Administration, Problem reports: what people sent from the native apps
// (internal/appreports), newest first: who, when, the app's platform,
// version, build and device, and the report itself as the app wrote it
// (monospace, its lines kept). An admin deletes one when it is dealt
// with; the server deletes them after 30 days anyway.
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { ago, when } from '../../lib/format'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { useRows } from '../../ui/find'
import { ask, Button, Empty, ErrorText, useAction } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import '../settings/settings.css'
import '../../ui/shared.css'
import './appreports.css'

type Report = Schemas['AppReport']

// The platforms' names as people write them.
const platformName: Record<string, string> = { ios: 'iOS', android: 'Android', macos: 'macOS' }

export function AppReports() {
  const { data, error, reload } = useData(() => api<Schemas['AppReportsOutputBody']>('GET', '/admin/app-reports'))
  useUsable(data !== null)
  const remove = useAction(async (r: Report) => {
    if (!(await ask(`Delete the report from ${r.displayName || r.username}?`, 'Delete'))) return
    await api('DELETE', `/admin/app-reports/${r.id}`)
    await reload()
  })
  const list = useRows(data?.reports, (r) => [r.displayName, r.username, platformName[r.platform], r.platform, r.version, r.device, r.text].join(' '), 'Search reports')
  if (!data) return <Waiting error={error} retry={reload} />
  const reports = data.reports ?? []
  if (reports.length === 0) return <Empty icon="alert" text="No problem reports" />
  return (
    <div className="stack">
      <ErrorText error={remove.error} />
      {list.find}
      <ul className="list app-reports" aria-label="Problem reports">
        {list.rows.map((r) => (
          <li key={r.id}>
            <span className="list-main">
              <span className="list-icon"><Icon name="device" /></span>
              <span className="list-text">
                <span className="list-title">{r.displayName || r.username}</span>
                <span className="muted">{`${platformName[r.platform] ?? r.platform} ${r.version} (${r.build}) · ${r.device}`}</span>
              </span>
            </span>
            <time className="muted list-meta" dateTime={r.at} title={when(r.at)}>{ago(r.at)}</time>
            <Button onClick={() => void remove.run(r)}>Delete</Button>
            <pre className="app-report-text">{r.text}</pre>
          </li>
        ))}
      </ul>
      {list.pager}
    </div>
  )
}
