// The editor's screen (/office/<file id>, ?view=1 to read): the document
// in the office engine, full screen inside Hearth's frame (the header
// stays), with a slim bar for the way back, the name, and Hearth's own
// sharing and versions panels, which the editor's Share and Version
// history entries open too. Back returns to where the document was opened
// from (a folder, a Talk chat). Comments and chat
// are the editor's own, in the document: the details pane leaves Hearth's
// out for Office files (screens/files/Details.tsx, paneSections).
import { inApp } from '../../lib/inApp'
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { on } from '../../lib/events'
import { goBack, readdress, useSearch } from '../../lib/router'
import { useBackLabel } from '../../shell/back'
import type { ScreenProps } from '../../shell/modules'
import { AppFrame } from '../../ui/layout'
import { NoAccess } from '../../shell/noaccess'
import { IconButton, ErrorText, Button } from '../../ui/ui'
import { Details } from '../files/Details'
import { filesApi, type Item } from '../files/fapi'
import { parent, routeOf } from '../files/paths'
import { SendFile } from '../files/SendFile'
import { currentBoot } from '../../lib/boot'
import { useTitle } from '../../lib/title'
import { isDark, isPhone, officeApi, type OfficeSession } from './api'
import { preconnect, take } from './early'
import { lastWords, VIEW_ONLY, type Ended } from './ended'
import { OfficeFrame } from './Frame'
import { placeIn, type Place } from './place'
import { claim, forget, type Claimed } from './standby'
import '../files/files.css'
import './office.css'

const RepairDialog = lazy(() => import('./Repair').then((m) => ({ default: m.RepairDialog })))

const LinkedFile = lazy(() => import('../files/LinkedFile'))

export default function Editor({ path }: ScreenProps) {
  const id = Number(path.split('/')[2])
  // The place the address names, while the address is this document's.
  const search = useSearch()
  const at = useRef<Place>(undefined)
  if (location.pathname === path) at.current = placeIn(search)
  const place = at.current
  // No Office for this person (an old link, or it was switched off): Files'
  // viewer shows what it can of the document, and closes to where it was
  // opened from, else into its folder.
  if (currentBoot()?.office?.enabled === false) {
    return <Suspense fallback={null}><LinkedFile key={id} target={id} close={() => goBack(`/files/id/${id}`)} /></Suspense>
  }
  // A screen of its own for each document: the apps' kept page goes from one
  // to the next (lib/inApp.ts), and the last one's name is not the next one's.
  // A mention's link opens it again at the comment, also over the document.
  return <Document key={id + (place ? place.type + place.data : '')} id={id} place={place} />
}

