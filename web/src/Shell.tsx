// The signed-in frame around every screen: the header (shell/Header.tsx),
// the password prompt that security changes ask for, the live event
// stream, and the open module's screen. Which screens, settings,
// search providers and widgets exist is the module registry's
// (modules/index.ts); nothing here names an app.
import { lazy, Suspense, useEffect, useState, type FormEvent } from 'react'
import { api, ApiError, setHooks, type Boot } from './api/client'
import { forgetDeviceKeys } from './lib/devicekeys'
import { connect, disconnect, on } from './lib/events'
import { followInApp } from './lib/mailtoLinks'
import { Link, navigate, usePath } from './lib/router'
import { registry } from './modules'
import { setMailRoute, setScheduleRoute } from './people/routes'
import { setUnreadTitle, startMailNotifications } from './shell/mailNotify'
import { Guard } from './shell/Guard'
import { Header } from './shell/Header'
import { RegistryContext } from './shell/registry'
import { ScannerBanner } from './shell/ScannerBanner'
import { useBackCloses } from './lib/viewport'
import { inApp } from './lib/inApp'
import { Icon } from './ui/icons'
import { Asker, Button, Dialog, ErrorText, Field, Loading, Toasts } from './ui/ui'

// A person card's "Schedule a meeting" opens the calendar's new event
// with them invited (screens/calendar/Calendar.tsx reads the address).
setScheduleRoute((email) => `/calendar/new?attendee=${encodeURIComponent(email)}`)
// Its "Send mail" opens Hearth's own composer to them.
setMailRoute((email) => `/mail/compose?to=${encodeURIComponent(email)}`)

export type ShellProps = { boot: Boot; setBoot: (b: Boot) => void }

// A two-factor policy's grace period asks once (screens/security/Due.tsx),
// fetched only when the sign-in says one runs.
const Due = lazy(() => import('./screens/security/Due'))
// An organisation's idle limit signs out after a warning
// (shell/IdleWatch.tsx), fetched only when one applies.
const IdleWatch = lazy(() => import('./shell/IdleWatch'))

export function Shell({ boot, setBoot }: ShellProps) {
  const path = usePath()
  const [unread, setUnread] = useState(boot.unread)
  // Unread inbox mail over every mailbox: the launcher's Mail tile and the
  // tab title, on every screen (new mail arrives on the event stream).
  const [mailUnread, setMailUnread] = useState(boot.mailUnread ?? 0)
  useEffect(() => setUnreadTitle(mailUnread), [mailUnread])
  const [confirming, setConfirming] = useState<((ok: boolean) => void) | null>(null)
  // mailto: links on every screen open Mail's composer, when the person
  // has Mail (lib/mailtoLinks.ts); without it the browser does as usual.
  useEffect(() => (registry.moduleFor('/mail', boot) ? followInApp() : undefined), [])
  useEffect(() => {
    setHooks({
      confirm: () => new Promise<boolean>((resolve) => setConfirming(() => resolve)),
      signedOut: () => location.assign('/'),
    })
    connect()
    // The rest of the app icons load with the first app screen, in
    // parallel with its code (shell/modules.ts, lazyScreen); fetching them
    // ahead here only added a request to every dashboard.
    const stopMail = startMailNotifications(setMailUnread)
    const offs = [
      on('hello', (d) => setUnread(d.unread ?? 0)),
      on('notification', () => setUnread((n) => n + 1)),
      // A Talk call ringing rings on every screen: the call's small chunk
      // (screens/talk/call) loads with the first ring and hears every
      // call event after that itself.
      on('talk', (ev: { t?: string; ring?: boolean; call?: { startedBy?: number } }) => {
        if (ev?.t === 'call' && ev.ring && ev.call?.startedBy !== boot.user!.id) void import('./screens/talk/call').then((m) => m.onEvent(ev as never))
      }),
      on('session_ended', () => {
        disconnect()
        forgetDeviceKeys()
        location.assign('/')
      }),
    ]
    return () => {
      offs.forEach((f) => f())
      stopMail()
      disconnect()
    }
  }, [])

  const signOut = async () => {
    // next: on to the organisation's provider's own sign-out, when the
    // admins chose that (internal/sso).
    const out = await api<{ next?: string }>('POST', '/auth/signout').catch(() => null)
    disconnect()
    forgetDeviceKeys()
    location.assign(out?.next || '/')
  }

  // A header panel (the Copilot) stays open across apps; it closes when
  // its own app is opened full screen. Where it covers the app (a phone,
  // a narrow window), opening something from it minimises it: it stays
  // mounted and hidden, so its chat (and an answer still being written)
  // is there again when the header's button brings it back.
  const [panel, setPanelOnly] = useState<string | null>(null)
  const [minimised, setMinimised] = useState(false)
  const setPanel = (id: string | null) => {
    setMinimised(false)
    setPanelOnly(id)
  }
  const panels = registry.panels(boot)
  const open = panels.find((p) => p.id === panel)
  // The module that owns the path draws the screen; its code loads on
  // first visit (Suspense shows a spinner meanwhile).
  const mod = registry.moduleFor(path, boot)
  // An address that has moved (Signing's, the Library's) opens its new
  // place, query kept, without a step in the history.
  const movedTo = registry.movedTo(path)
  useEffect(() => {
    if (movedTo) navigate(movedTo + location.search, true)
  }, [movedTo])
  useEffect(() => {
    if (mod && mod.id === panel) setPanel(null)
  }, [mod, panel])
  // On a phone the panel covers the app: back closes it.
  useBackCloses(!!open && !minimised, () => setPanel(null))
  const Panel = open?.component
  const Screen = mod?.screen
  const screen = movedTo ? <Loading /> : Screen ? <Screen boot={boot} setBoot={setBoot} path={path} />
    : <main className="app-frame no-nav"><div className="app-content"><div className="empty"><Icon name="info" /><p>Not found</p><Link href="/">Dashboard</Link></div></div></main>

  return (
    <RegistryContext.Provider value={registry}>
    <div className={`shell${Panel && !minimised ? ' with-panel' : ''}`}>
      {/* In a native app's web view the app draws the frame (lib/inApp.ts). */}
      {!inApp && <Header boot={boot} current={mod} unread={unread} setUnread={setUnread} signOut={signOut} mailUnread={mailUnread}
        panel={minimised ? null : panel} setPanel={setPanel} />}
      {/* A screen that fails says so in its place; the header stays (shell/Guard.tsx). */}
      <div className="shell-body"><Guard at={path}><Suspense fallback={<Loading />}>{screen}</Suspense></Guard></div>
      {Panel && open && (
        <aside className="side-panel" aria-label={open.label} data-surface="panel" data-minimised={minimised || undefined} inert={minimised}>
          <Guard at={open.id}><Panel boot={boot} path={path} onClose={() => setPanel(null)} minimise={() => setMinimised(true)} /></Guard>
        </aside>
      )}
      <ConfirmPassword
        sso={boot.sso?.name}
        noPassword={!!boot.user!.noPassword}
        open={confirming !== null}
        done={(ok, b) => {
          if (b) setBoot(b)
          confirming?.(ok)
          setConfirming(null)
        }}
      />
      <Toasts />
      <Asker />
      {boot.user!.isAdmin && <ScannerBanner />}
      {boot.twoFactorDue && <Suspense fallback={null}><Due due={boot.twoFactorDue} /></Suspense>}
      {!!boot.idleMinutes && <Suspense fallback={null}><IdleWatch minutes={boot.idleMinutes} signOut={signOut} /></Suspense>}
    </div>
    </RegistryContext.Provider>
  )
}

