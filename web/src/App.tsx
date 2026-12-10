// The app's top level: sign-in when signed out, the second factor when a
// sign-in is pending, the shell with its screens when signed in.
import { Suspense, useState } from 'react'
import { lazyScreen } from './shell/modules'
import { setCsrf, type Boot } from './api/client'
import { applyTheming } from './lib/theming'
import { setCurrentBoot } from './lib/boot'
import { Shell } from './Shell'
import { SignedOut } from './screens/signedOut'

// then is where to go after signing in, when a page outside the app sent
// the person here: the apps' login flow (/?then=/login/v2/flow/...) and a
// signing link whose signer must sign in (/?then=/sign/<token>). Only those
// pages are allowed, so the parameter cannot send anyone elsewhere.
function then(): string | null {
  const t = new URLSearchParams(location.search).get('then')
  return t && /^\/((index\.php\/)?login\/v2\/flow\/[A-Za-z0-9_-]+|sign\/[A-Za-z0-9_-]{20,100})$/.test(t) ? t : null
}

// A public link's pages are their own small app, loaded only for them.
const Public = lazyScreen(() => import('./screens/public/Public'))
// An end-to-end link's page (/e/<token>#<key>): its own small app too.
const ELink = lazyScreen(() => import('./screens/elink/ELink'))
// A signer's link (/sign/<token>) is its own page too, signed in or not.
const SignLink = lazyScreen(() => import('./screens/signing/SignLink'))
const signToken = /^\/sign\/([A-Za-z0-9_-]{20,100})$/.exec(location.pathname)?.[1]
// A Standard chat's link for guests (/talk/guest/<token>): its own small
// page for someone signed out (signed in, Talk opens it as a join link).
const TalkGuest = lazyScreen(() => import('./screens/talk/guest/Guest'))
const guestLink = /^\/talk\/guest\/([\w-]{22})$/.exec(location.pathname)?.[1]

// A confirmation through the organisation's provider ends at
// /signin/sso/done in the window the confirmation opened: it tells the
// page that opened it and closes (internal/sso, Shell's ConfirmPassword).
if (location.pathname === '/signin/sso/done') {
  window.opener?.postMessage({ hearthSSO: new URLSearchParams(location.search).get('ok') === '1' }, location.origin)
  if (window.opener) window.close()
  history.replaceState(null, '', '/')
}

export function App({ initial }: { initial: Boot }) {
  const [boot, setBootState] = useState<Boot>(initial)
  // An invitation's link (/invite#<token>) opens its own page, signed in
  // here or not; once it has signed the new account in, the app goes on.
  // So do a reset link (/invite/reset) and the link confirming a new
  // account's address (/invite/confirm): their paths start alike, so
  // that this one check on the first page finds all three (screens/
  // signin, Invitation, tells them apart).
  const [inviting, setInviting] = useState(() => location.pathname.startsWith('/invite'))
  // Linking an account to the organisation's provider (/signin/sso/link).
  const [linking, setLinking] = useState(() => location.pathname === '/signin/sso/link')
  const setBoot = (b: Boot) => {
    setCsrf(b.csrf)
    setCurrentBoot(b)
    // Signing in brings the person's own theme and colours.
    if (b.theming) applyTheming(b.theming)
    const next = then()
    if (b.signedIn && next) {
      location.assign(next)
      return
    }
    setBootState(b)
  }
  if (initial.signedIn && then()) {
    location.assign(then()!)
  }
  // A mailed sign-in link opened while already signed in: nothing to do
  // but drop its code from the address bar.
  if (initial.signedIn && /^\/(app\/)?signin\/code$/.test(location.pathname)) history.replaceState(null, '', '/')
  if (guestLink && !boot.signedIn && !boot.pending) return <Suspense fallback={null}><TalkGuest link={guestLink} /></Suspense>
  if (signToken) return <Suspense fallback={null}><SignLink token={signToken} /></Suspense>
  if (initial.public) return <Suspense fallback={null}><Public boot={initial.public} /></Suspense>
  if (initial.elink) return <Suspense fallback={null}><ELink boot={initial.elink} /></Suspense>
  // An invitation under a two-factor policy goes on to the setup step.
  if (inviting && !boot.setup) return <SignedOut invite setBoot={(b) => { setInviting(false); setBoot(b) }} />
  if (linking && !boot.signedIn && !boot.setup) return <SignedOut ssoLink setBoot={(b) => { setLinking(false); setBoot(b) }} />
  if (boot.signedIn && boot.user) return <Shell boot={boot} setBoot={setBoot} />
  return <SignedOut pending={boot.pending} setup={boot.setup} setBoot={setBoot} />
}
