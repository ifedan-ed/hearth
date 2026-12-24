// The web app starts here: it reads the first screen's data the server put
// in the page (internal/web) and draws at once, with no request first.
import { createRoot } from 'react-dom/client'
import { setCsrf, type Boot } from './api/client'
import { currentBoot, setCurrentBoot } from './lib/boot'
import { App } from './App'
import { installErrorReporting } from './lib/errors'
import { cleanAddress, watchCode } from './lib/stale'
import { Guard } from './shell/Guard'
import { setTheming } from './lib/theming'
import { startSignedOut } from './screens/signedOut'
import { installViewport } from './lib/viewport'
import { installAppBridge, markInApp } from './lib/inApp'
import { whenIdle } from './lib/idle'
import { navigate } from './lib/router'
import { loadLayout } from './home/load'
import './styles.css'
// After the shared rules, so the header's own win at equal weight.
import './shell/header.css'

installErrorReporting()
// Code that cannot be fetched loads the page again, once; a page that
// came by such a load takes its mark off the address (lib/stale.ts).
watchCode()
cleanAddress()
const el = document.getElementById('boot')
const boot: Boot = el ? JSON.parse(el.textContent || '{}') : { signedIn: false, apps: [], unread: 0, confirmed: false }
// Home's first screen, which the server read after the page's head went
// out (internal/web, Page.Late), belongs to the same first screen's data.
const late = document.getElementById('boot-late')
if (late) boot.home = JSON.parse(late.textContent || 'null') ?? undefined
setCsrf(boot.csrf)
setCurrentBoot(boot)
setTheming(boot.theming)
// Nobody signed in, and not a public link (files' or end to end) or a
// signer's page: the sign-in pages' code is asked for now, beside the
// app's own.
if (!boot.signedIn && !boot.public && !boot.elink && !location.pathname.startsWith('/sign/')) void startSignedOut()
installViewport()
markInApp()
// A native app's page kept for Office opens: its head starts and opens
// (lib/inApp.ts). Office's prime is loaded only when asked for.
installAppBridge({
  navigate: (to) => navigate(to),
  prepare: (names) => {
    const office = currentBoot()?.office
    if (office?.prime) whenIdle(() => void import('./screens/office/prime').then((m) => m.prime(office, names)))
  },
})
// Signed in at / the page opens on Home, and the server linked the
// person's layout's chunk in the page (internal/web, Page.Preload): wait
// for it, so Home's first drawing is whole, with the data that came with
// the page. Anything else draws at once.
const layout = boot.signedIn && location.pathname === '/' ? boot.theming?.homeLayout : undefined
// The Guard: whatever fails outside a screen is said, never a blank page.
const draw = () => createRoot(document.getElementById('root')!).render(<Guard><App initial={boot} /></Guard>)
// A copy for looking back says so over every page, signed in or not
// (shell/lookBack.ts), from its first drawing.
const first = [layout && loadLayout(layout), boot.lookBack && import('./shell/lookBack').then((m) => m.banner(boot.lookBack!))].filter(Boolean)
if (first.length) void Promise.allSettled(first).then(draw)
else draw()
