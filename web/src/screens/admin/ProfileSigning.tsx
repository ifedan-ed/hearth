// Administration, Profile signing: which certificate signs the contacts
// and calendars profile the native apps install on iPhones, iPads and
// Macs (the profile signer, cmd/hearth-signer; README, "Signing the
// contacts and calendars profile"). The server's own certificate by
// default, one an admin uploads, or none. Everything here is the signer's:
// the choice and an uploaded certificate are kept there, never in Hearth.
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { toB64 } from '../../lib/base64'
import { useData } from '../../lib/data'
import { when } from '../../lib/format'
import { useUsable } from '../../lib/usable'
import { Button, Empty, ErrorText, Loading, ask, toast, useAction } from '../../ui/ui'
import { NotNow, NotSetUp } from '../../ui/waiting'
import '../settings/settings.css'
import './profilesigning.css'

type View = Schemas['ProfileSigningOutputBody']
type Cert = Schemas['SignerCertificate']
type Mode = NonNullable<View['mode']>

const modes: { value: Mode; label: string }[] = [
  { value: 'domain', label: 'Server certificate' },
  { value: 'uploaded', label: 'Uploaded certificate' },
  { value: 'off', label: 'Unsigned' },
]

export function ProfileSigning() {
  const { data, setData, error, reload } = useData(() => api<View>('GET', '/admin/profile-signing'))
  useUsable(data !== null || error !== null)
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  if (!data.configured) return <Empty icon="key" text="No signing service"><NotSetUp text="Not set up on this server" settings="SIGNER_URL, SIGNER_SECRET_FILE" /></Empty>
  if (!data.reachable) {
    return (
      <div className="stack">
        <div className="setting">
          <span className="setting-label">Status</span>
          <span className="badge badge-warn">Not answering</span>
        </div>
      </div>
    )
  }
  return (
    <div className="stack profile-signing">
      <div className="setting">
        <span className="setting-label">Profiles</span>
        {data.active ? <span className="badge badge-ok">Signed</span> : <span className="badge">Unsigned</span>}
      </div>
      <ModeForm data={data} onSaved={setData} />
      <section className="stack" aria-label="Server certificate">
        <h2 className="section-title">Server certificate</h2>
        <CertRows cert={data.domain} />
      </section>
      <Uploaded data={data} onSaved={setData} />
    </div>
  )
}

function ModeForm({ data, onSaved }: { data: View; onSaved: (v: View) => void }) {
  const [mode, setMode] = useState<Mode>(data.mode ?? 'domain')
  useEffect(() => setMode(data.mode ?? 'domain'), [data.mode])
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    onSaved(await api<View>('PUT', '/admin/profile-signing/mode', { mode }))
    toast('Saved')
  })
  const hasUpload = !!data.uploaded?.present
  return (
    <form className="stack" onSubmit={(e) => void save.run(e)}>
      <label className="setting">
        <span className="setting-label"><strong>Sign with</strong></span>
        <select value={mode} onChange={(e) => setMode(e.target.value as Mode)}>
          {modes.map((m) => (
            <option key={m.value} value={m.value} disabled={m.value === 'uploaded' && !hasUpload}>{m.label}</option>
          ))}
        </select>
      </label>
      {mode !== data.mode && (
        <div className="actions">
          <Button kind="primary" type="submit" busy={save.busy}>Save</Button>
        </div>
      )}
      <ErrorText error={save.error} />
    </form>
  )
}

// CertRows are a certificate's facts, or why it cannot sign.
function CertRows({ cert }: { cert?: Cert }) {
  if (!cert?.present) {
    return (
      <div className="setting">
        <span className="setting-label">Status</span>
        <span className="badge">None</span>
        {cert?.problem && <span className="profile-signing-problem muted">{cert.problem}</span>}
      </div>
    )
  }
  return (
    <>
      <div className="setting">
        <span className="setting-label">Status</span>
        {cert.usable ? <span className="badge badge-ok">Usable</span> : <span className="badge badge-warn">Not usable</span>}
        {cert.problem && <span className="profile-signing-problem muted">{cert.problem}</span>}
      </div>
      <div className="setting"><span className="setting-label">Name</span><span className="field-value">{cert.subject}</span></div>
      <div className="setting"><span className="setting-label">Issued by</span><span className="field-value">{cert.issuer}</span></div>
      {cert.notAfter && <div className="setting"><span className="setting-label">Valid until</span><span>{when(cert.notAfter)}</span></div>}
    </>
  )
}

// Uploaded is the uploaded certificate, with Remove, and the form that
// uploads one (a .p12 or .pfx file with its password, or PEM).
function Uploaded({ data, onSaved }: { data: View; onSaved: (v: View) => void }) {
  const input = useRef<HTMLInputElement>(null)
  const [file, setFile] = useState<File | null>(null)
  const [password, setPassword] = useState('')
  const upload = useAction(async (e: FormEvent) => {
    e.preventDefault()
    if (!file) return
    const bytes = new Uint8Array(await file.arrayBuffer())
    onSaved(await api<View>('PUT', '/admin/profile-signing/certificate', { file: toB64(bytes), password }))
    setFile(null)
    setPassword('')
    if (input.current) input.current.value = ''
    toast('Uploaded')
  })
  const remove = useAction(async () => {
    if (!(await ask('Remove the uploaded certificate?', 'Remove'))) return
    onSaved(await api<View>('DELETE', '/admin/profile-signing/certificate'))
    toast('Removed')
  })
  const present = !!data.uploaded?.present
  return (
    <section className="stack" aria-label="Uploaded certificate">
      <h2 className="section-title">Uploaded certificate</h2>
      {present && (
        <>
          <CertRows cert={data.uploaded} />
          <div className="actions">
            <Button kind="secondary" icon="trash" busy={remove.busy} onClick={() => void remove.run()}>Remove</Button>
          </div>
        </>
      )}
      <form className="stack" onSubmit={(e) => void upload.run(e)} aria-label="Upload a certificate">
        <div className="setting">
          <span className="setting-label">Certificate</span>
          <span className="profile-signing-file">
            {file && <span className="field-value">{file.name}</span>}
            <Button kind="secondary" icon="upload" onClick={() => input.current?.click()}>{file ? 'Change' : 'Choose file'}</Button>
          </span>
          <input ref={input} type="file" accept=".p12,.pfx,.pem,.crt,.key" hidden aria-label="Certificate file"
            onChange={(e) => setFile(e.target.files?.[0] ?? null)} />
        </div>
        <label className="setting">
          <span className="setting-label">Password</span>
          <input type="password" autoComplete="off" value={password} onChange={(e) => setPassword(e.target.value)} />
        </label>
        <div className="actions">
          <Button kind="primary" type="submit" icon="upload" busy={upload.busy} disabled={!file}>Upload</Button>
        </div>
        <ErrorText error={upload.error ?? remove.error} />
      </form>
    </section>
  )
}
