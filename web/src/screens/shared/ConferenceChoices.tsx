import { useEffect, useState } from 'react'
import { api, ApiError } from '../../api/client'
import { currentBoot } from '../../lib/boot'
import { Button } from '../../ui/ui'
import { conferenceChoices, type ConferenceChoice, type ConferenceList } from './conferences'
import { providerName } from './providers'

// Only an editor that can add a meeting needs the owner's connections.
// Opening a calendar, a booking list or an existing invitation never waits
// for them. A failed refresh must not leave the old account selectable.
export function useConferences(value: string, enabled = true) {
  const member = enabled && currentBoot()?.user?.kind === 'user'
  const [version, setVersion] = useState(0)
  const [choices, setChoices] = useState<ConferenceChoice[] | null>(null)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    if (!member) return
    const ctl = new AbortController()
    const { signal } = ctl
    const timer = setTimeout(() => {
      ctl.abort()
      setFailed(true)
    }, 10_000)
    void api<ConferenceList>('GET', '/meeting-connections', undefined, { signal }).then((list) => {
      if (signal.aborted) return
      if (!Array.isArray(list?.available) || !Array.isArray(list.connections)) throw new Error()
      setChoices(conferenceChoices(list))
    }).catch(() => { if (!signal.aborted) setFailed(true) }).finally(() => clearTimeout(timer))
    return () => { clearTimeout(timer); ctl.abort() }
  }, [member, version])
  const refresh = () => {
    setChoices(null)
    setFailed(false)
    setVersion((n) => n + 1)
  }
  const options = member && choices ? choices : []
  const selected = options.find((c) => c.value === value)
  const provider = value.startsWith('new:') ? value.split(':')[1] : undefined
  const unavailable = !!provider && (!selected || selected.disabled)
  const replacement = unavailable && options.find((c) => c.provider === provider && !c.disabled)
  const loading = member && !choices && !failed
  // The account can change between opening the editor and saving. Show
  // the latest choices without silently selecting the replacement.
  const saveError = (error: unknown) => {
    if (!provider || !(error instanceof ApiError)) return error
    if (!['conference_unavailable', 'conference_pending', 'conference_choice', 'rules_conferenceConnectionId'].includes(error.code)) return error
    refresh()
    return new ApiError(error.status, error.code, 'The meeting service is not ready. Check your selection and try again.')
  }
  return { options, selected, provider, value, unavailable, replacement, loading, failed, refresh, saveError }
}

type Props = { services: ReturnType<typeof useConferences> }

export function ConferenceOptions({ services: { provider, selected, value, loading, options } }: Props) {
  return (
    <>
      {provider && !selected && <option disabled value={value}>{providerName(provider) ?? 'Meeting service'} ({loading ? 'checking' : 'unavailable'})</option>}
      {options.map((c) => <option key={c.value} value={c.value} disabled={c.disabled}>{c.label}</option>)}
    </>
  )
}

export function ConferenceStatus({ services: { selected, loading, failed, options, provider, replacement, refresh } }: Props) {
  if (loading) return <span className="muted" role="status">Checking meeting services…</span>
  const accounts = options.some((c) => c.provider !== 'bigbluebutton')
  if (!accounts && !failed && !provider) return null
  return (
    <>
      {failed && <span className="muted" role="status">Could not check meeting services.</span>}
      {replacement && <span className="muted" role="status">
        The {replacement.label} {provider === 'bigbluebutton' ? 'server' : 'account'} has changed. Choose {replacement.label} again to switch.
      </span>}
      {selected?.email && <span className="field-value"><bdi>{selected.email}</bdi></span>}
      <div className="actions">
        {accounts && <a className="btn btn-ghost" href="/settings/meetings" target="_blank" rel="noopener noreferrer" aria-label="Meeting accounts (opens in a new tab)">Meeting accounts</a>}
        <Button type="button" kind="ghost" icon="refresh" onClick={refresh}>Refresh services</Button>
      </div>
    </>
  )
}
