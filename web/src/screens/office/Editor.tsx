// The editor's screen (/office/<file id>, ?view=1 to read): the document
// in the office engine, full screen inside Hearth's frame (the header
// stays), with a slim bar for the way back, the name, and Hearth's own
// sharing and versions panels, which the editor's Share and Version
// history entries open too. Opened from somewhere else (?from=, a document
// made in a Talk chat: lib/from.ts), Back returns there; from a chat, the
// bar has no Chat button, since the document's conversation is that chat
// and a file chat of its own would be a second one.
import { inApp } from '../../lib/inApp'
import { lazy, Suspense, useEffect, useState } from 'react'
import { chatOf, fromOf } from '../../lib/from'
import { navigate } from '../../lib/router'
import type { ScreenProps } from '../../shell/modules'
import { AppFrame } from '../../ui/layout'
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

export default function Editor({ path }: ScreenProps) {
  const id = Number(path.split('/')[2])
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
    if (name) document.title = `${name} - Hearth`
  }, [name])

  const back = () => navigate(from ?? (session ? routeOf(parent(session.path)) : '/files'))
  const fromChat = chatOf(from) !== null
  const details = async (section: string) => {
    if (!session) return
    try {
      setPanel({ item: await filesApi.stat(session.path.replace(/[^/]*$/, name)), section })
    } catch (e) {
      setError(e)
    }
  }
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
        <div className="office-bar">
          {/* In a native app the app's own bar has the way back (lib/inApp.ts). */}
          {!inApp && <IconButton icon="back" label={fromChat ? 'Back to chat' : from ? 'Back' : 'Back to files'} onClick={back} />}
          <span className="office-name" title={name}>{name}</span>
          {session?.mode === 'view' && <span className="office-badge">{session.secure ? 'Secure view' : 'Read only'}</span>}
          {session?.mode === 'edit' && <PhoneNote />}
          <span className="office-spacer" />
          {failed && <Button kind="primary" icon="repair" onClick={() => setRepairing(true)}>Repair a copy</Button>}
          {session?.mode === 'view' && session.canEdit && <Button kind="primary" icon="pencil" onClick={editNow}>Edit</Button>}
          {session && !fromChat && currentBoot()?.apps.some((a) => a.id === 'talk') && <IconButton icon="chat" label="Chat" onClick={() => void details('chat')} />}
          {session && <IconButton icon="restore" label="Versions" onClick={() => void details('versions')} />}
          {session && <IconButton icon="share" label="Share" onClick={() => void details('sharing')} />}
        </div>
        <ErrorText error={error} />
        {session && <OfficeFrame session={session} standby={standby} addins onClose={back} onShare={() => void details('sharing')}
          onVersions={() => void details('versions')} onRename={(n) => setName(n + name.slice(name.lastIndexOf('.')))}
          onLoadFailed={() => setFailed(true)} />}
        {repairing && <Suspense fallback={null}><RepairDialog fileId={id} onClose={() => setRepairing(false)} /></Suspense>}
        {panel && <Details key={panel.item.id + panel.section} item={panel.item} section={panel.section} onClose={() => setPanel(null)} onChanged={() => {}} />}
      </div>
    </AppFrame>
  )
}
