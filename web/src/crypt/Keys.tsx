// One's end-to-end keys on screen: setting them up (passphrase, the
// recovery key shown once), unlocking them for this tab, changing the
// passphrase. KeysGate wraps anything that needs them unlocked.
import { useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { Link } from '../lib/router'
import { Button, ErrorText, Field, Loading } from '../ui/ui'
import { changePassphrase, groups, myIdentity, setUp, unlock, unlocked, type Identity } from './e2ee'
import './crypt.css'

// useKeys loads one's identity and whether it is unlocked in this tab.
export function useKeys() {
  const [id, setId] = useState<Identity | null | undefined>(undefined)
  const [open, setOpen] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const refresh = async () => {
    try {
      const i = await myIdentity()
      setId(i)
      setOpen(i ? await unlocked() : false)
    } catch (e) {
      setError(e)
    }
  }
  useEffect(() => {
    void refresh()
  }, [])
  return { id, open, error, refresh }
}

// NotReviewed is the plain warning every end-to-end screen carries.
export function NotReviewed() {
  return <p className="crypt-note">End-to-end encryption in Hearth has not been independently reviewed yet.</p>
}

// KeysGate shows children once one's keys are unlocked, or what is needed
// first: setting them up (in Settings) or the passphrase.
export function KeysGate({ children, why }: { children: (id: Identity) => ReactNode; why: string }) {
  const k = useKeys()
  if (k.error) return <ErrorText error={k.error} />
  if (k.id === undefined) return <Loading />
  if (k.id === null) {
    return (
      <div className="crypt-gate stack">
        <p>{why} You need encryption keys first.</p>
        <Link href="/settings/encryption" className="btn btn-primary">Set up encryption keys</Link>
      </div>
    )
  }
  if (!k.open) return <UnlockForm id={k.id} why={why} onOpen={() => void k.refresh()} />
  return <>{children(k.id)}</>
}

// UnlockForm asks for the passphrase (or the recovery key) to unlock one's
// keys for this tab.
export function UnlockForm({ id, why, onOpen }: { id: Identity; why?: string; onOpen: () => void }) {
  const [secret, setSecret] = useState('')
  const [recovery, setRecovery] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      await unlock(id, recovery ? { recoveryKey: secret } : { passphrase: secret })
      onOpen()
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <form className="crypt-gate stack" onSubmit={submit}>
      {why && <p>{why}</p>}
      <Field label={recovery ? 'Recovery key' : 'Encryption passphrase'} type={recovery ? 'text' : 'password'} autoComplete="off"
        value={secret} onChange={(e) => setSecret(e.target.value)} required autoFocus spellCheck={false} />
      <ErrorText error={error} />
      <div className="actions">
        <Button kind="ghost" type="button" onClick={() => { setRecovery(!recovery); setSecret('') }}>{recovery ? 'Use the passphrase' : 'Use the recovery key'}</Button>
        <Button kind="primary" type="submit" busy={busy}>Unlock</Button>
      </div>
    </form>
  )
}

// KeysSettings is the Encryption section of Settings.
export function KeysSettings() {
  const k = useKeys()
  const [recoveryKey, setRecoveryKey] = useState<string | null>(null)
  if (k.error) return <ErrorText error={k.error} />
  if (k.id === undefined) return <Loading />
  return (
    <div className="stack crypt-settings">
      <h3>End-to-end encryption keys</h3>
      {recoveryKey ? <RecoveryShown text={recoveryKey} onDone={() => { setRecoveryKey(null); void k.refresh() }} />
        : k.id === null ? <SetUp onDone={setRecoveryKey} />
        : <Existing id={k.id} open={k.open} refresh={() => void k.refresh()} onReset={setRecoveryKey} />}
      <NotReviewed />
    </div>
  )
}

