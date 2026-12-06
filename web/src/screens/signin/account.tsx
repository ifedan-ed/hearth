// The signed-out pages around an account's password and its making
// (docs/decisions.md, 2026-12-06, "Self-service sign-in"), each in the
// instance's sign-in design:
// - Create account, where the admins allow it: name, username, email and
//   password, then a link mailed to the address;
// - that link's page (/invite/confirm#<token>): signed in at once in the
//   browser that asked, the password asked in any other, "Waiting for
//   approval" where an admin lets each account in;
// - a reset link's page (/invite/reset#<token>): the new password, then signed
//   in (a second step that is not mail is still asked).
// A link's token is taken out of the address bar at once; every link
// that cannot be used reads the same.
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { api, ApiError, type Boot, type Schemas } from '../../api/client'
import { useUsable } from '../../lib/usable'
import { dropSignup, heldSignup, keepSignup, readToken } from './flow'
import { Btn, Notice, Secret, Sent, Text, type Frame } from './parts'

const usernamePattern = '[A-Za-z0-9][A-Za-z0-9._@\\-]*'

// SignupForm is Create account. email: the name typed on the sign-in
// page, when it is an address.
export function SignupForm({ Frame, email, onBack }: { Frame: Frame; email: string; onBack: () => void }) {
  const [f, setF] = useState({ displayName: '', username: '', email: email.includes('@') ? email : '', password: '' })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const [sent, setSent] = useState(false)
  useUsable()
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      const r = await api<{ browser: string }>('POST', '/auth/signup', f)
      keepSignup(r.browser)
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
        <Secret label="Password" name="new-password" autoComplete="new-password" required minLength={8} maxLength={1024}
          value={f.password} onChange={(e) => setF({ ...f, password: e.target.value })} />
        <Notice error={error} />
        <div className="sx-actions"><Btn kind="primary" type="submit" busy={busy}>Create account</Btn></div>
        <Btn kind="quiet" disabled={busy} onClick={onBack}>Back</Btn>
      </form>
    </Frame>
  )
}

type Confirmed = { waiting: boolean; boot?: Boot }

// ConfirmForm is the page of the link that confirms an account's address.
export function ConfirmForm({ Frame, setBoot }: { Frame: Frame; setBoot: (b: Boot) => void }) {
  const [token] = useState(readToken)
  // What the page shows: working, the password asked, waiting for an
  // admin, or a link that cannot be used.
  const [state, setState] = useState<'busy' | 'password' | 'waiting' | 'gone'>('busy')
  const [password, setPassword] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const started = useRef(false)
  useUsable(state !== 'busy')

  const confirm = async (body: { browser?: string; password?: string }) => {
    setBusy(true)
    setError(null)
    try {
      const r = await api<Confirmed>('POST', '/auth/signup/confirm', { token, ...body })
      dropSignup()
      if (r.waiting || !r.boot) setState('waiting')
      else setBoot(r.boot)
    } catch (err) {
      if (err instanceof ApiError && err.code === 'password_required') setState('password')
      else if (err instanceof ApiError && err.code === 'signup_gone') { setError(err); setState('gone') }
      else { setError(err); setPassword(''); setState((s) => (s === 'busy' ? 'password' : s)) }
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
function Gone({ Frame, title, error }: { Frame: Frame; title: string; error: unknown }) {
  return (
    <Frame title={title}>
      <div className="sx-form">
        <Notice error={error} />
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
  useEffect(() => {
    if (!token) {
      setGone(new ApiError(404, 'reset_gone', 'This link can no longer be used'))
      return
    }
    api<Schemas['ResetOpened']>('POST', '/auth/reset/open', { token }).then(setInfo, setGone)
  }, [token])

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      setBoot(await api<Boot>('POST', '/auth/reset/finish', { token, password }))
    } catch (err) {
      // A link that stopped working meanwhile is the page's state.
      if (err instanceof ApiError && err.code === 'reset_gone') setGone(err)
      else setError(err)
    } finally {
      setBusy(false)
    }
  }

  const title = info?.first ? 'Set password' : 'New password'
  if (gone) return <Gone Frame={Frame} title="New password" error={gone} />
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
