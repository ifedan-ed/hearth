// Mail, the Outlook of the suite: folders of every mailbox beside the
// conversation list and the conversation, the composer above them; on a
// phone one of them at a time. The logic is Tidings' (core/), talking to
// the mail servers through Hearth; these are its screens.
//
// Routes: /mail (with ?open=<account>:<email>, ?account= and
// ?connectError= from a sign-in), /mail/compose?uri=<mailto: link> (a
// mailto: link clicked in Hearth, or the browser's handler) and
// /mail/compose?to=<address> (a person card's Send mail), /mail/settings/...,
// and /mail/compose?window=1[&draft=<account>:<email>]: the composer alone
// in a browser window of its own (its "Open in a new window").
import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import type { Boot } from '../../api/client'
import { takeFiles } from '../../lib/handover'
import { cameFrom, goBack, navigate, readdress, useSearch } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { lazyScreen } from '../../shell/modules'
import { useBackCloses } from '../../lib/viewport'
import { Icon } from '../../ui/icons'
import { AppFrame } from '../../ui/layout'
import { Loading } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { setMailInView } from '../../shell/mailNotify'
import { boot as start, follow, reloadAccounts, teardown } from './core/accounts'
import { fetchBoot, type MailBoot } from './core/api'
import { compose, composer, composeFromMailto, editDraftByRef } from './core/composer'
import { linkFromQuery } from './core/mailto'
import { composeHref } from '../../lib/mailtoLinks'
import { restoreReturn } from '../../lib/signinReturn'
import { listenForOffer } from './core/notifications'
import { useMailVersion } from './core/reactive'
import { account, connectedAccounts, emails, onError, state, threadRefOf } from './core/state'
import { openMessage } from './core/open'
import { closeThread, setAutoAdvance } from './core/store'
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
const Settings = lazyScreen(() => import('./Settings'))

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

/** A mailto: link opened before the person had a mailbox: composed once one is added. */
let waitingLink: string | null = null

/** Start the mail state once per page; later visits reuse it. */
function startOnce(initial: MailBoot | undefined): Promise<void> {
  if (!booting) {
    // Back from the organisation's sign-in with an address too long for
    // its round trip (a long mailto: link): the rest of it.
    restoreReturn()
    const params = new URLSearchParams(location.search)
    booting = (async () => start(initial ?? await fetchBoot(), params))().catch((e) => {
      booting = null
      throw e
    })
    // The handler's address before 2026-12-03 (/mail?mailto=%s), which
    // browsers that registered it still open: the composer's address now.
    const legacy = location.pathname === '/mail' ? linkFromQuery(location.search, 'mailto') : null
    if (legacy) navigate(composeHref(legacy), true)
    // The query did its work (a sign-in coming back, a link to open); a
    // message to write is read once mail has started.
    else if (location.search && !params.get('open') && !(location.pathname === '/mail/compose' && !ownWindow)) readdress(location.pathname)
  }
  return booting
}

export default function Mail({ boot, path }: { boot: Boot; path: string }) {
  useMailVersion()
  const layout = useLayout()
  const [failed, setFailed] = useState<unknown>(null)
  const [help, setHelp] = useState(false)
  const settings = path === '/mail/settings' || path.startsWith('/mail/settings/')

  useEffect(() => {
    onError((m) => showError(m))
    const stopOffer = listenForOffer()
    let left = false
    const again = booting !== null
    startOnce(boot.mail as MailBoot | undefined).then(() => { if (!left) follow(again) }, setFailed)
    return () => {
      left = true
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
  // /mail/compose: the message a mailto: link (?uri=) or a person card
  // (?to=) asks for, from the default mailbox, once mail has started;
  // then the address is the mail screen's again. Without a mailbox the
  // address stays, under Connect, and the link waits for the first
  // mailbox added (waitingLink).
  const search = useSearch()
  const live = connectedAccounts().length > 0
  useEffect(() => {
    if (!state.booted || ownWindow) return
    if (path === '/mail/compose') {
      const to = new URLSearchParams(location.search).get('to')
      const link = linkFromQuery(location.search) ?? (to ? `mailto:${encodeURIComponent(to)}` : null)
      if (!live) {
        waitingLink = link ?? waitingLink
        return
      }
      if (link) composeFromMailto(link)
      else {
        // An open document or PDF goes in a mail of its own, never in one
        // left open (that is in Drafts); a photo may join it.
        const given = takeFiles()
        if (!given.item && composer.open) composer.draft.given = given
        else {
          void compose([], undefined, (d) => {
            d.given = given
            if (given.item) d.sentFrom = cameFrom()
          })
        }
      }
      waitingLink = null
      navigate('/mail', true)
    } else if (waitingLink && live) {
      composeFromMailto(waitingLink)
      waitingLink = null
    }
  }, [path, search, state.booted, live])
  // asked: the message a link on another screen opened. On a phone, where
  // its conversation covers the list, its Back leads to that screen.
  const asked = useRef<string | null>(null)
  const leave = useCallback(() => {
    const mail = asked.current && emails.get(asked.current)
    const from = mail && threadRefOf(mail) === state.selectedThread
    asked.current = null
    closeThread()
    if (from) goBack('/mail')
  }, [])
  // A link into a message (a notification, the top bar's search).
  useEffect(() => {
    const ref = new URLSearchParams(search).get('open')
    if (state.booted && ref && account(ref.split(':')[0])?.connected) {
      asked.current = cameFrom() && !cameFrom().startsWith('/mail') ? ref : null
      void openMessage(ref)
      // The query did its work: taken off through the router (in place,
      // the window left where it is), so useSearch hears of it and the
      // same link clicked again is a change, acted on again.
      navigate(location.pathname, true, true)
    }
  }, [search, state.booted])
  useUsable(state.booted)
  // A composer's own window: its draft (or a new message) once mail has
  // started; the window closes when the composer does and nothing is
  // still on its way out.
  useEffect(() => {
    if (!ownWindow || !state.booted) return
    if (ownWindow.draft) editDraftByRef(ownWindow.draft).catch(setFailed)
    else void compose()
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
  useShortcuts(useCallback(() => setHelp(true), []))

  // On a phone the back gesture leaves the conversation, not the app: the
  // open conversation is an overlay like the others (lib/viewport.ts), so a
  // dialog closed over it does not close it too.
  const reading = state.selectedThread !== null
  useBackCloses(layout === 'phone' && reading, leave)

  if (failed) return <AppFrame><NotNow error={failed} retry={async () => location.reload()} /></AppFrame>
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
          <Reader layout={layout} onBack={leave} />
          {layout !== 'desktop' && !reading && !composer.open && (
            <button type="button" className="mail-fab" aria-label="New message" onPointerDown={warmComposer} onClick={() => void compose()}><Icon name="pencil" size={22} /></button>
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
