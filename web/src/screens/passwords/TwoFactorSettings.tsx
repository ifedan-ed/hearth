// Passwords settings, "Two-factor": the account owner's choices (Maintainer,
// 2026-11-24: never forced; docs/decisions.md, "Passwords: two-factor is
// the owner's choice" and "Passwords: security keys"), each with one plain
// sentence on what it protects against and what it costs:
//
// - Require two-factor to unlock with Hearth's sign-in: a Hearth setting,
//   enforced by the server where the vault key is released.
// - Two-step login in Bitwarden apps, one row per method Passwords offers:
//   an authenticator app, and security keys (./bw/twostep). Vaultwarden's
//   web vault, where this is normally set up, is off. A security key is
//   added on the vault's own address (./securityKey). Both methods share
//   the account's one recovery code. Vaultwarden's email method is not
//   offered: it needs Vaultwarden's mail switched on, which stops Hearth
//   making vault accounts (decisions.md).
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { api, ApiError } from '../../api/client'
import { Link } from '../../lib/router'
import { Copy } from '../../ui/copy'
import { Badge, Button, Dialog, ErrorText, Field, Loading, Switch, toast, useAction } from '../../ui/ui'
import { b64 } from './bw/bytes'
import { BwError } from './bw/crypto'
import { addKey, getSecret, keysOff, methodsOn, recoveryCode, startKey, turnOff, turnOn, type KeyRequest, type Methods, type Secret } from './bw/twostep'
import type { Vault } from './bw/vault'
import { keyPageURL, newNonce, waitForAnswer } from './securityKey'
import { deriveFor, setState, useSession, type Settings, type State } from './session'

export function TwoFactorSettings({ vault: v }: { vault: Vault }) {
  const { state } = useSession()
  if (!state) return null
  return (
    <section className="pw-set" aria-labelledby="pw-2fa">
      <h2 id="pw-2fa">Two-factor</h2>
      <RequireForUnlock vault={v} state={state} />
      {state.publicUrl && <AppsTwoStep vault={v} publicUrl={state.publicUrl} />}
    </section>
  )
}

// Option is one choice: its name and sentence on the left, its control on
// the right (below them on a phone). A group named by its title, so each
// row's controls are found by it.
function Option({ title, text, id, children }: { title: string; text: string; id: string; children: ReactNode }) {
  return (
    <div className="pw-option" role="group" aria-labelledby={id}>
      <div className="pw-option-text">
        <span id={id} className="pw-option-title">{title}</span>
        <p id={id + '-text'}>{text}</p>
      </div>
      <div className="pw-option-control">{children}</div>
    </div>
  )
}

function RequireForUnlock({ vault: v, state }: { vault: Vault; state: State }) {
  const s = state.settings
  const [needSetup, setNeedSetup] = useState(false)
  // Turning it off from a sign-in without two-factor proves the vault is
  // open with its key (the server compares it with the sealed one); it
  // is sent only while a sealed copy is kept, as the settings call asks.
  const save = useAction(async (next: Settings) => {
    const withKey = s.unlockWithSignin && !next.unlockNeedsTwoFactor
    setState(await api<State>('PUT', '/passwords/settings', { settings: next, userKey: withKey ? b64(v.userKeyBytes) : undefined }))
  })
  const change = (on: boolean) => {
    if (on && !state.twoFactorSetUp) return setNeedSetup(true)
    void save.run({ ...s, unlockNeedsTwoFactor: on })
  }
  return (
    <>
      <Option id="pw-2fa-unlock" title="Require two-factor to unlock with Hearth's sign-in"
        text="Someone who has only your Hearth password cannot open your vault. A sign-in without two-factor needs the vault password.">
        <Switch checked={s.unlockNeedsTwoFactor} disabled={save.busy || !s.unlockWithSignin} label="Require two-factor to unlock with Hearth's sign-in"
          onChange={change} />
      </Option>
      {needSetup && !state.twoFactorSetUp && (
        <p className="pw-note" role="status">Set up two-factor first. <Link href="/settings/security">Settings, Security</Link></p>
      )}
      <ErrorText error={save.error} />
    </>
  )
}

