// Adding a mailbox. Each mailbox signs in on its own (Hearth's own
// sign-in never opens mail by itself): type an address, and Hearth finds
// out how that server signs in (GET /mail/probe). Then the server's own
// sign-in page (OAuth), a password, app password or token for a JMAP
// server, Google's or Microsoft's sign-in for their mail, or IMAP and
// SMTP with a password, the servers filled in where they were found.
import { useState, type FormEvent } from 'react'
import { Icon } from '../../ui/icons'
import { Button, ErrorText, Field } from '../../ui/ui'
import { adoptAccount } from './core/accounts'
import * as nc from './core/api'
import { state } from './core/state'

type Step = { kind: 'address' } | { kind: 'found', probe: nc.Probe } | { kind: 'imap', imap: nc.IMAPSettings, provider?: string }

const blankIMAP = (email: string): nc.IMAPSettings => ({
  host: '', port: 993, security: 'tls', username: email, smtpHost: '', smtpPort: 465, smtpSecurity: 'tls', name: '', email,
})

const providerName: Record<string, string> = { google: 'Google', microsoft: 'Microsoft' }

export function AddAccount({ onDone }: { onDone?: () => void }) {
  const [address, setAddress] = useState('')
  const [step, setStep] = useState<Step>({ kind: 'address' })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)

  const probe = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      const p = await nc.probeServer(address.trim())
      if (p.kind === 'imap' && p.imap) setStep({ kind: 'imap', imap: p.imap, provider: p.provider })
      else if (p.kind === 'jmap') setStep({ kind: 'found', probe: p })
      else setStep({ kind: 'imap', imap: blankIMAP(address.includes('@') ? address.trim() : '') })
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  const done = async (info: nc.AccountInfo) => {
    await adoptAccount(info)
    onDone?.()
  }

  if (step.kind === 'address') {
    return (
      <form className="stack mail-add" onSubmit={probe}>
        <Field label="Email address or server" autoFocus required value={address} autoComplete="email" onChange={(e) => setAddress(e.target.value)} />
        <ErrorText error={error} />
        <div className="actions"><Button kind="primary" type="submit" busy={busy}>Continue</Button></div>
      </form>
    )
  }
  const back = <Button kind="ghost" type="button" onClick={() => { setStep({ kind: 'address' }); setError(null) }}>Back</Button>
  if (step.kind === 'found') return <JmapSignIn probe={step.probe} back={back} done={done} />
  return <IMAPForm initial={step.imap} provider={step.provider} back={back} done={done} />
}

