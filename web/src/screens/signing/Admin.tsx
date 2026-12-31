// Signing settings (admins): the disclosure signers agree to before
// signing electronically, archive timestamps, how long Hearth keeps its
// records of signing requests, and a remote signing service (a QTSP,
// through the Cloud Signature Consortium API) with a check of what it
// offers (internal/signing/settings.go); and the wording of the signing
// mails, previewed as sent (MailWording.tsx).
import { lazy, Suspense, useEffect, useState, type FormEvent } from 'react'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { Badge, Button, ErrorText, Loading, toast, useAction } from '../../ui/ui'
import { NotNow, NotSetUp } from '../../ui/waiting'
import '../settings/settings.css'
import { sapi, type SigningSettings } from './sapi'
import './signing.css'

// Mail wording (with the mail reader's frame code it previews in) loads
// with its section, so the first page's list of what this screen needs
// stays as it was.
const MailWording = lazy(() => import('./MailWording').then((m) => ({ default: m.MailWording })))

type Form = SigningSettings['settings']

// The keeping periods offered, in days (0: for ever).
const periods = [
  { days: 30, words: '30 days' }, { days: 90, words: '90 days' }, { days: 365, words: '1 year' }, { days: 730, words: '2 years' },
  { days: 2190, words: '6 years' }, { days: 3650, words: '10 years' }, { days: 0, words: 'For ever' },
]

function Period({ label, value, onChange }: { label: string; value: number; onChange: (d: number) => void }) {
  const known = periods.some((p) => p.days === value)
  return (
    <label className="setting">
      <span className="setting-label"><strong>{label}</strong></span>
      <select value={value} onChange={(e) => onChange(Number(e.target.value))}>
        {!known && <option value={value}>{value} days</option>}
        {periods.map((p) => <option key={p.days} value={p.days}>{p.words}</option>)}
      </select>
    </label>
  )
}

export function SigningAdmin() {
  const { data, setData, error, reload } = useData(() => sapi.settings())
  const [form, setForm] = useState<Form | null>(null)
  const [secret, setSecret] = useState('')
  useEffect(() => {
    if (data) setForm(data.settings)
  }, [data])
  useUsable(data !== null || error !== null)
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    setData(await sapi.setSettings({ settings: form!, qtspSecret: secret ? secret : undefined }))
    setSecret('')
    toast('Saved')
  })
  const [checked, setChecked] = useState<Awaited<ReturnType<typeof sapi.checkQTSP>> | null>(null)
  const check = useAction(async () => setChecked(await sapi.checkQTSP()))
  if (error) return <NotNow error={error} retry={reload} />
  if (!data || !form) return <Loading />
  const set = (patch: Partial<Form>) => setForm({ ...form, ...patch })
  return (
    <form className="stack sign-admin" onSubmit={(e) => void save.run(e)}>
      <div className="setting setting-block">
        <span className="setting-label"><strong>Disclosure</strong></span>
        <textarea aria-label="Disclosure" rows={12} maxLength={8000} value={form.disclosure} onChange={(e) => set({ disclosure: e.target.value })} />
      </div>
      <label className="setting">
        <span className="setting-label"><strong>Archive timestamps</strong></span>
        <select value={form.archive} disabled={!data.timestamps} onChange={(e) => set({ archive: e.target.value as Form['archive'] })}>
          <option value="all">Every completed document</option>
          <option value="none">None</option>
        </select>
      </label>
      {!data.timestamps && <NotSetUp text="No timestamp authority is set up" settings="PDF_TSA_URL" />}
      <h3>Keep</h3>
      <Period label="Completed requests" value={form.keepCompletedDays} onChange={(d) => set({ keepCompletedDays: d })} />
      <Period label="Declined, cancelled or expired" value={form.keepClosedDays} onChange={(d) => set({ keepClosedDays: d })} />
      <Period label="Identity evidence" value={form.keepEvidenceDays} onChange={(d) => set({ keepEvidenceDays: d })} />
      <h3>Mail wording</h3>
      <Suspense fallback={<Loading />}>
        <MailWording mails={data.mails} placeholders={data.placeholders} value={form.mailWording ?? {}} onChange={(mailWording) => set({ mailWording })} />
      </Suspense>
      <h3>Remote signing service</h3>
      <label className="setting">
        <span className="setting-label"><strong>CSC API address</strong></span>
        <input type="url" value={form.qtspUrl} placeholder="https://qtsp.example/csc/v2" onChange={(e) => set({ qtspUrl: e.target.value })} />
      </label>
      <label className="setting">
        <span className="setting-label"><strong>Client ID</strong></span>
        <input value={form.qtspClientId} onChange={(e) => set({ qtspClientId: e.target.value })} />
      </label>
      <label className="setting">
        <span className="setting-label"><strong>Client secret</strong></span>
        <input type="password" autoComplete="new-password" value={secret} placeholder={data.qtspSecretSet ? 'Stored' : ''} onChange={(e) => setSecret(e.target.value)} />
      </label>
      <div className="row wrap">
        <Button kind="primary" type="submit" busy={save.busy}>Save</Button>
        <Button type="button" busy={check.busy} disabled={!data.settings.qtspUrl} onClick={() => void check.run()}>Check the service</Button>
      </div>
      <ErrorText error={save.error || check.error} />
      {checked && (
        <div className="card stack">
          <strong>{checked.name} <span className="muted">· CSC {checked.specs}{checked.region ? ` · ${checked.region}` : ''}</span></strong>
          {checked.credentials.length === 0 && <p className="muted">No credentials.</p>}
          <ul className="sign-verify">
            {checked.credentials.map((c) => (
              <li key={c.id} className="stack">
                <div className="row wrap">
                  <span>{c.subject}</span>
                  {c.qualified && <Badge tone="ok">Qualified certificate</Badge>}
                  {c.qscd && <Badge tone="ok">QSCD</Badge>}
                  <Badge>{c.scal}</Badge>
                </div>
                <span className="muted small">{c.issuer} · until {new Date(c.validTo).toLocaleDateString()}</span>
              </li>
            ))}
          </ul>
        </div>
      )}
    </form>
  )
}
