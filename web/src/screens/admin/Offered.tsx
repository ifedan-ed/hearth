// Administration, Apps: which of Hearth's apps this server offers
// (internal/appswitch). A switch works at once, for everybody, and
// deletes nothing. Before an app goes off the page says which others go
// with it and what stops. An app the server settings turn off, or that is
// not set up, is read-only with the setting's name, as Meetings shows its
// services; one that needs an app that is off says which.
import { useState } from 'react'
import { api, type Boot, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { Link } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { appGroups, type AppGroup, type ScreenProps } from '../../shell/modules'
import { useRegistry } from '../../shell/registry'
import { SettingRow, SettingsGroup } from '../../shell/Sections'
import { Icon } from '../../ui/icons'
import { Badge, Button, Dialog, ErrorText, Switch, toast, useAction } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import './offered.css'

type App = Schemas['OfferedApp']
type List = Schemas['AdminAppsOutputBody']

// The launcher's group of what is no app of its own there.
const PARTS: Record<string, AppGroup> = { office: 'work', reader: 'media', saved: 'work' }

const names = (list: string[]) => new Intl.ListFormat('en', { type: 'conjunction' }).format(list)

export function Offered({ setBoot }: ScreenProps) {
  const registry = useRegistry()
  const { data, error, setData, reload } = useData(() => api<List>('GET', '/admin/apps'))
  const [asking, setAsking] = useState<App | null>(null)
  useUsable(data !== null || error !== null)
  const set = useAction(async (a: App, on: boolean) => {
    setData(await api<List>('PUT', `/admin/apps/${a.id}`, { on }))
    setAsking(null)
    // The launcher and the rest of this page's Hearth follow at once.
    setBoot(await api<Boot>('GET', '/auth/me'))
    toast(`${a.name} is ${on ? 'on' : 'off'}`)
  })
  if (!data) return <Waiting error={error} retry={reload} />
  const module = (id: string) => registry.all.find((m) => m.id === id)
  const icon = (id: string) => module(id)?.icon ?? 'gridView'
  return (
    <div className="stack">
      {!asking && <ErrorText error={set.error} />}
      {appGroups.map((g) => {
        const apps = data.apps.filter((a) => (module(a.id)?.group ?? PARTS[a.id]) === g.id)
        return apps.length > 0 && (
          <SettingsGroup key={g.id} title={g.caption}>
            {apps.map((a) => (
              <SettingRow key={a.id} icon={icon(a.id)} title={a.name} detail={<Detail a={a} />}>
                <State a={a} busy={set.busy} change={() => (a.on ? setAsking(a) : void set.run(a, true))} />
              </SettingRow>
            ))}
          </SettingsGroup>
        )
      })}
      <Dialog open={asking !== null} title={`Turn off ${asking?.name ?? ''}`} onClose={() => setAsking(null)}>
        {asking && (
          <div className="stack">
            {!!asking.with?.length && (
              <div>
                <h3 className="offered-head">Also turned off</h3>
                <ul className="offered-with">
                  {data.apps.filter((a) => asking.with!.includes(a.name)).map((a) => <li key={a.id}><Icon name={icon(a.id)} />{a.name}</li>)}
                </ul>
              </div>
            )}
            {!!asking.stops?.length && (
              <div>
                <h3 className="offered-head">What stops</h3>
                <ul className="offered-stops">{asking.stops.map((s) => <li key={s}>{s}</li>)}</ul>
              </div>
            )}
            {asking.late && <p className="offered-kept"><Icon name="clock" />Reminders and mail due while it is off are not sent later</p>}
            <p className="offered-kept"><Icon name="circleCheck" />Nothing is deleted; all of it is back when you turn it on</p>
            <ErrorText error={set.error} />
            <div className="actions">
              <Button onClick={() => setAsking(null)}>Cancel</Button>
              <Button kind="danger" busy={set.busy} onClick={() => void set.run(asking, false)}>Turn off</Button>
            </div>
          </div>
        )}
      </Dialog>
    </div>
  )
}

// Detail is the line under an app's name: why it cannot be switched here,
// or which apps go with it.
function Detail({ a }: { a: App }) {
  switch (a.why) {
    case 'always': return a.reason
    case 'server': return <>Turned off in the server settings: <code>{a.settings?.join(', ')}</code></>
    case 'setup': return a.settings ? <>Server settings: <code>{a.settings.join(', ')}</code></> : <Link href={`/admin/${a.id}`}>Set up {a.name}</Link>
    case 'needs': return `Needs ${names(a.needs ?? [])}`
  }
  return a.with?.length ? `${names(a.with)} ${a.with.length > 1 ? 'need' : 'needs'} it` : null
}

function State({ a, busy, change }: { a: App; busy: boolean; change: () => void }) {
  if (a.why === 'always') return <Badge tone="ok">Always on</Badge>
  if (a.why === 'setup') return <Badge>Not set up</Badge>
  return <Switch checked={a.on} disabled={!!a.why || busy} label={a.name} onChange={change} />
}
