// The signed-out pages around an account's password and its making
// (docs/decisions.md, 2026-12-06, "Self-service sign-in"), each in the
// instance's sign-in design:
// - Create account, where the admins allow it: name, username, email and
//   a password or a passkey, then a link mailed to the address;
// - that link's page (/invite/confirm#<token>): signed in at once in the
//   browser that asked, the password asked in any other; for a passkey,
//   the passkey made there, in whichever browser opened it; "Waiting for
//   approval" where an admin lets each account in;
// - a reset link's page (/invite/reset#<token>): the new password, then signed
//   in (a second step that is not mail is still asked).
// A link's token is taken out of the address bar at once; every link
// that cannot be used reads the same.
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { api, ApiError, type Boot, type Schemas } from '../../api/client'
import { keepForMail, returnFromMail } from '../../lib/signinReturn'
import { useUsable } from '../../lib/usable'
import * as webauthn from '../../lib/webauthn'
import { dropSignup, heldSignup, keepSignup, readToken } from './flow'
import { Again, Btn, Notice, Secret, Sent, Text, type Frame } from './parts'

const usernamePattern = '[A-Za-z0-9][A-Za-z0-9._@\\-]*'

// SignupForm is Create account. email: the name typed on the sign-in
// page, when it is an address. A passkey instead of the password is
// offered where the browser has passkeys: it is made at the mailed link.
export function SignupForm({ Frame, email, onBack }: { Frame: Frame; email: string; onBack: () => void }) {
  const [f, setF] = useState({ displayName: '', username: '', email: email.includes('@') ? email : '', password: '' })
  const [passkey, setPasskey] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const [sent, setSent] = useState(false)
  useUsable()
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      const r = await api<{ browser: string }>('POST', '/auth/signup', passkey ? { ...f, password: '', passkey: true } : f)
      keepSignup(r.browser)
      keepForMail()
      setSent(true)
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  if (sent) return <Sent Frame={Frame} to={f.email} onBack={onBack} />
  return (
    <Frame title="Create account">
      <form className="sx-form" onSubmit={submit}>
        <Text label="Name" name="name" autoComplete="name" maxLength={128} autoFocus value={f.displayName} onChange={(e) => setF({ ...f, displayName: e.target.value })} />
        <Text label="Username" name="username" autoComplete="username" required maxLength={64} pattern={usernamePattern}
          autoCapitalize="none" spellCheck={false} value={f.username} onChange={(e) => setF({ ...f, username: e.target.value })} />
        <Text label="Email" name="email" type="email" autoComplete="email" required maxLength={254} autoCapitalize="none" spellCheck={false}
          value={f.email} onChange={(e) => setF({ ...f, email: e.target.value })} />
        {!passkey && <Secret label="Password" name="new-password" autoComplete="new-password" required minLength={8} maxLength={1024}
          value={f.password} onChange={(e) => setF({ ...f, password: e.target.value })} />}
        <Notice error={error} />
        <div className="sx-actions"><Btn kind="primary" type="submit" busy={busy}>Create account</Btn></div>
        <div className="sx-links">
          {webauthn.supported() && <Btn kind="quiet" disabled={busy} onClick={() => setPasskey(!passkey)}>{passkey ? 'Use a password instead' : 'Use a passkey instead'}</Btn>}
          <Btn kind="quiet" disabled={busy} onClick={onBack}>Back</Btn>
        </div>
      </form>
    </Frame>
  )
}

type Confirmed = { waiting: boolean; boot?: Boot }

