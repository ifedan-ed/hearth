// Linking an existing account to the organisation's identity provider
// (/signin/sso/link#<ticket>; docs/plans/organisations.md, O10a). The
// provider vouched for an address that is already an account here: the
// account's owner gives its password once (and, with an authenticator app
// or a passkey set up, a code), and from then on the provider signs
// straight in. The ticket is taken out of the address bar at once.
import { useEffect, useState, type FormEvent } from 'react'
import { api, ApiError, type Boot, type Schemas } from '../../api/client'
import { returnFromTrip } from '../../lib/signinReturn'
import { useUsable } from '../../lib/usable'
import { Again, Btn, Notice, Secret, Text, type Frame } from './parts'

function readTicket(): string {
  const t = location.hash.slice(1)
  returnFromTrip()
  return /^[A-Za-z0-9_-]{43}$/.test(t) ? t : ''
}

const gone = () => new ApiError(404, 'sso_link_gone', 'Sign in through your organisation again')

export function LinkAccountForm({ Frame, setBoot }: { Frame: Frame; setBoot: (b: Boot) => void }) {
  const [ticket] = useState(readTicket)
  const [info, setInfo] = useState<Schemas['LinkAccount'] | null>(null)
  const [lost, setLost] = useState<unknown>(null)
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  useUsable(info !== null || lost !== null)
  const open = () => {
    setLost(null)
    api<Schemas['LinkAccount']>('POST', '/auth/sso/link/info', { ticket }).then(setInfo, setLost)
  }
  useEffect(() => {
    if (ticket) open()
    else setLost(gone())
    // Once per ticket.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ticket])

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      const b = await api<Boot>('POST', '/auth/sso/link', { ticket, password, code })
      setBoot(b)
    } catch (err) {
      if (err instanceof ApiError && err.code === 'sso_link_gone') setLost(err)
      else setError(err)
    } finally {
      setBusy(false)
    }
  }

  if (lost) return <Frame title="Link your account"><div className="sx-form"><Notice error={lost} /><Again error={lost} onClick={open} /></div></Frame>
  if (!info) return <Frame title="Link your account"><div className="sx-form" aria-busy="true" /></Frame>
  return (
    <Frame title={`Link to ${info.provider}`}>
      <form className="sx-form" onSubmit={submit}>
        <Text label="Username" name="username" autoComplete="username" readOnly value={info.username} />
        <Secret label="Password" name="password" autoComplete="current-password" required autoFocus maxLength={1024}
          value={password} onChange={(e) => setPassword(e.target.value)} />
        {info.secondStep && (
          <Text label="Code" name="code" required autoComplete="one-time-code" autoCapitalize="none" spellCheck={false} maxLength={32}
            value={code} onChange={(e) => setCode(e.target.value)} />
        )}
        <Notice error={error} />
        <div className="sx-actions"><Btn kind="primary" type="submit" busy={busy}>Link and sign in</Btn></div>
      </form>
    </Frame>
  )
}