type Method = keyof Methods
type Open = { method: Method; on: boolean } | null

// AppsTwoStep: the methods of two-step login for Bitwarden's apps, their
// state read from Vaultwarden (one call) when the page opens.
function AppsTwoStep({ vault: v, publicUrl }: { vault: Vault; publicUrl: string }) {
  const [on, setOn] = useState<Methods | null>(null)
  const [open, setOpen] = useState<Open>(null)
  const load = useAction(async () => setOn(await methodsOn()))
  useEffect(() => {
    void load.run()
    // Once per opening of the page; the dialogs report changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  const set = (m: Method, value: boolean) => setOn((o) => (o ? { ...o, [m]: value } : o))
  const close = () => setOpen(null)
  const is = (method: Method, turnOn: boolean) => open?.method === method && open.on === turnOn
  const control = (m: Method) => {
    if (on === null) return load.error ? <ErrorText error={load.error} /> : <Loading />
    return (
      <div className="pw-option-state">
        <Badge tone={on[m] ? 'ok' : 'neutral'}>{on[m] ? 'On' : 'Off'}</Badge>
        {m === 'keys' && on.keys && <Button onClick={() => setOpen({ method: 'keys', on: true })}>Add a key</Button>}
        <Button onClick={() => setOpen({ method: m, on: !on[m] })}>{on[m] ? 'Turn off' : 'Turn on'}</Button>
      </div>
    )
  }
  return (
    <>
      <h3 className="pw-set-sub">Two-step login in Bitwarden apps</h3>
      <Option id="pw-2fa-totp" title="Authenticator app"
        text="Bitwarden apps also ask for a code from an authenticator app, so the vault password alone cannot sign in.">
        {control('authenticator')}
      </Option>
      <Option id="pw-2fa-keys" title="Security keys"
        text="Bitwarden apps also ask for a security key or passkey, so the vault password alone cannot sign in.">
        {control('keys')}
      </Option>
      <AuthenticatorDialog open={is('authenticator', true)} vault={v} onClose={close} onDone={() => set('authenticator', true)} />
      <KeyDialog open={is('keys', true)} vault={v} publicUrl={publicUrl} onClose={close} onDone={() => set('keys', true)} />
      <OffDialog open={is('authenticator', false)} title="Turn off the authenticator app" vault={v} off={turnOff} onClose={close}
        onDone={() => { set('authenticator', false); close(); toast('Authenticator app off') }} />
      <OffDialog open={is('keys', false)} title="Turn off security keys" vault={v} off={keysOff} onClose={close}
        onDone={() => { set('keys', false); close(); toast('Security keys off') }} />
    </>
  )
}

// withHash runs a call that needs the vault password's hash, reading
// Vaultwarden's refusal of it (a 400 through the relay) as what the
// person typed wrong.
async function withHash<T>(v: Vault, password: string, fn: (hash: string) => Promise<T>): Promise<T> {
  const { hash, stretched } = await deriveFor(password, v.email, v.kdf)
  stretched.raw.fill(0)
  try {
    return await fn(hash)
  } catch (e) {
    if (e instanceof ApiError && e.status === 400) throw new BwError('Wrong vault password')
    throw e
  }
}

// Recovery is the last step of turning a method on: the account's one
// recovery code (the same for both methods), shown once.
function Recovery({ code, onClose }: { code: string; onClose: () => void }) {
  return (
    <div className="stack">
      <p>Keep this recovery code somewhere safe: it signs in without your authenticator app or security key and turns two-step login off. It is shown only now.</p>
      <Copy value={code} label="Recovery code" />
      <div className="actions"><Button kind="primary" onClick={onClose}>Done</Button></div>
    </div>
  )
}

// Unread is a method that is on, whose recovery code could not be read:
// asked for again.
function Unread({ hash, onCode }: { hash: string; onCode: (code: string) => void }) {
  const read = useAction(async () => onCode(await recoveryCode(hash)))
  return (
    <div className="stack">
      <p role="status">Two-step login is on. Its recovery code could not be read.</p>
      <ErrorText error={read.error} />
      <div className="actions"><Button kind="primary" busy={read.busy} onClick={() => void read.run()}>Try again</Button></div>
    </div>
  )
}

// PasswordForm is a dialog's first step: any fields the step needs, then
// the vault password (its hash proves to Vaultwarden that the owner is
// asking).
function PasswordForm({ pw, setPw, ready = true, run, busy, error, action, kind = 'primary', children }: {
  pw: string; setPw: (s: string) => void; ready?: boolean; run: () => void; busy: boolean; error: unknown; action: string
  kind?: 'primary' | 'danger'; children?: ReactNode
}) {
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); if (pw && ready) run() }}>
      {children}
      <Field label="Vault password" type="password" autoComplete="current-password" value={pw} onChange={(e) => setPw(e.target.value)} autoFocus={!children} />
      <ErrorText error={error} />
      <div className="actions"><Button kind={kind} type="submit" busy={busy} disabled={!pw || !ready}>{action}</Button></div>
    </form>
  )
}

