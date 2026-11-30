// Mail, the Outlook of the suite: folders of every mailbox beside the
// conversation list and the conversation, the composer above them; on a
// phone one of them at a time. The logic is Tidings' (core/), talking to
// the mail servers through Hearth; these are its screens.
//
// Routes: /mail (with ?open=<account>:<email>, ?mailto=, ?account= and
// ?connectError= from a sign-in), /mail/compose?to=, /mail/settings/...,
// and /mail/compose?window=1[&draft=<account>:<email>]: the composer alone
// in a browser window of its own (its "Open in a new window").
import { lazy, Suspense, useCallback, useEffect, useState } from 'react'
import type { Boot } from '../../api/client'
import { navigate, useSearch } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { useBackCloses } from '../../lib/viewport'
import { Icon } from '../../ui/icons'
import { AppFrame } from '../../ui/layout'
import { Loading } from '../../ui/ui'
import { setMailInView } from '../../shell/mailNotify'
import { boot as start, reloadAccounts, teardown } from './core/accounts'
import { fetchBoot, type MailBoot } from './core/api'
import { compose, composer, composeFromMailto, editDraftByRef } from './core/composer'
import { listenForOffer } from './core/notifications'
import { useMailVersion } from './core/reactive'
import { account, onError, state } from './core/state'
import { closeThread, openEmail, setAutoAdvance } from './core/store'
import { showError } from './core/toast'
import { useShortcuts } from './shortcuts'
import { Sidebar } from './Sidebar'
import { MessageList } from './MessageList'
import { Reader } from './Reader'
import { Connect } from './Connect'
import { MailToasts, Shortcuts } from './parts'
import { loadComposer, warmComposer } from './composerCode'
import './mail.css'

// The composer and settings load on first use: most visits only read.
const Composer = lazy(loadComposer)
const Settings = lazy(() => import('./Settings'))

export type Layout = 'desktop' | 'tablet' | 'phone'

/**
 * This page is a composer's own window: read once, from the address the
 * window was opened at (the boot strips the query afterwards).
 */
const ownWindow = (() => {
  const p = new URLSearchParams(location.search)
  return location.pathname === '/mail/compose' && p.get('window') === '1' ? { draft: p.get('draft') } : null
})()

/** The layout for the window's width, following resizes. */
function useLayout(): Layout {
  const get = (): Layout => (innerWidth <= 720 ? 'phone' : innerWidth <= 1100 ? 'tablet' : 'desktop')
  const [l, setL] = useState(get)
  useEffect(() => {
    const on = () => setL(get())
    addEventListener('resize', on)
    return () => removeEventListener('resize', on)
  }, [])
  return l
}

let booting: Promise<void> | null = null

/** Start the mail state once per page; later visits reuse it. */
function startOnce(initial: MailBoot | undefined): Promise<void> {
  if (!booting) {
    const params = new URLSearchParams(location.search)
    booting = (async () => start(initial ?? await fetchBoot(), params))().catch((e) => {
      booting = null
      throw e
    })
    // The query did its work (a sign-in coming back, a link to open).
    if (location.search && !params.get('open')) history.replaceState(history.state, '', location.pathname)
  }
  return booting
}

export default function Mail({ boot, path }: { boot: Boot; path: string }) {
  useMailVersion()
  const layout = useLayout()
  const [failed, setFailed] = useState('')
  const [help, setHelp] = useState(false)
  const settings = path === '/mail/settings' || path.startsWith('/mail/settings/')

  useEffect(() => {
    onError((m) => showError(m))
    const stopOffer = listenForOffer()
    startOnce(boot.mail as MailBoot | undefined).catch((e) => setFailed(e instanceof Error ? e.message : 'Mail did not start'))
    return () => {
      stopOffer()
      teardown()
      setMailInView(null)
    }
    // Start once per mount; later visits reuse the state.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  // Back from the server's own sign-in page, or another tab added one.
  useEffect(() => {
    if (state.booted && new URLSearchParams(location.search).get('account')) void reloadAccounts()
  }, [])
  // /mail/compose?to= (the person card's Send mail): the composer to them.
  useEffect(() => {
    if (path !== '/mail/compose' || !state.booted || ownWindow) return
    const to = new URLSearchParams(location.search).get('to')
    composeFromMailto(`mailto:${to ?? ''}`)
    navigate('/mail', true)
  }, [path, state.booted])
  // A link into a message (a notification, the top bar's search).
  const search = useSearch()
  useEffect(() => {
    const ref = new URLSearchParams(search).get('open')
    if (state.booted && ref && account(ref.split(':')[0])?.connected) {
      void openEmail(ref)
      history.replaceState(history.state, '', location.pathname)
    }
  }, [search, state.booted])
  useUsable(state.booted)
  // A composer's own window: its draft (or a new message) once mail has
  // started; the window closes when the composer does and nothing is
  // still on its way out.
  useEffect(() => {
    if (!ownWindow || !state.booted) return
    if (ownWindow.draft) editDraftByRef(ownWindow.draft).catch((e) => setFailed(e instanceof Error ? e.message : String(e)))
    else compose()
  }, [state.booted])
  const [opened, setOpened] = useState(false)
  useEffect(() => {
    if (!ownWindow) return
    if (composer.open) setOpened(true)
    else if (opened && composer.pending === 0) window.close()
  }, [composer.open, composer.pending, opened])

  useEffect(() => setAutoAdvance(layout !== 'phone'), [layout])
  const view = state.view
  const inView = view?.kind === 'mailbox' ? { account: view.account, mailbox: view.mailboxId } : null
  useEffect(() => setMailInView(inView), [inView?.account, inView?.mailbox])
  useEffect(() => {
    if (!settings) document.title = 'Mail - Hearth'
  }, [settings])
  useShortcuts(useCallback(() => setHelp(true), []))

  // On a phone the back gesture leaves the conversation, not the app: the
  // open conversation is an overlay like the others (lib/viewport.ts), so a
  // dialog closed over it does not close it too.
  const reading = state.selectedThread !== null
  useBackCloses(layout === 'phone' && reading, closeThread)

  if (failed) return <AppFrame><div className="app-page"><div className="error-text" role="alert">{failed}</div></div></AppFrame>
  if (!state.booted && !state.view) return <Loading />
  if (state.accounts.length === 0 && !settings) return <AppFrame><Connect /></AppFrame>
  if (ownWindow) {
    return (
      <div className="mail mail-own-window">
        {composer.open ? <Suspense fallback={<Loading />}><Composer key={composer.generation} layout={layout} own /></Suspense> : <Loading />}
        <MailToasts />
      </div>
    )
  }

  return (
    <AppFrame className={`mail mail-${layout}${reading ? ' is-reading' : ''}${settings ? ' is-settings' : ''}`} navigation={<Sidebar />}>
      <div className="mail-body">
      {settings ? (
        <Suspense fallback={<Loading />}><Settings path={path} layout={layout} /></Suspense>
      ) : (
        <>
          <MessageList />
          <Reader layout={layout} />
          {layout !== 'desktop' && !reading && !composer.open && (
            <button type="button" className="mail-fab" aria-label="New message" onPointerDown={warmComposer} onClick={() => compose()}><Icon name="pencil" size={22} /></button>
          )}
        </>
      )}
      {composer.open && <Suspense fallback={null}><Composer key={composer.generation} layout={layout} /></Suspense>}
      <Shortcuts open={help} onClose={() => setHelp(false)} />
      <MailToasts />
      </div>
    </AppFrame>
  )
}