// ConfirmPassword is asked before security changes when the last
// confirmation is too old (the API answers confirm_required). Signed in
// through the organisation's provider (sso), the person may confirm by
// signing in there again, in a window of its own that reports back
// (App.tsx, /signin/sso/done); an account without a password of its own
// confirms only so. Someone with a passkey may use it instead of the
// password (as opening hidden photos asks, like the iPhone's locked
// album): the prompt is fetched as the dialog opens, and the button
// shows only when the server gave one; the browser's prompt itself waits
// for the press (Safari asks for one).
function ConfirmPassword({ open, done, sso, noPassword }: { open: boolean; done: (ok: boolean, b?: Boot) => void; sso?: string; noPassword: boolean }) {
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
  const byPasskey = async () => {
    setBusy(true)
    setError(null)
    try {
      const { get } = await import('./lib/webauthn')
      done(true, await api<Boot>('POST', '/auth/confirm/passkey/finish', await get(passkey as Parameters<typeof get>[0])))
    } catch (err) {
      setError(err instanceof ApiError ? err : null)
      setPasskey(await prompt())
    } finally {
      setBusy(false)
    }
  }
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
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    try {
      const b = await api<Boot>('POST', '/auth/confirm', { password })
      setPassword('')
      setError(null)
      done(true, b)
    } catch (err) {
      setError(err instanceof ApiError ? err : null)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog open={open} title={noPassword ? "Confirm it's you" : "Confirm your password"} onClose={() => { setPassword(''); setError(null); done(false) }}>
      <form onSubmit={submit} className="stack">
        {!noPassword && <Field label="Password" type="password" autoComplete="current-password" required autoFocus value={password} onChange={(e) => setPassword(e.target.value)} />}
        <ErrorText error={error} />
        <div className="actions">
          {sso && <Button kind={noPassword ? 'primary' : undefined} type="button" onClick={viaSSO}>{`Confirm with ${sso}`}</Button>}
          {passkey !== null && <Button type="button" icon="key" busy={busy} onClick={() => void byPasskey()}>Use a passkey</Button>}
          {!noPassword && <Button kind="primary" type="submit" busy={busy}>Confirm</Button>}
        </div>
      </form>
    </Dialog>
  )
}
