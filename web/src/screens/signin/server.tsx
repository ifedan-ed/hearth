// The page of a link that invites somebody of another server
// (/invite/server?token=; internal/talk invites.go): they name their own
// server and go on to its page for accepting. For a server without one,
// the invitation as text, to put in there.
import { useEffect, useState, type FormEvent } from 'react'
import { api, ApiError, type Schemas } from '../../api/client'
import { useUsable } from '../../lib/usable'
import { Again, Btn, Notice, Text, type Frame } from './parts'

export function ServerForm({ Frame }: { Frame: Frame }) {
  const [at] = useState(() => `/server-invites/open/${encodeURIComponent(new URLSearchParams(location.search).get('token') || '-')}`)
  const [info, setInfo] = useState<Schemas['TalkOpenInvitation'] | null>(null)
  const [gone, setGone] = useState<unknown>(null)
  const [server, setServer] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  useUsable(info !== null || gone !== null)
  const open = () => {
    setGone(null)
    api<Schemas['TalkOpenInvitation']>('GET', at).then(setInfo, setGone)
  }
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(open, [at])

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      location.assign((await api<{ url: string }>('GET', `${at}/dialog?server=${encodeURIComponent(server)}`)).url)
    } catch (err) {
      setError(err)
      setBusy(false)
    }
  }

  if (gone) return <Frame title="Invitation"><div className="sx-form"><Notice error={gone} /><Again error={gone} onClick={open} /></div></Frame>
  if (!info) return <Frame title="Invitation"><div className="sx-form" aria-busy="true" /></Frame>
  return (
    <Frame title={`Invitation from ${info.name}`}>
      <form className="sx-form" onSubmit={submit}>
        <Text label="Your server" name="server" required autoFocus maxLength={400} inputMode="url" autoCapitalize="none" autoComplete="off" spellCheck={false}
          value={server} onChange={(e) => setServer(e.target.value)} />
        <Notice error={error} />
        {error instanceof ApiError && error.code === 'server_no_invites' && <Text label="Code" readOnly value={info.code} onFocus={(e) => e.target.select()} />}
        <div className="sx-actions"><Btn kind="primary" type="submit" busy={busy}>Continue</Btn></div>
      </form>
    </Frame>
  )
}