function Document({ id, place }: { id: number; place?: Place }) {
  // One for the screen's life (its key).
  const [at] = useState(place)
  const [view, setView] = useState(() => new URLSearchParams(location.search).get('view') === '1')
  const [session, setSession] = useState<OfficeSession | null>(null)
  // The editor kept ready while the person was in Files, when it was kept
  // ready for this document (standby.ts); taken as the session arrives.
  const [standby, setStandby] = useState<Claimed | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [name, setName] = useState('')
  const [panel, setPanel] = useState<{ item: Item; section: string } | null>(null)
  // The engine could not open the file; repairing a copy is offered.
  const [failed, setFailed] = useState(false)
  const [repairing, setRepairing] = useState(false)
  // Access taken away while the document was open (ended.ts).
  const [ended, setEnded] = useState<'gone' | 'view' | null>(null)

  const mode = session?.mode
  useEffect(() => on('files.ended', async (e: Ended) => {
    if (e.file !== id || (e.view && mode !== 'edit')) return
    await lastWords()
    setEnded(e.view ? 'view' : 'gone')
    if (e.view) setView(true)
    else setSession(null)
  }), [id, mode])

  useEffect(() => {
    let live = true
    setSession(null)
    setStandby(null)
    setError(null)
    setFailed(false)
    // The engine's connection opens while Hearth answers the open.
    preconnect(currentBoot()?.office?.origin)
    const mode = view ? 'view' : 'edit'
    const opening = at ? officeApi.open(id, mode, isPhone(), isDark(), false, at) : take(id, mode, isPhone(), isDark())
    opening.then(
      (s) => {
        if (!live) return
        // An editor kept ready for something else (another type, reading,
        // still loading, or at a place in the document) is dropped: two editors would share the person's
        // memory and processor, and Files keeps a new one ready.
        const kept = at ? null : claim(s)
        if (!kept) forget()
        setStandby(kept)
        setSession(s)
        setName(s.name)
      },
      (e) => { if (live) setError(e) },
    )
    return () => { live = false }
  }, [id, view, at])
  useTitle(name)

  const folder = session ? routeOf(parent(session.path)) : '/files'
  const back = () => goBack(folder)
  const backWords = useBackLabel(folder)
  const details = async (section: string) => {
    // No place in Files (a library's approved version): nothing to show.
    if (!session?.path) return
    try {
      setPanel({ item: await filesApi.stat(session.path.replace(/[^/]*$/, () => name)), section })
    } catch (e) {
      setError(e)
    }
  }
  // In a native app (lib/inApp.ts) the app's own top bar has the way back
  // and the file's name (from the page's title), so this bar's name
  // would only repeat it on a second line.
  // There the bar shows only for a step the app's bar lacks: Edit on a
  // document opened to read, Repair a copy after a failed load. Versions
  // and Share stay reachable from the editor's own File menu (onVersions,
  // onShare below).
  const bar = !inApp || session?.mode === 'view' || failed
  const editNow = () => {
    readdress(location.pathname)
    setView(false)
  }

  return (
    // The shared frame, so Files' details panel lands in its sidebar
    // column as a solid surface (drawn bare beside the editor, it stood on
    // the page's background).
    <AppFrame className="office">
      <div className="office-content">
        {bar && <div className="office-bar">
          {!inApp && <IconButton icon="back" label={backWords} onClick={back} />}
          {!inApp && <span className="office-name" title={name}>{name}</span>}
          {session?.mode === 'view' && <span className="office-badge">{session.secure ? 'Secure view' : 'Read only'}</span>}
          <span className="office-spacer" />
          {/* Named on the button itself: office.css hides the words on a
              phone, and the icon alone has no name. */}
          {failed && <Button kind="primary" icon="repair" aria-label="Repair a copy" title="Repair a copy" onClick={() => setRepairing(true)}>Repair a copy</Button>}
          {session?.mode === 'view' && session.canEdit && <Button kind="primary" icon="pencil" aria-label="Edit" title="Edit" onClick={editNow}>Edit</Button>}
          {session?.path && <IconButton icon="restore" label="Versions" onClick={() => void details('versions')} />}
          {session?.path && currentBoot()?.user?.kind !== 'guest' && <IconButton icon="share" label="Share" onClick={() => void details('sharing')} />}
          {session?.path && <SendFile id={id} chat={session.canShare} mail={!session.secure} quiet
            saved={async () => { if (session.mode === 'edit') await (await import('./saveOpen')).saveOpen(id) }} />}
        </div>}
        {ended === 'view' && session && <p className="office-ended" role="status">{VIEW_ONLY}</p>}
        {ended === 'gone' && <NoAccess what="document" />}
        {error && !session ? <NoAccess what="file" error={error} /> : <ErrorText error={error} />}
        {session && <OfficeFrame session={session} standby={standby} addins onClose={back} onShare={() => void details('sharing')}
          onVersions={() => void details('versions')} onRename={(n) => setName(n + name.slice(name.lastIndexOf('.')))}
          onLoadFailed={() => setFailed(true)} />}
        {repairing && <Suspense fallback={null}><RepairDialog fileId={id} onClose={() => setRepairing(false)} /></Suspense>}
        {panel && <Details key={panel.item.id + panel.section} item={panel.item} section={panel.section} onClose={() => setPanel(null)} onChanged={() => {}} />}
      </div>
    </AppFrame>
  )
}
