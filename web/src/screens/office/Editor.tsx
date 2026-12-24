// The editor's screen (/office/<file id>, ?view=1 to read): the document
// in the office engine, full screen inside Hearth's frame (the header
// stays), with a slim bar for the way back, the name, and Hearth's own
// sharing and versions panels, which the editor's Share and Version
// history entries open too. Opened from somewhere else (?from=, a document
// made in a Talk chat: lib/from.ts), Back returns there. Comments and chat
// are the editor's own, in the document: the details pane leaves Hearth's
// out for Office files (screens/files/Details.tsx, paneSections).
import { inApp } from '../../lib/inApp'
import { lazy, Suspense, useEffect, useState } from 'react'
import { chatOf, fromOf } from '../../lib/from'
import { navigate } from '../../lib/router'
import type { ScreenProps } from '../../shell/modules'
import { AppFrame } from '../../ui/layout'
import { NoAccess } from '../../shell/noaccess'
import { IconButton, ErrorText, Button, PhoneNote } from '../../ui/ui'
import { Details } from '../files/Details'
import { filesApi, type Item } from '../files/fapi'
import { parent, routeOf } from '../files/paths'
import { currentBoot } from '../../lib/boot'
import { isDark, isPhone, type OfficeSession } from './api'
import { preconnect, take } from './early'
import { OfficeFrame } from './Frame'
import { claim, forget, type Claimed } from './standby'
import '../files/files.css'
import './office.css'

const RepairDialog = lazy(() => import('./Repair').then((m) => ({ default: m.RepairDialog })))

const LinkedFile = lazy(() => import('../files/LinkedFile'))

export default function Editor({ path }: ScreenProps) {
  const id = Number(path.split('/')[2])
  // No Office for this person (an old link, or it was switched off): Files'
  // viewer shows what it can of the document, and closes into its folder.
  if (currentBoot()?.office?.enabled === false) {
    return <Suspense fallback={null}><LinkedFile key={id} target={id} close={() => navigate(`/files/id/${id}`, true)} /></Suspense>
  }
  return <Document id={id} />
}

function Document({ id }: { id: number }) {
  const [view, setView] = useState(() => new URLSearchParams(location.search).get('view') === '1')
  // Read once: Edit (editNow) takes the query off the address.
  const [from] = useState(() => fromOf(location.search))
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

  useEffect(() => {
    let live = true
    setSession(null)
    setStandby(null)
    setError(null)
    setFailed(false)
    // The engine's connection opens while Hearth answers the open.
    preconnect(currentBoot()?.office?.origin)
    take(id, view ? 'view' : 'edit', isPhone(), isDark()).then(
      (s) => {
        if (!live) return
        // An editor kept ready for something else (another type, reading,
        // still loading) is dropped: two editors would share the person's
        // memory and processor, and Files keeps a new one ready.
        const kept = claim(s)
        if (!kept) forget()
        setStandby(kept)
        setSession(s)
        setName(s.name)
      },
      (e) => { if (live) setError(e) },
    )
    return () => { live = false }
  }, [id, view])
  useEffect(() => {
    if (name) document.title = `${name} - Hearth Suite`
  }, [name])

  // back: a return (lib/router), so the folder comes back where it was left.
  const back = () => navigate(from ?? (session ? routeOf(parent(session.path)) : '/files'), false, true)
  const fromChat = chatOf(from) !== null
  const details = async (section: string) => {
    // No place in Files (a library's approved version): nothing to show.
    if (!session?.path) return
    try {
      setPanel({ item: await filesApi.stat(session.path.replace(/[^/]*$/, name)), section })
    } catch (e) {
      setError(e)
    }
  }
  // In a native app (lib/inApp.ts) the app's own top bar has the way back
  // and the file's name (from the page's title), so this bar's name and
  // its "Best on a computer" note would only repeat it on a second line.
  // There the bar shows only for a step the app's bar lacks: Edit on a
  // document opened to read, Repair a copy after a failed load. Versions
  // and Share stay reachable from the editor's own File menu (onVersions,
  // onShare below).
  const bar = !inApp || session?.mode === 'view' || failed
  const editNow = () => {
    history.replaceState(null, '', location.pathname)
    setView(false)
  }

  return (
    // The shared frame, so Files' details panel lands in its sidebar
    // column as a solid surface (drawn bare beside the editor, it stood on
    // the page's background).
    <AppFrame className="office">
      <div className="office-content">
        {bar && <div className="office-bar">
          {!inApp && <IconButton icon="back" label={fromChat ? 'Back to chat' : from ? 'Back' : 'Back to files'} onClick={back} />}
          {!inApp && <span className="office-name" title={name}>{name}</span>}
          {session?.mode === 'view' && <span className="office-badge">{session.secure ? 'Secure view' : 'Read only'}</span>}
          {!inApp && session?.mode === 'edit' && <PhoneNote />}
          <span className="office-spacer" />
          {/* Named on the button itself: office.css hides the words on a
              phone, and the icon alone has no name. */}
          {failed && <Button kind="primary" icon="repair" aria-label="Repair a copy" title="Repair a copy" onClick={() => setRepairing(true)}>Repair a copy</Button>}
          {session?.mode === 'view' && session.canEdit && <Button kind="primary" icon="pencil" aria-label="Edit" title="Edit" onClick={editNow}>Edit</Button>}
          {session?.path && <IconButton icon="restore" label="Versions" onClick={() => void details('versions')} />}
          {session?.path && <IconButton icon="share" label="Share" onClick={() => void details('sharing')} />}
        </div>}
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