/** A JMAP server: its own sign-in page, or a password or token. */
function JmapSignIn({ probe, back, done }: { probe: nc.Probe, back: React.ReactNode, done: (a: nc.AccountInfo) => Promise<void> }) {
  const [username, setUsername] = useState(probe.loginHint)
  const [secret, setSecret] = useState('')
  const [token, setToken] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const host = probe.server.replace(/^https?:\/\//, '')
  // A second mailbox on a server the browser is signed in to needs its
  // sign-in form, not the session it already has.
  const fresh = state.accounts.some((a) => a.server.replace(/^https?:\/\//, '') === host)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      await done(await nc.addAccount({ address: probe.server, auth: token ? 'token' : 'password', username, secret }))
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="stack mail-add">
      <div className="mail-add-server"><Icon name="mail" size={18} /><span>{host}</span></div>
      {probe.oauth && (
        <>
          <a className="btn btn-primary wide" href={nc.connectUrl({ address: probe.loginHint || probe.server, fresh })}>Sign in with {host}</a>
          <div className="or">or</div>
        </>
      )}
      <form className="stack" onSubmit={submit}>
        {!token && <Field label="User name" value={username} autoComplete="username" required onChange={(e) => setUsername(e.target.value)} />}
        <Field label={token ? 'API token' : 'Password or app password'} type="password" autoComplete="current-password" required value={secret} onChange={(e) => setSecret(e.target.value)} />
        <label className="mail-check"><input type="checkbox" checked={token} onChange={(e) => setToken(e.target.checked)} /> API token</label>
        <ErrorText error={error} />
        <div className="actions">{back}<Button kind={probe.oauth ? 'secondary' : 'primary'} type="submit" busy={busy}>Add mailbox</Button></div>
      </form>
    </div>
  )
}

/** IMAP and SMTP: the servers (found or typed) and a password; Google or Microsoft sign-in when offered. */
function IMAPForm({ initial, provider, back, done }: { initial: nc.IMAPSettings, provider?: string, back: React.ReactNode, done: (a: nc.AccountInfo) => Promise<void> }) {
  const [im, setIm] = useState<nc.IMAPSettings>({ ...initial, name: initial.name || '' })
  const [password, setPassword] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const [servers, setServers] = useState(!initial.host)
  const set = <K extends keyof nc.IMAPSettings>(k: K, v: nc.IMAPSettings[K]) => setIm({ ...im, [k]: v })
  const oauth = provider && (provider === 'google' ? state.googleAvailable : state.microsoftAvailable)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      await done(await nc.addIMAP(im, password))
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  if (!state.imapAvailable) {
    return <div className="stack mail-add"><p className="error-text">IMAP mailboxes are not available on this server</p><div className="actions">{back}</div></div>
  }
  const security = (key: 'security' | 'smtpSecurity') => (
    <div className="field"><label htmlFor={`mail-${key}`}>Security</label>
      <select id={`mail-${key}`} value={im[key]} onChange={(e) => set(key, e.target.value as nc.IMAPSettings['security'])}>
        <option value="tls">TLS</option><option value="starttls">STARTTLS</option>
        {state.plainAllowed && <option value="none">None</option>}
      </select>
    </div>
  )
  return (
    <div className="stack mail-add">
      {oauth && (
        <>
          <a className="btn btn-primary wide" href={nc.connectUrl({ address: im.email, provider })}>Sign in with {providerName[provider!]}</a>
          <div className="or">or</div>
        </>
      )}
      <form className="stack" onSubmit={submit}>
        <Field label="Email address" type="email" required value={im.email} onChange={(e) => setIm({ ...im, email: e.target.value, username: im.username === im.email ? e.target.value : im.username })} />
        <Field label="Your name" value={im.name} onChange={(e) => set('name', e.target.value)} />
        <Field label="User name" required value={im.username} autoComplete="username" onChange={(e) => set('username', e.target.value)} />
        <Field label={provider ? 'App password' : 'Password or app password'} type="password" required value={password} autoComplete="current-password" onChange={(e) => setPassword(e.target.value)} />
        {!servers && <button type="button" className="mail-link" onClick={() => setServers(true)}>{im.host} · {im.smtpHost}</button>}
        {servers && (
          <>
            <fieldset className="mail-servers">
              <legend>Incoming (IMAP)</legend>
              <div className="mail-three">
                <Field label="Server" required value={im.host} onChange={(e) => set('host', e.target.value)} />
                <Field label="Port" type="number" required value={im.port} onChange={(e) => set('port', Number(e.target.value))} />
                {security('security')}
              </div>
            </fieldset>
            <fieldset className="mail-servers">
              <legend>Outgoing (SMTP)</legend>
              <div className="mail-three">
                <Field label="Server" required value={im.smtpHost} onChange={(e) => set('smtpHost', e.target.value)} />
                <Field label="Port" type="number" required value={im.smtpPort} onChange={(e) => set('smtpPort', Number(e.target.value))} />
                {security('smtpSecurity')}
              </div>
            </fieldset>
          </>
        )}
        <ErrorText error={error} />
        <div className="actions">{back}<Button kind={oauth ? 'secondary' : 'primary'} type="submit" busy={busy}>Add mailbox</Button></div>
      </form>
    </div>
  )
}
