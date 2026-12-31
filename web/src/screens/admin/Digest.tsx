// Weekly summary (admins): whether the weekly mail goes out, on which day
// and hour in which time zone, and to whom; a preview goes to the admin's
// own address at once (internal/digest).
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { when } from '../../lib/format'
import { useUsable } from '../../lib/usable'
import { Link } from '../../lib/router'
import { Button, ErrorText, Loading, toast, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { SettingRow, SettingsGroup } from '../../shell/Sections'
import '../settings/settings.css'
import './digest.css'

type View = Schemas['SummaryView']
type Settings = Schemas['SummarySettings']

const days = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']
const hours = Array.from({ length: 24 }, (_, h) => h)

// zones lists the browser's IANA zones, with the stored one kept even if
// the browser does not know it.
function zones(current: string): string[] {
  let all: string[] = []
  try {
    all = (Intl as unknown as { supportedValuesOf(k: string): string[] }).supportedValuesOf('timeZone')
  } catch {
    all = []
  }
  if (!all.includes('UTC')) all = ['UTC', ...all]
  return all.includes(current) ? all : [current, ...all]
}

export function Digest() {
  const { data, setData, error, reload } = useData(() => api<View>('GET', '/admin/digest'))
  const [form, setForm] = useState<Settings | null>(null)
  const [addresses, setAddresses] = useState('')
  useEffect(() => {
    if (!data) return
    setForm(data.settings)
    setAddresses(data.settings.addresses.join('\n'))
  }, [data])
  useUsable(data !== null || error !== null)
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    const list = addresses.split(/[\s,;]+/).filter(Boolean)
    setData(await api<View>('PUT', '/admin/digest', { ...form!, addresses: list }))
    toast('Saved')
  })
  const preview = useAction(async () => {
    const r = await api<{ sentTo: string }>('POST', '/admin/digest/preview')
    toast(`Sent to ${r.sentTo}`)
  })
  if (error) return <NotNow error={error} retry={reload} />
  if (!data || !form) return <Loading />
  const set = (patch: Partial<Settings>) => setForm({ ...form, ...patch })
  return (
    <form className="stack digest-settings" onSubmit={(e) => void save.run(e)}>
      {!data.mailEnabled && <p className="error-text">Mail is not set up on this server. <Link href="/admin/mail-server">Mail server</Link></p>}
      <SettingsGroup label="Weekly summary settings">
        <SettingRow as="label" icon="send" title="Send the weekly summary">
          <input type="checkbox" checked={form.enabled} onChange={(e) => set({ enabled: e.target.checked })} />
        </SettingRow>
        <SettingRow as="label" icon="calendar" title="Day">
          <select value={form.weekday} onChange={(e) => set({ weekday: Number(e.target.value) })}>
            {days.map((d, i) => <option key={d} value={i}>{d}</option>)}
          </select>
        </SettingRow>
        <SettingRow as="label" icon="clock" title="Hour">
          <select value={form.hour} onChange={(e) => set({ hour: Number(e.target.value) })}>
            {hours.map((h) => <option key={h} value={h}>{String(h).padStart(2, '0')}:00</option>)}
          </select>
        </SettingRow>
        <SettingRow as="label" icon="globe" title="Time zone">
          <select value={form.timeZone} onChange={(e) => set({ timeZone: e.target.value })}>
            {zones(form.timeZone).map((z) => <option key={z} value={z}>{z}</option>)}
          </select>
        </SettingRow>
        <SettingRow icon="users" title="Send to"
          detail={form.sendTo === 'addresses' ? undefined : <>{data.recipients.length ? data.recipients.join(', ') : 'No admin has an email address.'}
            {data.adminsWithoutEmail > 0 && ` (${data.adminsWithoutEmail} without an address)`}</>}
          block={form.sendTo === 'addresses' && <textarea aria-label="Addresses" rows={3} value={addresses} placeholder="ops@example.org" onChange={(e) => setAddresses(e.target.value)} />}>
          <select aria-label="Send to" value={form.sendTo} onChange={(e) => set({ sendTo: e.target.value as Settings['sendTo'] })}>
            <option value="admins">All admins</option>
            <option value="addresses">These addresses</option>
          </select>
        </SettingRow>
      </SettingsGroup>
      {data.nextRun && <p className="muted small">Next: {when(data.nextRun)}</p>}
      <div className="row">
        <Button kind="primary" type="submit" busy={save.busy}>Save</Button>
        <Button type="button" busy={preview.busy} disabled={!data.mailEnabled} onClick={() => void preview.run()}>Send a preview now</Button>
      </div>
      <ErrorText error={save.error || preview.error} />
    </form>
  )
}
