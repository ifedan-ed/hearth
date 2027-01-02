// Home, the page at /: one of three layouts the person chose in
// Appearance (Boot.theming.homeLayout; the admins' default otherwise).
// This file is all of Home that the first page carries: it takes the
// data that came with the page (Boot.home, read by the server while the
// browser fetched the app: internal/web, Page.Late), the chosen layout's
// chunk (home/load.ts, which main.tsx has waited for when the page opens
// on Home) and the sections the modules registered, in the person's
// Customize order, and draws them in one go.
//
// The Overview layout is also Settings, "Account": the same HomeView,
// asked for by name (Account, below). It lives here, not in a chunk of
// its own: a lazy chunk importing this file made the bundler move parts
// of the first page (the icons, ui/ui, lib/events) into chunks of their
// own, 2.4 KB and three requests more on every page.
import { useCallback, useEffect, useMemo, useState } from 'react'
import { api, type Boot } from '../api/client'
import { useTheming } from '../lib/theming'
import { useRetryOnline } from '../lib/online'
import { useSeen } from '../lib/seen'
import { useUsable } from '../lib/usable'
import type { HomeData, HomeLayout, ScreenProps } from '../shell/modules'
import { RECENT_FILES_EVENT } from '../shell/recentFiles'
import { useRegistry } from '../shell/registry'
import { Icon } from '../ui/icons'
import { AppFrame } from '../ui/layout'
import { Button, ErrorText } from '../ui/ui'
import type { Custom } from './arrange'
import { loadedLayout, loadLayout, type LayoutChunk, type Placed } from './load'

// The data that came with the page is the page's first screen only: a
// second visit in the same tab reads again.
let bootUsed = false

const again = () => location.reload()

// offerRecent gives the launcher the recent files Home already has
// (shell/recentFiles.ts), so it does not ask for them again.
function offerRecent(d: HomeData) {
  if (d.recentFiles) window.dispatchEvent(new CustomEvent(RECENT_FILES_EVENT, { detail: Promise.resolve({ recentFiles: d.recentFiles }) }))
}

export function HomeView({ boot, layout, embedded = false }: { boot: Boot; layout: HomeLayout; embedded?: boolean }) {
  const registry = useRegistry()
  const [first] = useState(() => (!bootUsed && boot.home?.data.layout === layout ? boot.home : undefined))
  bootUsed = true
  // Come back to, Home is drawn as it was and reads again behind.
  const [data, setData] = useSeen<HomeData | null>(`home:${layout}`, first?.data ?? null)
  const [custom, setCustom] = useSeen<Custom | null>('home', first?.custom ?? null)
  const [chunk, setChunk] = useState<LayoutChunk | undefined>(() => loadedLayout(layout))
  const [error, setError] = useState<unknown>(null)
  const [customizing, setCustomizing] = useState(false)
  const reload = useCallback(() => {
    api<HomeData>('GET', `/home?layout=${layout}`).then((d) => { setData(d); offerRecent(d) }, setError)
  }, [layout])
  useEffect(() => {
    if (first) {
      setData(first.data)
      setCustom(first.custom)
      offerRecent(first.data)
      return
    }
    reload()
    api<Custom>('GET', '/me/home').then(setCustom, setError)
  }, [first, reload])
  useEffect(() => {
    if (chunk) return
    let live = true
    loadLayout(layout).then((m) => live && setChunk(m), (e) => live && setError(e))
    return () => { live = false }
  }, [chunk, layout])
  // Every section this layout may show, and the ones the person shows in
  // their order, each with its component from the layout's chunk.
  const all = useMemo(() => registry.homeSections(boot, layout), [registry, boot, layout])
  const steps = useMemo(() => registry.firstSteps(boot).map((s) => ({ ...s, glyph: <Icon name={s.icon} size={20} /> })), [registry, boot])
  const placed = useMemo<Placed[] | null>(() => (chunk && custom ? chunk.place(all, custom, layout, chunk) : null), [all, chunk, custom, layout])
  const Layout = chunk?.default
  const ready = !!data && !!placed && !!Layout
  useUsable(ready)
  // Not read at all: again when the network is back, or when asked.
  useRetryOnline(!ready && error, again)
  const body = ready
    ? <Layout boot={boot} data={data} sections={placed} steps={steps} reload={reload} customize={() => setCustomizing(true)} embedded={embedded} />
    : error ? <div className="home-wait"><ErrorText error={error} /><Button onClick={again}>Try again</Button></div> : <div className="home-wait" aria-busy="true" />
  return (
    <>
      {embedded ? body : <AppFrame className={`home home-${layout}`}>{body}</AppFrame>}
      {customizing && custom && chunk && (
        <chunk.Customize sections={all} custom={custom} onClose={() => setCustomizing(false)} onSaved={(c) => { setCustom(c); reload() }} />
      )}
    </>
  )
}

export function Home({ boot }: ScreenProps) {
  // The live theming, not Boot's: a change in Appearance shows at once.
  const layout = useTheming().homeLayout
  return <HomeView key={layout} boot={boot} layout={layout} />
}

// Account is Settings, "Account": the Overview layout in the settings
// frame, with the same sections and data (Home's own controls, Upload,
// Customize and the first steps, stay on Home: overview/Layout.tsx).
// What a person who opens Home on files or on the day still looks up
// now and then.
export function Account({ boot }: ScreenProps) {
  return <HomeView boot={boot} layout="overview" embedded />
}
