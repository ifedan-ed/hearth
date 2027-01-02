// Administration, Meetings: how long meetings may last, and each meeting service Hearth can use (Talk's
// calls, plugNmeet, BigBlueButton and Jitsi Meet, and people's own Zoom,
// Google Meet, Teams and Webex accounts), whether it is set up, and a
// connection test for the servers Hearth calls itself. A service not in
// the server settings can be set up here (Setup): its secrets are
// write-only, never sent back to this page, and saved settings apply at
// the next start (internal/httpapi admin_meetings.go,
// internal/meetingsettings). In System's chunk (screens/admin/sections.ts).
import { useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { Copy } from '../../ui/copy'
import { ask, Badge, Button, Dialog, ErrorText, Field, IconButton, toast, useAction } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import { usePhone } from '../../lib/media'
import './system.css'

type Service = Schemas['MeetingService']
type Answer = Schemas['MeetingTestOutputBody']

const NAMES: Record<Service['id'], string> = {
  talk: 'Hearth Talk', plugnmeet: 'plugNmeet', bigbluebutton: 'BigBlueButton', jitsi: 'Jitsi Meet',
  zoom: 'Zoom', google_meet: 'Google Meet', teams: 'Microsoft Teams', webex: 'Webex',
}

const PROBLEMS: Record<NonNullable<Answer['problem']>, string> = {
  timeout: 'No answer in time', unreachable: 'Could not connect', certificate: 'Certificate not trusted', refused: 'Refused',
  busy: 'No server is free', joinHost: 'Server not listed',
}

export function Meetings() {
  const { data, error, reload } = useData(() => api<Schemas['MeetingServicesOutputBody']>('GET', '/admin/meetings'))
  useUsable(data !== null || error !== null)
  if (!data) return <Waiting error={error} retry={reload} />
  return (
    <div className="stack">
      <Longest value={data.meetingLimit} onSaved={() => void reload()} />
      <div className="cards sys-cards">
        {data.services.map((s) => <Card key={s.id} s={s} reload={reload} />)}
      </div>
    </div>
  )
}

// Longest is how long meetings may last for everyone without a limit of
// their own or a group's (internal/quota meetings.go): minutes, empty for
// none. A group's and a person's are in Admin.tsx.
function Longest({ value, onSaved }: { value: number; onSaved: () => void }) {
  const saved = value < 0 ? '' : String(value)
  const [text, setText] = useState(saved)
  useEffect(() => setText(saved), [saved])
  const minutes = text.trim() === '' ? -1 : /^\d+$/.test(text.trim()) ? Number(text) : NaN
  const bad = Number.isNaN(minutes) || minutes === 0
  const save = useAction(async () => {
    await api('PUT', '/admin/meeting-limit', { minutes })
    toast('Saved')
    onSaved()
  })
  return (
    <>
      <form className="inline-form" onSubmit={(e) => { e.preventDefault(); if (!bad) void save.run() }}>
        <Field label="Longest meeting (minutes)" inputMode="numeric" placeholder="No limit" value={text} onChange={(e) => setText(e.target.value)}
          aria-invalid={bad || undefined} />
        <Button type="submit" busy={save.busy} disabled={bad || minutes === value}>Save</Button>
      </form>
      <ErrorText error={save.error} />
    </>
  )
}

function Card({ s, reload }: { s: Service; reload: () => Promise<unknown> }) {
  const name = NAMES[s.id]
  const [editing, setEditing] = useState(false)
  const editable = s.fields.length > 0 && s.source !== 'env'
  return (
    <section className="card sys-card" aria-label={name}>
      <div className="card-head">
        <h2 className="sys-title">{name}</h2>
        <span className="meet-badges">
          {s.restart && <Badge tone="warn">Applies after restart</Badge>}
          <Badge tone={s.on ? 'ok' : 'neutral'}>{s.on ? 'On' : 'Not set up'}</Badge>
        </span>
      </div>
      {s.address && <Row label="Address" value={s.address} />}
      {s.public && <Row label="Rooms" value={<Badge tone="warn">Public server</Badge>} />}
      {s.kind === 'account' && s.on && <Row label="Connected" value={people(s.people ?? 0)} />}
      {s.callback && (
        <div className="sys-row meet-callback">
          <span className="sys-label">Callback</span>
          <Copy value={s.callback} label={`${name} callback`} />
        </div>
      )}
      {s.source && <Row label="Set in" value={s.source === 'env' ? 'Server settings' : 'Administration'} />}
      {!s.on && !s.saved && <Row label="Server settings" value={<code className="mail-var">{s.settings.join(', ')}</code>} />}
      {((s.kind === 'server' && s.on) || editable) && (
        <div className="meet-test">
          {editable && <Button icon="pencil" onClick={() => setEditing(true)}>{s.saved ? 'Change' : 'Set up'}</Button>}
          {s.kind === 'server' && s.on && <Test id={s.id} />}
        </div>
      )}
      {editable && <Setup s={s} name={name} open={editing} onClose={() => setEditing(false)} reload={reload} />}
    </section>
  )
}

function people(n: number): string {
  return n === 1 ? '1 person' : `${n} people`
}

function Row({ label, value }: { label: string; value: ReactNode }) {
  return (
    <div className="sys-row">
      <span className="sys-label">{label}</span>
      <span className="sys-value">{value}</span>
    </div>
  )
}

// Test makes one signed, read-only call to the server and shows how it
// went: OK with the time it took, or what kind of failure. Behind a load
// balancer it also names the server a test meeting opened on, or the one
// missing from the list.
function Test({ id }: { id: Service['id'] }) {
  const [answer, setAnswer] = useState<Answer | null>(null)
  const test = useAction(async () => {
    setAnswer(null)
    setAnswer(await api<Answer>('POST', `/admin/meetings/${id}/test`))
  })
  return (
    <>
      <Button busy={test.busy} onClick={() => void test.run()}>Test connection</Button>
      {answer && (
        <span className="meet-answer" role="status">
          <Badge tone={answer.ok ? 'ok' : 'warn'}>{answer.ok ? 'OK' : PROBLEMS[answer.problem ?? 'refused']}</Badge>
          {answer.host && <bdi className="meet-host">{answer.host}</bdi>}
          <span className="muted small">{`${answer.millis} ms`}</span>
        </span>
      )}
      <ErrorText error={test.error} />
    </>
  )
}

// label names a setting by its environment name's ending.
function label(field: string): string {
  if (field.endsWith('_URL')) return 'Server address'
  if (field.endsWith('_CLIENT_ID')) return 'Client ID'
  if (field.endsWith('_CLIENT_SECRET_FILE')) return 'Client secret'
  return ({
    PLUGNMEET_API_KEY_FILE: 'API key', PLUGNMEET_API_SECRET_FILE: 'API secret',
    BIGBLUEBUTTON_SECRET_FILE: 'Shared secret', BIGBLUEBUTTON_JOIN_HOSTS: 'Servers behind a load balancer', JITSI_APP_ID: 'App ID', JITSI_APP_SECRET_FILE: 'App secret',
  } as Record<string, string>)[field] ?? field
}

const secret = (field: string) => field.endsWith('_FILE')

// Setup saves a service's settings. A saved secret is never shown: its
// box stays empty (left empty, it is kept) and can be removed. Saved
// settings are read when Hearth starts.
function Setup({ s, name, open, onClose, reload }: { s: Service; name: string; open: boolean; onClose: () => void; reload: () => Promise<unknown> }) {
  const phone = usePhone()
  const first = () => Object.fromEntries(s.fields.map((f) => [f, secret(f) ? '' : s.saved?.values[f] ?? '']))
  const [values, setValues] = useState<Record<string, string>>(first)
  const [remove, setRemove] = useState<string[]>([])
  useEffect(() => { if (open) { setValues(first()); setRemove([]) } }, [open]) // eslint-disable-line react-hooks/exhaustive-deps
  const dirty = remove.length > 0 || s.fields.some((f) => values[f] !== (secret(f) ? '' : s.saved?.values[f] ?? ''))
  const done = async () => { await reload(); onClose() }
  const save = useAction(async (e?: FormEvent) => {
    e?.preventDefault()
    await api('PUT', `/admin/meetings/${s.id}`, { values, remove })
    await done()
  })
  const forget = useAction(async () => {
    if (!(await ask(`Remove the saved ${name} settings?`, 'Remove'))) return
    await api('DELETE', `/admin/meetings/${s.id}`)
    await done()
  })
  const saveButton = <Button kind="primary" type="submit" form={`meet-${s.id}`} busy={save.busy}>Save</Button>
  return (
    <Dialog open={open} title={name} page="close" onClose={onClose} action={saveButton}
      guard={() => (dirty ? ask('Discard your changes?', 'Discard') : true)}>
      <form id={`meet-${s.id}`} className="stack" onSubmit={(e) => void save.run(e)}>
        {s.fields.map((f) => {
          const saved = secret(f) && s.saved?.secrets.includes(f)
          const removing = remove.includes(f)
          return secret(f) ? (
            <div className="field-row" key={f}>
              <Field label={label(f)} className="grow" type="password" autoComplete="off" spellCheck={false}
                placeholder={removing ? 'Removed' : saved ? 'Saved' : ''} disabled={removing}
                value={values[f]} onChange={(e) => setValues((v) => ({ ...v, [f]: e.target.value }))} />
              {saved && (
                <IconButton icon={removing ? 'undo' : 'trash'} label={removing ? `Keep ${label(f)}` : `Remove ${label(f)}`} type="button"
                  onClick={() => setRemove((r) => (removing ? r.filter((x) => x !== f) : [...r, f]))} />
              )}
            </div>
          ) : (
            <Field key={f} label={label(f)} autoCapitalize="none" spellCheck={false} inputMode={f.endsWith('_URL') ? 'url' : undefined}
              placeholder={f.endsWith('_URL') ? 'https://' : undefined}
              value={values[f]} onChange={(e) => setValues((v) => ({ ...v, [f]: e.target.value }))} />
          )
        })}
        <ErrorText error={save.error ?? forget.error} />
        {!phone && <div className="actions">{s.saved && <Button kind="danger" busy={forget.busy} onClick={() => void forget.run()}>Remove</Button>}{saveButton}</div>}
        {phone && s.saved && <div className="actions"><Button kind="danger" busy={forget.busy} onClick={() => void forget.run()}>Remove</Button></div>}
      </form>
    </Dialog>
  )
}
