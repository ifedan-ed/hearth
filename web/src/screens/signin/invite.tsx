// An invitation's page (/invite#<token>; docs/plans/organisations.md,
// O1): the address it was sent to, a name, a username and a password,
// then signed in. It is drawn in the instance's sign-in design like every
// signed-out page. The token is taken out of the address bar at once, so
// it is not left in the history; every link that cannot be used reads the
// same (the server answers them alike).
import { useEffect, useState, type FormEvent } from 'react'
import { api, ApiError, type Boot, type Schemas } from '../../api/client'
import { useUsable } from '../../lib/usable'
import { Again, Btn, Notice, Secret, Text, type Frame } from './parts'

// readInviteToken takes the link's token from the fragment, once.
function readInviteToken(): string {
  const t = location.hash.slice(1)
  history.replaceState(null, '', '/')
  return /^[A-Za-z0-9_-]{20,64}$/.test(t) ? t : ''
}

export function InviteForm({ Frame, setBoot }: { Frame: Frame; setBoot: (b: Boot) => void }) {
  const [token] = useState(readInviteToken)
  const [info, setInfo] = useState<Schemas['InviteOpened'] | null>(null)
  const [gone, setGone] = useState<unknown>(null)
  const [f, setF] = useState({ username: '', displayName: '', password: '' })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  useUsable(info !== null || gone !== null)
  const open = () => {
    setGone(null)
    if (!token) {
      setGone(new ApiError(404, 'invite_gone', 'This invitation can no longer be used'))
      return
    }
    api<Schemas['InviteOpened']>('POST', '/invite/open', { token }).then((r) => {
      setInfo(r)
      setF({ username: r.username, displayName: r.displayName, password: '' })
    }, setGone)
  }
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(open, [token])

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      setBoot(await api<Boot>('POST', '/invite/accept', { token, ...f }))
    } catch (err) {
      // A link that stopped working meanwhile (used in another tab,
      // revoked) is the page's state, not the form's.
      if (err instanceof ApiError && err.code === 'invite_gone') setGone(err)
      else setError(err)
    } finally {
      setBusy(false)
    }
  }

  if (gone) return <Frame title="Invitation"><div className="sx-form">
    <Notice error={gone} />
    <Again error={gone} onClick={open} />
  </div></Frame>
  if (!info) return <Frame title="Invitation"><div className="sx-form" aria-busy="true" /></Frame>
  return (
    <Frame title="Create your account">
      <form className="sx-form" onSubmit={submit}>
        <Text label="Email" name="email" type="email" autoComplete="email" readOnly value={info.email} />
        <Text label="Name" name="name" autoComplete="name" maxLength={128} value={f.displayName} onChange={(e) => setF({ ...f, displayName: e.target.value })} />
        <Text label="Username" name="username" autoComplete="username" required maxLength={64} pattern="[A-Za-z0-9][A-Za-z0-9._@\-]*"
          autoCapitalize="none" spellCheck={false} value={f.username} onChange={(e) => setF({ ...f, username: e.target.value })} />
        <Secret label="Password" name="new-password" autoComplete="new-password" required minLength={8} maxLength={1024} autoFocus
          value={f.password} onChange={(e) => setF({ ...f, password: e.target.value })} />
        <Notice error={error} />
        <div className="sx-actions"><Btn kind="primary" type="submit" busy={busy}>Create account</Btn></div>
      </form>
    </Frame>
  )
}
