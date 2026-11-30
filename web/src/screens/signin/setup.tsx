// The two-factor setup step (docs/plans/organisations.md, O2): a sign-in
// held because a policy's grace period is over, or a new account invited
// under a policy. The person picks one of the ways the policy counts,
// sets it up, sees their backup codes once, and is signed in. Nothing
// else opens until then (the server's Setup access).
import { useState, type FormEvent } from 'react'
import { api, type Boot, type Schemas } from '../../api/client'
import * as webauthn from '../../lib/webauthn'
import { useUsable } from '../../lib/usable'
import { Btn, Notice, Text, type Frame } from './parts'

type Way = 'totp' | 'passkey' | 'email_code'
const wayNames: Record<Way, string> = { totp: 'Authenticator app', passkey: 'Passkey', email_code: 'Emailed codes' }

// deviceName names a new passkey after the device it was made on.
function deviceName() {
  const ua = navigator.userAgent
  return /iPhone/.test(ua) ? 'iPhone' : /iPad/.test(ua) ? 'iPad' : /Android/.test(ua) ? 'Android' : /Mac/.test(ua) ? 'Mac'
    : /Windows/.test(ua) ? 'Windows' : /Linux/.test(ua) ? 'Linux' : 'Passkey'
}

export function SetupForm({ info, Frame, setBoot }: { info: Schemas['SetupInfo']; Frame: Frame; setBoot: (b: Boot) => void }) {
  const [way, setWay] = useState<Way | null>(null)
  const [totp, setTotp] = useState<Schemas['TOTPSetup'] | null>(null)
  const [sent, setSent] = useState(false)
  const [code, setCode] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  // done: signed in, holding the answer while the backup codes are shown.
  const [done, setDone] = useState<Boot | null>(null)
  useUsable()

  const run = async (fn: () => Promise<void>) => {
    setBusy(true)
    setError(null)
    try { await fn() } catch (err) { setError(err) } finally { setBusy(false) }
  }
  const finish = (b: Boot) => (b.backupCodes?.length ? setDone(b) : setBoot(b))
  const choose = (w: Way) => void run(async () => {
    setWay(w)
    setCode('')
    if (w === 'totp') setTotp(await api<Schemas['TOTPSetup']>('POST', '/auth/setup/totp'))
    if (w === 'passkey') {
      const opts = await api<any>('POST', '/auth/setup/passkey/begin')
      const answer = await webauthn.create(opts)
      finish(await api<Boot>('POST', `/auth/setup/passkey/finish?name=${encodeURIComponent(deviceName())}`, undefined, { raw: JSON.stringify(answer) }))
    }
  })
  const send = () => void run(async () => { await api('POST', '/auth/setup/email-code'); setSent(true) })
  const verify = (e: FormEvent) => {
    e.preventDefault()
    void run(async () => {
      finish(await api<Boot>('POST', way === 'totp' ? '/auth/setup/totp/confirm' : '/auth/setup/email-code/confirm', { code: code.replace(/\s/g, '') }))
    })
  }
  const cancel = async () => {
    await api('POST', '/auth/signout').catch(() => {})
    setBoot({ signedIn: false, apps: [], unread: 0, mailUnread: 0, confirmed: false, copilot: false })
  }
  const back = <Btn kind="quiet" disabled={busy} onClick={() => { setWay(null); setTotp(null); setSent(false); setError(null) }}>Back</Btn>

  if (done) return (
    <Frame title="Backup codes">
      <div className="sx-form">
        <ul className="sx-backup-codes" aria-label="Backup codes">{done.backupCodes!.map((c) => <li key={c}>{c}</li>)}</ul>
        <div className="sx-actions"><Btn kind="primary" onClick={() => setBoot({ ...done, backupCodes: undefined })} autoFocus>Continue</Btn></div>
      </div>
    </Frame>
  )
  if (way === 'totp' && totp) return (
    <Frame title={wayNames.totp}>
      <form className="sx-form" onSubmit={verify}>
        <img className="sx-qr" alt="QR code" src={'data:image/svg+xml;utf8,' + encodeURIComponent(totp.qr)} width={180} height={180} />
        <p className="sx-secret" aria-label="Secret">{totp.secret}</p>
        <Text className="sx-code" label="Code" name="code" required autoFocus inputMode="numeric" autoComplete="one-time-code" maxLength={7}
          value={code} onChange={(e) => setCode(e.target.value.replace(/[^\d ]/g, ''))} />
        <Notice error={error} />
        <div className="sx-actions"><Btn kind="primary" type="submit" busy={busy}>Turn on</Btn></div>
        {back}
      </form>
    </Frame>
  )
  if (way === 'email_code') return (
    <Frame title={wayNames.email_code}>
      {sent ? (
        <form className="sx-form" onSubmit={verify}>
          <p className="sx-sent">{info.email}</p>
          <Text className="sx-code" label="Code" name="code" required autoFocus inputMode="numeric" autoComplete="one-time-code" maxLength={6}
            value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, '').slice(0, 6))} />
          <Notice error={error} />
          <div className="sx-actions"><Btn kind="primary" type="submit" busy={busy}>Turn on</Btn></div>
          <Btn kind="quiet" disabled={busy} onClick={send}>Send again</Btn>
          {back}
        </form>
      ) : (
        <div className="sx-form">
          <p className="sx-sent">{info.email}</p>
          <Btn kind="primary" busy={busy} onClick={send} autoFocus>Send code</Btn>
          <Notice error={error} />
          {back}
        </div>
      )}
    </Frame>
  )
  return (
    <Frame title="Set up two-factor">
      <div className="sx-form">
        <div className="sx-ways-in">
          {(info.methods as Way[]).filter((m) => m in wayNames && (m !== 'passkey' || webauthn.supported())).map((m, i) => (
            <Btn key={m} kind={i === 0 ? 'primary' : 'secondary'} busy={busy && way === m} disabled={busy} onClick={() => choose(m)}>{wayNames[m]}</Btn>
          ))}
        </div>
        <Notice error={error} />
      </div>
      <div className="sx-ways"><Btn kind="quiet" disabled={busy} onClick={() => void cancel()}>Cancel</Btn></div>
    </Frame>
  )
}