// ConfirmForm is the page of the link that confirms an account's address.
export function ConfirmForm({ Frame, setBoot }: { Frame: Frame; setBoot: (b: Boot) => void }) {
  const [token] = useState(readToken)
  // What the page shows: working, the password asked, the passkey to
  // make, waiting for an admin, or a link that cannot be used.
  const [state, setState] = useState<'busy' | 'password' | 'passkey' | 'waiting' | 'gone'>('busy')
  const [password, setPassword] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const started = useRef(false)
  useUsable(state !== 'busy')

  const done = (r: Confirmed) => {
    dropSignup()
    if (r.waiting || !r.boot) setState('waiting')
    else {
      returnFromMail()
      setBoot(r.boot)
    }
  }
  const confirm = async (body: { browser?: string; password?: string }) => {
    setBusy(true)
    setError(null)
    try {
      done(await api<Confirmed>('POST', '/auth/signup/confirm', { token, ...body }))
    } catch (err) {
      if (err instanceof ApiError && err.code === 'passkey_required') setState('passkey')
      else if (err instanceof ApiError && err.code === 'password_required') setState('password')
      else if (err instanceof ApiError && err.code === 'signup_gone') { setError(err); setState('gone') }
      else { setError(err); setPassword(''); setState((s) => (s === 'busy' ? 'password' : s)) }
    } finally {
      setBusy(false)
    }
  }
  // The passkey of a sign-up that chose one, made here: the press starts
  // the prompt (browsers ask for one).
  const makePasskey = async () => {
    setBusy(true)
    setError(null)
    try {
      const opts = await api<Record<string, unknown>>('POST', '/auth/signup/passkey/begin', { token })
      const credential = await webauthn.create(opts)
      done(await api<Confirmed>('POST', '/auth/signup/passkey/finish', { token, credential }))
    } catch (err) {
      // The browser's own refusal (cancelled, timed out, no passkey
      // support there) is a DOMException: said plainly, with the way on.
      if (err instanceof ApiError && err.code === 'signup_gone') setState('gone')
      setError(err instanceof DOMException ? new ApiError(400, 'passkey_cancelled', 'No passkey was created. Select Create passkey to try again.') : err)
    } finally {
      setBusy(false)
    }
  }
  useEffect(() => {
    // Once: the link is used up by its first request.
    if (started.current) return
    started.current = true
    if (!token) {
      setError(new ApiError(404, 'signup_gone', 'This link can no longer be used'))
      setState('gone')
      return
    }
    void confirm({ browser: heldSignup() })
  }, [token]) // eslint-disable-line react-hooks/exhaustive-deps

  if (state === 'waiting') return <Frame title="Waiting for approval"><div className="sx-form" /></Frame>
  if (state === 'gone') return <Gone Frame={Frame} title="Create account" error={error} />
  if (state === 'busy') return <Frame title="Create account"><div className="sx-form" aria-busy="true" /></Frame>
  if (state === 'passkey') {
    return (
      <Frame title="Create account">
        <div className="sx-form">
          <Notice error={error} />
          <div className="sx-actions"><Btn kind="primary" busy={busy} onClick={() => void makePasskey()} autoFocus>Create passkey</Btn></div>
        </div>
      </Frame>
    )
  }
  return (
    <Frame title="Create account">
      <form className="sx-form" onSubmit={(e) => { e.preventDefault(); void confirm({ password }) }}>
        <Secret label="Password" name="password" autoComplete="current-password" required maxLength={1024} autoFocus
          value={password} onChange={(e) => setPassword(e.target.value)} />
        <Notice error={error} />
        <div className="sx-actions"><Btn kind="primary" type="submit" busy={busy}>Create account</Btn></div>
      </form>
    </Frame>
  )
}

// Gone is a link that cannot be used, with the way to the sign-in page.
function Gone({ Frame, title, error, again }: { Frame: Frame; title: string; error: unknown; again?: () => void }) {
  return (
    <Frame title={title}>
      <div className="sx-form">
        <Notice error={error} />
        {again && <Again error={error} onClick={again} />}
        <Btn kind="quiet" onClick={() => location.assign('/')}>Sign in</Btn>
      </div>
    </Frame>
  )
}

// ResetForm is a reset link's page: whose password it sets, the new
// password, Save. The first password of an account made without one is
// set the same way.
export function ResetForm({ Frame, setBoot }: { Frame: Frame; setBoot: (b: Boot) => void }) {
  const [token] = useState(readToken)
  const [info, setInfo] = useState<Schemas['ResetOpened'] | null>(null)
  const [gone, setGone] = useState<unknown>(null)
  const [password, setPassword] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  useUsable(info !== null || gone !== null)
  const open = () => {
    setGone(null)
    api<Schemas['ResetOpened']>('POST', '/auth/reset/open', { token }).then(setInfo, setGone)
  }
  useEffect(() => {
    if (token) open()
    else setGone(new ApiError(404, 'reset_gone', 'This link can no longer be used'))
    // Once per link.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [token])

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      const b = await api<Boot>('POST', '/auth/reset/finish', { token, password })
      returnFromMail()
      setBoot(b)
    } catch (err) {
      // A link that stopped working meanwhile is the page's state.
      if (err instanceof ApiError && err.code === 'reset_gone') setGone(err)
      else setError(err)
    } finally {
      setBusy(false)
    }
  }

  const title = info?.first ? 'Set password' : 'New password'
  if (gone) return <Gone Frame={Frame} title="New password" error={gone} again={open} />
  if (!info) return <Frame title="New password"><div className="sx-form" aria-busy="true" /></Frame>
  return (
    <Frame title={title}>
      <form className="sx-form" onSubmit={submit}>
        <Text label="Username" name="username" autoComplete="username" readOnly value={info.username} />
        <Secret label="Password" name="new-password" autoComplete="new-password" required minLength={8} maxLength={1024} autoFocus
          value={password} onChange={(e) => setPassword(e.target.value)} />
        <Notice error={error} />
        <div className="sx-actions"><Btn kind="primary" type="submit" busy={busy}>Save</Btn></div>
      </form>
    </Frame>
  )
}
