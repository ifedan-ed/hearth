// The dialog security changes ask for: Shell.tsx mounts it, as its own
// chunk, only while a confirmation is asked, so no first page carries it.
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Boot } from '../api/client'
import { Button, Dialog, ErrorText, Field } from '../ui/ui'

// ConfirmPassword is asked before security changes when the last
// confirmation is too old (the API answers confirm_required). Signed in
// through the organisation's provider (sso), the person may confirm by
// signing in there again, in a window of its own that reports back
// (NoAccess.tsx, /signin/sso/done); an account without a password of its own
// confirms only so. Signed in with Kerberos, a fresh ticket confirms.
// Someone with a passkey may use it instead of the password (as opening
// hidden photos asks, like the iPhone's locked album): the prompt is
// fetched as the dialog opens, and the button shows only when the server
// gave one; the browser's prompt itself waits for the press (Safari asks
// for one).
export default function ConfirmPassword({ open, done, sso, kerberos, noPassword }: { open: boolean; done: (ok: boolean, b?: Boot) => void; sso?: string; kerberos: boolean; noPassword: boolean }) {
  const [password, setPassword] = useState('')
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const [passkey, setPasskey] = useState<unknown>(null)
  // A prompt is good once: fetched as the dialog opens and after a failed try.
  const prompt = () => api<{ options?: unknown }>('POST', '/auth/confirm/passkey/begin').then((r) => r.options ?? null, () => null)
  useEffect(() => {
    if (!open || !('PublicKeyCredential' in window)) return
    let live = true
    void prompt().then((o) => live && setPasskey(o))
    return () => { live = false; setPasskey(null) }
  }, [open])
  // attempt runs one way of confirming: done with the Boot it answers,
  // or its refusal shown (renew: a failed passkey used its prompt up, so
  // a new one is fetched).
  const attempt = async (confirm: () => Promise<Boot>, renew = false) => {
    setBusy(true)
    setError(null)
    try {
      done(true, await confirm())
      setPassword('')
    } catch (err) {
      // A passkey's prompt put away by the person is not a failure.
      setError(err instanceof DOMException ? null : err)
      if (renew) setPasskey(await prompt())
    } finally {
      setBusy(false)
    }
  }
  const byPasskey = () => attempt(async () => {
    const { get } = await import('../lib/webauthn')
    return api<Boot>('POST', '/auth/confirm/passkey/finish', await get(passkey as Parameters<typeof get>[0]))
  }, true)
  useEffect(() => {
    if (!open || !sso) return
    const heard = (e: MessageEvent) => {
      if (e.origin !== location.origin || typeof e.data?.hearthSSO !== 'boolean') return
      void api<Boot>('GET', '/auth/me').then((b) => b.confirmed && done(true, b), setError)
    }
    addEventListener('message', heard)
    return () => removeEventListener('message', heard)
  }, [open, sso, done])
  const viaSSO = () => window.open('/api/v1/auth/sso/start?confirm=1', 'hearth-sso', 'popup,width=520,height=680')
  // A Kerberos session confirms with a fresh ticket of its own account:
  // one request, answered by the browser (HTTP Negotiate).
  const byKerberos = () => attempt(() => api<Boot>('POST', '/auth/confirm/kerberos'))
  const submit = (e: FormEvent) => {
    e.preventDefault()
    void attempt(() => api<Boot>('POST', '/auth/confirm', { password }))
  }
  return (
    <Dialog open={open} title={noPassword ? "Confirm it's you" : "Confirm your password"} onClose={() => { setPassword(''); setError(null); done(false) }}>
      <form onSubmit={submit} className="stack">
        {!noPassword && <Field label="Password" type="password" autoComplete="current-password" required autoFocus value={password} onChange={(e) => setPassword(e.target.value)} />}
        <ErrorText error={error} />
        <div className="actions">
          {sso && <Button kind={noPassword ? 'primary' : undefined} type="button" onClick={viaSSO}>{`Confirm with ${sso}`}</Button>}
          {kerberos && <Button kind={noPassword && !sso ? 'primary' : undefined} type="button" busy={busy} onClick={() => void byKerberos()}>Confirm with Kerberos</Button>}
          {passkey !== null && <Button type="button" icon="key" busy={busy} onClick={() => void byPasskey()}>Use a passkey</Button>}
          {!noPassword && <Button kind="primary" type="submit" busy={busy}>Confirm</Button>}
        </div>
      </form>
    </Dialog>
  )
}