// AuthenticatorDialog: the vault password, then the QR code and a code
// from the app, then the recovery code.
function AuthenticatorDialog({ open, vault: v, onClose, onDone }: { open: boolean; vault: Vault; onClose: () => void; onDone: () => void }) {
  const [pw, setPw] = useState('')
  const [hash, setHash] = useState('')
  const [secret, setSecret] = useState<(Secret & { qr: string }) | null>(null)
  const [code, setCode] = useState('')
  const [recovery, setRecovery] = useState('')
  const [unread, setUnread] = useState('')
  const start = useAction(async () => {
    await withHash(v, pw, async (h) => {
      const s = await getSecret(h)
      const { qr } = await api<{ qr: string }>('POST', '/passwords/two-step/qr', { key: s.key })
      setHash(h)
      setSecret({ ...s, qr })
      setPw('')
    })
  })
  const confirm = useAction(async () => {
    try {
      const r = await turnOn(hash, secret!, code)
      setRecovery(r)
      setUnread(r ? '' : hash)
    } catch (e) {
      if (e instanceof ApiError && e.status === 400) throw new BwError('That code is not right. Try the next one')
      throw e
    }
    setHash('')
    setSecret(null)
    onDone()
  })
  const close = () => {
    setPw('')
    setHash('')
    setSecret(null)
    setCode('')
    setRecovery('')
    setUnread('')
    start.setError(null)
    confirm.setError(null)
    onClose()
  }
  return (
    <Dialog open={open} title="Authenticator app" onClose={close}>
      {recovery ? <Recovery code={recovery} onClose={close} /> : unread ? <Unread hash={unread} onCode={setRecovery} /> : secret ? (
        <form className="stack" onSubmit={(e) => { e.preventDefault(); if (code) void confirm.run() }}>
          <img className="pw-qr" alt="QR code for the authenticator app" src={'data:image/svg+xml;utf8,' + encodeURIComponent(secret.qr)} width={200} height={200} />
          <Copy value={secret.key.replace(/(.{4})(?=.)/g, '$1 ')} label="Secret" />
          <Field label="Code" inputMode="numeric" autoComplete="one-time-code" required maxLength={7} value={code} onChange={(e) => setCode(e.target.value)} autoFocus />
          <ErrorText error={confirm.error} />
          <div className="actions"><Button kind="primary" type="submit" busy={confirm.busy} disabled={!code}>Turn on</Button></div>
        </form>
      ) : (
        <PasswordForm pw={pw} setPw={setPw} run={() => void start.run()} busy={start.busy} error={start.error} action="Continue" />
      )}
    </Dialog>
  )
}

