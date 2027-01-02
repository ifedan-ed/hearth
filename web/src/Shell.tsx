// The signed-in frame around every screen: the header (shell/Header.tsx),
// the confirmation that security changes ask for (shell/ConfirmPassword.tsx,
// loaded when asked), the live event
// stream, and the open module's screen. Which screens, settings,
// search providers and widgets exist is the module registry's
// (modules/index.ts); nothing here names an app.
import { lazy, Suspense, useEffect, useState } from 'react'
import { setHooks, type Boot } from './api/client'
import { forgetDeviceKeys } from './lib/devicekeys'
import { connect, disconnect, on } from './lib/events'
// Back finds each page as it was left: importing it starts it. On the first
// page, since many screens share it: alone it was a request more on each.
import './lib/kept'
import { followInApp } from './lib/mailtoLinks'
import { navigate, usePath } from './lib/router'
import { registry } from './modules'
import { closeNotifications, startMailNotifications } from './shell/mailNotify'
import { Guard } from './shell/Guard'
import { Header } from './shell/Header'
import { loadNoAccess, NoAccess } from './shell/noaccess'
import { RegistryContext } from './shell/registry'
import { ScannerBanner } from './shell/ScannerBanner'
import { useBackCloses } from './lib/viewport'
import { inApp } from './lib/inApp'
import { setUnreadTitle, useTitle } from './lib/title'
import { Asker, Loading, Toasts } from './ui/ui'

export type ShellProps = { boot: Boot; setBoot: (b: Boot) => void }

// A two-factor policy's grace period asks once (screens/security/Due.tsx),
// fetched only when the sign-in says one runs.
const Due = lazy(() => import('./screens/security/Due'))
// An organisation's idle limit signs out after a warning
// (shell/IdleWatch.tsx), fetched only when one applies.
const IdleWatch = lazy(() => import('./shell/IdleWatch'))
// The confirmation security changes ask for (shell/ConfirmPassword.tsx),
// fetched when one is asked for: most visits never see it.
const ConfirmPassword = lazy(() => import('./shell/ConfirmPassword'))

// ended: the session is over without the person's Sign out (switched off,
// signed out elsewhere). The sign-in page says so once (screens/signin,
// readEnded; the name is written out so this does not load that chunk).
const ended = () => { try { sessionStorage.setItem('hearth.ended', '1') } catch { /* no storage: nothing is said */ } }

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
      // At the same address, which signing in again then opens.
      signedOut: () => { ended(); location.reload() },
    })
    connect()
    // The rest of the app icons load with the first app screen, in
    // parallel with its code (shell/modules.ts, lazyScreen); fetching them
    // ahead here only added a request to every dashboard.
    const stopMail = startMailNotifications(setMailUnread)
    // A reload during a Talk call comes back into it (talk/call/resume.ts):
    // only a tab that remembers one loads the call's small chunk.
    if (sessionStorage.getItem('hearth.call')) void import('./screens/talk/call').then((m) => m.resume())
    const offs = [
      on('hello', (d) => setUnread(d.unread ?? 0)),
      on('notification', () => setUnread((n) => n + 1)),
      // Read, dismissed or cleared in another tab or on a phone: the
      // count left, as Hearth has it.
      // What it read or removed leaves the system's notification centre too.
      on('notifications', (c) => {
        setUnread(c.unread)
        closeNotifications(c)
      }),
      // A Talk call ringing rings on every screen: the call's small chunk
      // (screens/talk/call) loads with the first ring and hears every
      // call event after that itself.
      on('talk', (ev: { t?: string; ring?: boolean; call?: { startedBy?: number } }) => {
        if (ev?.t === 'call' && ev.ring && ev.call?.startedBy !== boot.user!.id) void import('./screens/talk/call').then((m) => m.onEvent(ev as never))
      }),
      on('session_ended', () => {
        disconnect()
        forgetDeviceKeys()
        ended()
        location.assign('/')
      }),
    ]
    return () => {
      offs.forEach((f) => f())
      stopMail()
      disconnect()
    }
  }, [])

  // Signing out is with the code that switches accounts (shell/signout.ts),
  // off the first page.
  const signOut = (idle?: boolean) => loadNoAccess().then((m) => m.signOut(idle))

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
  // Every screen has its app's name until it says one of its own. A phone
  // app shows the name of the file it opens already: not "Office" meanwhile.
  useTitle(!(inApp && mod?.kind === 'part') && mod?.name)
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
    : <NoAccess path={path} />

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
      {confirming !== null && (
        <Suspense fallback={null}>
          <ConfirmPassword
            sso={boot.sso?.name}
            kerberos={!!boot.kerberos}
            noPassword={!!boot.user!.noPassword}
            open
            done={(ok, b) => {
              if (b) setBoot(b)
              confirming?.(ok)
              setConfirming(null)
            }}
          />
        </Suspense>
      )}
      <Toasts />
      <Asker />
      {boot.user!.isAdmin && <ScannerBanner />}
      {boot.twoFactorDue && <Suspense fallback={null}><Due due={boot.twoFactorDue} /></Suspense>}
      {!!boot.idleMinutes && <Suspense fallback={null}><IdleWatch minutes={boot.idleMinutes} signOut={signOut} /></Suspense>}
    </div>
    </RegistryContext.Provider>
  )
}