function SetUp({ onDone, replace }: { onDone: (recoveryKey: string) => void; replace?: boolean }) {
  const [p1, setP1] = useState('')
  const [p2, setP2] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const short = p1.length > 0 && p1.length < 10
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (p1 !== p2 || short) return
    setBusy(true)
    setError(null)
    try {
      onDone((await setUp(p1, replace)).recoveryKey)
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <form className="stack" onSubmit={submit}>
      <p className="muted">Your passphrase unlocks your keys on this device. Hearth never receives it and cannot reset it.</p>
      <Field label="Passphrase" type="password" autoComplete="new-password" value={p1} onChange={(e) => setP1(e.target.value)} required
        error={short ? 'At least 10 characters' : undefined} />
      <Field label="Passphrase again" type="password" autoComplete="new-password" value={p2} onChange={(e) => setP2(e.target.value)} required
        error={p2 && p1 !== p2 ? 'Not the same' : undefined} />
      <ErrorText error={error} />
      <div className="actions"><Button kind="primary" type="submit" busy={busy}>{replace ? 'Make new keys' : 'Set up keys'}</Button></div>
    </form>
  )
}

function RecoveryShown({ text, onDone }: { text: string; onDone: () => void }) {
  const [kept, setKept] = useState(false)
  return (
    <div className="stack">
      <p>Your recovery key. It is shown only now: keep it somewhere safe. With your passphrase forgotten, only this opens your encrypted files.</p>
      <code className="crypt-recovery" data-testid="recovery-key">{text}</code>
      <label className="row"><input type="checkbox" checked={kept} onChange={(e) => setKept(e.target.checked)} /> I have kept my recovery key</label>
      <div className="actions"><Button kind="primary" disabled={!kept} onClick={onDone}>Done</Button></div>
    </div>
  )
}

function Existing({ id, open, refresh, onReset }: { id: Identity; open: boolean; refresh: () => void; onReset: (r: string) => void }) {
  const [mode, setMode] = useState<null | 'pass' | 'reset'>(null)
  return (
    <div className="stack">
      <dl className="kv">
        <dt>Fingerprint</dt><dd><code className="crypt-fp">{groups(id.fingerprint)}</code></dd>
        <dt>On this tab</dt><dd>{open ? 'Unlocked' : 'Locked'}</dd>
      </dl>
      <p className="muted">People you share with can compare this fingerprint with what their screen shows for you.</p>
      {!open && <UnlockForm id={id} onOpen={refresh} />}
      <div className="actions">
        <Button onClick={() => setMode(mode === 'pass' ? null : 'pass')}>Change passphrase</Button>
        <Button kind="danger" onClick={() => setMode(mode === 'reset' ? null : 'reset')}>Make new keys</Button>
      </div>
      {mode === 'pass' && <NewPassphrase id={id} onDone={() => setMode(null)} />}
      {mode === 'reset' && (
        <div className="stack">
          <p className="error-text">New keys cannot open what the old ones encrypted: folders shared with you must be shared again, and your own end-to-end folders become unreadable.</p>
          <SetUp replace onDone={onReset} />
        </div>
      )}
    </div>
  )
}

function NewPassphrase({ id, onDone }: { id: Identity; onDone: () => void }) {
  const [old, setOld] = useState('')
  const [next, setNext] = useState('')
  const [byRecovery, setByRecovery] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (next.length < 10) return
    setBusy(true)
    setError(null)
    try {
      await changePassphrase(id, next, byRecovery ? { recoveryKey: old } : { old })
      onDone()
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <form className="stack" onSubmit={submit}>
      <Field label={byRecovery ? 'Recovery key' : 'Current passphrase'} type={byRecovery ? 'text' : 'password'} value={old} onChange={(e) => setOld(e.target.value)} required />
      <Field label="New passphrase" type="password" autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)} required
        error={next && next.length < 10 ? 'At least 10 characters' : undefined} />
      <ErrorText error={error} />
      <div className="actions">
        <Button kind="ghost" type="button" onClick={() => setByRecovery(!byRecovery)}>{byRecovery ? 'Use the passphrase' : 'Forgot it: use the recovery key'}</Button>
        <Button kind="primary" type="submit" busy={busy}>Save passphrase</Button>
      </div>
    </form>
  )
}