// KeyDialog adds a security key: the key's name and the vault password;
// then the key page on the vault's address, opened in a new tab by the
// person's click (a phone's browser opens a tab only for a click), which
// sends the browser's answer back (./securityKey); then the recovery
// code. Each attempt asks Vaultwarden for a new challenge.
function KeyDialog({ open, vault: v, publicUrl, onClose, onDone }: { open: boolean; vault: Vault; publicUrl: string; onClose: () => void; onDone: () => void }) {
  const [pw, setPw] = useState('')
  const [name, setName] = useState('')
  const [url, setUrl] = useState('')
  const [opened, setOpened] = useState(false)
  const [recovery, setRecovery] = useState('')
  const [unread, setUnread] = useState('')
  const waiting = useRef<AbortController | null>(null)
  const stopWaiting = () => {
    waiting.current?.abort()
    waiting.current = null
  }
  // The answer goes to Vaultwarden as soon as it arrives; a refusal (the
  // challenge ran out, or a later attempt replaced it) starts over.
  const finish = useAction(async (hash: string, req: KeyRequest, answer: unknown) => {
    try {
      const r = await addKey(hash, req, name.trim(), answer)
      setRecovery(r)
      setUnread(r ? '' : hash)
      onDone()
    } catch (e) {
      if (e instanceof ApiError && e.status === 400) throw new BwError('The key was not added. Try again')
      throw e
    } finally {
      setUrl('')
      setOpened(false)
    }
  })
  const start = useAction(async () => {
    await withHash(v, pw, async (hash) => {
      const req = await startKey(hash)
      const nonce = newNonce()
      stopWaiting()
      const ctl = new AbortController()
      waiting.current = ctl
      void waitForAnswer(nonce, ctl.signal).then((answer) => {
        waiting.current = null
        void finish.run(hash, req, answer)
      })
      setUrl(keyPageURL(publicUrl, nonce, req.options))
      setPw('')
    })
  })
  // Closing the page stops waiting.
  useEffect(() => stopWaiting, [])
  const close = () => {
    stopWaiting()
    setPw('')
    setName('')
    setUrl('')
    setOpened(false)
    setRecovery('')
    setUnread('')
    start.setError(null)
    finish.setError(null)
    onClose()
  }
  return (
    <Dialog open={open} title="Security key" onClose={close}>
      {recovery ? <Recovery code={recovery} onClose={close} /> : unread ? <Unread hash={unread} onCode={setRecovery} /> : url ? (
        <div className="stack">
          {/* A link, not window.open: Hearth's opener policy cuts the new
              tab off anyway, and a link is never taken for a pop-up. */}
          <div className="actions">
            <a className="btn btn-primary" href={url} target="_blank" rel="noopener noreferrer" onClick={() => setOpened(true)}>Use security key</a>
          </div>
          {opened && <p className="pw-note pw-key-wait" role="status"><span className="pw-key-spin" aria-hidden="true" />Waiting for the key</p>}
        </div>
      ) : (
        <PasswordForm pw={pw} setPw={setPw} ready={!!name.trim()} run={() => void start.run()} busy={start.busy || finish.busy}
          error={start.error ?? finish.error} action="Continue">
          <Field label="Key name" required maxLength={50} value={name} onChange={(e) => setName(e.target.value)} autoFocus />
        </PasswordForm>
      )}
    </Dialog>
  )
}

// OffDialog turns one method off with the vault password.
function OffDialog({ open, title, vault: v, off, onClose, onDone }: {
  open: boolean; title: string; vault: Vault; off: (hash: string) => Promise<void>; onClose: () => void; onDone: () => void
}) {
  const [pw, setPw] = useState('')
  const act = useAction(async () => {
    await withHash(v, pw, off)
    setPw('')
    onDone()
  })
  const close = () => {
    setPw('')
    act.setError(null)
    onClose()
  }
  return (
    <Dialog open={open} title={title} onClose={close}>
      <PasswordForm pw={pw} setPw={setPw} run={() => void act.run()} busy={act.busy} error={act.error} action="Turn off" kind="danger" />
    </Dialog>
  )
}
