// Personal meeting accounts remain removable here even after all
// services have been switched off.
import { useEffect, useRef, useState } from 'react'
import { api, ApiError, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { Link } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import type { ScreenProps } from '../../shell/modules'
import { Icon } from '../../ui/icons'
import { ask, Badge, Button, Loading, useAction } from '../../ui/ui'

const root = '/meeting-connections'
const services = [
  { id: 'google_meet', name: 'Google Meet', permission: 'Create Meet links and manage the meeting spaces created through Hearth.' },
  { id: 'zoom', name: 'Zoom', permission: 'Create, update and delete meetings on your behalf.' },
  { id: 'teams', name: 'Microsoft Teams', permission: 'Read and manage online meetings with your work or school account.' },
  { id: 'webex', name: 'Webex', permission: 'Schedule, change and cancel Webex meetings on your behalf.' },
] as const
type Service = typeof services[number]
type Account = Schemas['MeetingConnection']

// A callback is only a hint to check the list. Never echo parameters
// or treat a URL alone as evidence that an account is connected.
function returned() {
  const values = new URLSearchParams(location.search).getAll('result')
  if (values.length !== 1) return
  const [value] = values
  if (value === 'connected' || value === 'cancelled' || value === 'failed') return value
}

// A disabled provider and a registration that changed both leave a
// removable account. The latter requires a fresh connection.
function describe(service: Service, enabled: boolean, account?: Account) {
  if (!account) return { label: 'Not connected', detail: service.permission }
  if (!enabled || account.status === 'unavailable') return {
    label: 'Unavailable',
    detail: enabled ? 'The service settings changed. Disconnect this account before connecting it again.'
      : 'Your administrator has turned off this service. You can still disconnect the saved account.',
  }
  switch (account.status) {
    case 'ready': return { label: 'Connected', detail: service.permission }
    case 'refreshing': return { label: 'Renewing access', detail: 'Refresh in a moment to check the connection.' }
    case 'checking': return { label: 'Verification pending', detail: 'Hearth will check this account the next time it is used.' }
    case 'reconnect': return { label: 'Sign-in needed', detail: 'Reconnect using the same account. To switch accounts, disconnect first.' }
    default: return { label: 'Unknown status', detail: 'Refresh to check the connection.' }
  }
}

// Keep provider responses and sign-in URLs out of error messages.
function failure(error: unknown) {
  if (error instanceof ApiError) {
    if (error.code === 'conference_disconnected' || error.code === 'conference_busy') return 'The connection changed. Refresh to check its status.'
    if (error.code === 'conference_unavailable') return 'This service is unavailable. Refresh to see the available services.'
    if (error.code === 'conference_state') return 'Start again in the browser where you signed in to Hearth.'
  }
  return 'Could not change the meeting account. Refresh its status and try again.'
}

export default function Meetings({ boot }: ScreenProps) {
  const [result, setResult] = useState(returned)
  const [removed, setRemoved] = useState('')
  const request = useRef<AbortController | null>(null)
  const notice = useRef<HTMLDivElement>(null)
  const { data, error, reload, setData } = useData(async () => {
    const list = await api<Schemas['MeetingConnectionsOutputBody']>('GET', root)
    if (!Array.isArray(list?.available) || !Array.isArray(list.connections)) throw new Error()
    return list
  })
  useUsable(!!data || !!error)
  useEffect(() => {
    if (location.search) history.replaceState(history.state, '', location.pathname)
    // A slow start must not take the person away from another screen.
    return () => request.current?.abort()
  }, [])

  const change = useAction(async (service?: Service, account?: Account) => {
    if (request.current) return
    const ctl = new AbortController()
    request.current = ctl
    const { signal } = ctl
    try {
      setResult(undefined)
      setRemoved('')
      if (!service) return await reload()
      const path = `${root}/${service.id}`
      if (account) {
        await api('DELETE', `${path}/${encodeURIComponent(account.id)}`, undefined, { signal })
        if (signal.aborted) return
        setData((current) => current && { ...current, connections: current.connections.filter((c) => c.id !== account.id) })
        setRemoved(`${service.name} disconnected from Hearth.`)
        return
      }
      const reply = await api<Schemas['MeetingStartOutputBody']>('POST', path + '/start', undefined, { signal })
      if (signal.aborted) return
      // The server selects the provider's consent page. Only follow a
      // complete HTTPS address, in the same browser that began sign-in.
      const target = new URL(reply.url)
      if (target.protocol !== 'https:' || target.username || target.password || target.hash) throw new Error()
      location.assign(target.href)
    } finally {
      request.current = null
    }
  })
  useEffect(() => {
    if (removed || change.error) notice.current?.focus()
  }, [removed, change.error])
  // Keep the initiating button available to receive focus on Cancel.
  const disconnect = async (button: HTMLButtonElement, service: Service, account: Account) => {
    button.focus({ preventScroll: true })
    const yes = await ask(`Disconnect ${service.name}? Hearth will remove the saved access. Existing meetings stay with the provider. Connecting again will not restore control of those meetings. To revoke access at ${service.name}, review your account permissions there.`, 'Disconnect')
    if (yes && button.isConnected) void change.run(service, account)
  }

  if (error) return (
    <div className="stack">
      <div role="alert" className="error-text">Could not load your meeting accounts.</div>
      <div><Button icon="refresh" busy={change.busy} onClick={() => void change.run()}>Try again</Button></div>
    </div>
  )
  if (!data) return <Loading />
  const connected = data.connections.some((c) => c.status === 'ready' && data.available.includes(c.provider))
  const problem = change.error ? failure(change.error)
    : result === 'failed' ? 'Could not connect the account. Try again in this browser. When reconnecting, use the original account.'
    : result === 'connected' && !connected ? 'No active connection was found. Refresh to check your accounts.' : ''
  const update = removed || (result === 'connected' ? 'Meeting account connected.' : result === 'cancelled' ? 'Sign-in cancelled.' : '')
  return (
    <div className="stack meeting-accounts">
      <div className="setting-row">
        <h2>Meeting accounts</h2>
        <Button icon="refresh" disabled={change.busy} onClick={() => void change.run()}>Refresh</Button>
      </div>
      {change.busy && <span role="status" className="sr-only">Updating meeting accounts</span>}
      {(problem || update) && <div ref={notice} tabIndex={-1} role={problem ? 'alert' : 'status'} className={problem ? 'error-text' : undefined}>{problem || update}</div>}
      {data.available.length ? (
        <p>Connect one account per service. You’ll review access in this tab. Connecting lets Hearth verify your account and manage meetings while you’re away. Your organisation may require approval.</p>
      ) : (
        <div className="setting setting-block">
          <strong>{data.bigbluebutton || data.jitsi ? 'No personal meeting accounts are enabled.' : 'No external meeting services are enabled.'}</strong>
          <p>Ask your administrator about enabling Google Meet, Zoom, Microsoft Teams or Webex.</p>
          <div className="actions">
            {boot.apps.some((a) => a.id === 'calendar') && <Link className="btn" href="/calendar">Open Calendar</Link>}
            {boot.apps.some((a) => a.id === 'appointments') && <Link className="btn" href="/appointments">Open Appointments</Link>}
          </div>
        </div>
      )}
      {data.scheduling === false && (data.available.length > 0 || data.bigbluebutton || data.jitsi) &&
        <p className="muted">Scheduling is off. Your administrator needs to enable the Talk lobby for meetings.</p>}
      {data.bigbluebutton && data.scheduling && <p>BigBlueButton uses your organisation’s server. No personal account is needed.</p>}
      {data.jitsi && data.scheduling && <p>Jitsi Meet uses your organisation’s server. No personal account is needed.</p>}
      {services.map((service) => {
        const enabled = data.available.includes(service.id)
        const account = data.connections.find((c) => c.provider === service.id)
        if (!enabled && !account) return null
        const { label, detail } = describe(service, enabled, account)
        const connect = account ? 'Reconnect' : 'Connect'
        return (
          <section className="setting" key={service.id} aria-label={service.name}>
            <span className="settings-tile" aria-hidden><Icon name="video" /></span>
            <div className="account-info">
              <div className="row account-heading">
                <h3>{service.name}</h3>
                <Badge tone={enabled && account?.status === 'ready' ? 'ok' : account ? 'warn' : 'neutral'}>{label}</Badge>
              </div>
              {account?.email && <bdi>{account.email}</bdi>}
              <p className="muted">{detail}</p>
            </div>
            <div className="actions">
              {enabled && (!account || account.status === 'reconnect') && (
                <Button aria-label={`${connect} ${service.name}`} disabled={change.busy} onClick={() => void change.run(service)}>{connect}</Button>
              )}
              {account && <Button aria-label={`Disconnect ${service.name}`} disabled={change.busy} onClick={(e) => void disconnect(e.currentTarget, service, account)}>Disconnect</Button>}
            </div>
          </section>
        )
      })}
    </div>
  )
}
