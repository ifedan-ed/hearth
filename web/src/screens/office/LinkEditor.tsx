// LinkEditor opens a public link's document in Office for its visitor:
// read only, or editable when the link allows changes. A visitor who may
// edit is asked once for the name co-editors see (kept in this browser
// with a per-browser id, so two guests are told apart).
import { useEffect, useState, type FormEvent } from 'react'
import { Button, ErrorText, Field, IconButton, PhoneNote } from '../../ui/ui'
import { isDark, isPhone, officeApi, type OfficeSession } from './api'
import { OfficeFrame } from './Frame'
import './office.css'

const VISITOR = 'hearth-office-visitor'
const NAME = 'hearth-office-name'

function kept(key: string): string {
  try {
    return localStorage.getItem(key) ?? ''
  } catch {
    return ''
  }
}
function keep(key: string, v: string) {
  try {
    localStorage.setItem(key, v)
  } catch {
    /* not kept: asked again next time */
  }
}

// visitorID is this browser's id for link editing.
function visitorID(): string {
  let id = kept(VISITOR)
  if (!/^[a-f0-9]{24}$/.test(id)) {
    const b = crypto.getRandomValues(new Uint8Array(12))
    id = Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('')
    keep(VISITOR, id)
  }
  return id
}

export default function LinkEditor({ token, path, name, editable, onClose }: { token: string; path: string; name: string; editable: boolean; onClose: () => void }) {
  const close = async () => {
    if (!window.hearthOfficeClose || await window.hearthOfficeClose()) onClose()
  }
  const [who, setWho] = useState(() => (editable ? kept(NAME) : 'Guest'))
  const [typed, setTyped] = useState('')
  const [session, setSession] = useState<OfficeSession | null>(null)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    if (!who) return
    let live = true
    officeApi.openLink(token, path, editable ? 'edit' : 'view', visitorID(), who, isPhone(), isDark()).then(
      (s) => { if (live) setSession(s) },
      (e) => { if (live) setError(e) },
    )
    return () => { live = false }
  }, [token, path, editable, who])
  const named = (e: FormEvent) => {
    e.preventDefault()
    const n = typed.trim()
    if (!n) return
    keep(NAME, n)
    setWho(n)
  }
  return (
    <div className="pub-office" role="dialog" aria-label={name}>
      <div className="office-bar">
        <IconButton icon="x" label="Close" onClick={close} />
        <span className="office-name">{name}</span>
        {session?.mode === 'view' && <span className="office-badge">{session.secure ? 'Secure view' : 'Read only'}</span>}
        {session?.mode === 'edit' && <PhoneNote />}
      </div>
      {!who && (
        <form className="office-name-form" onSubmit={named}>
          <Field label="Your name" autoFocus required maxLength={64} value={typed} onChange={(e) => setTyped(e.target.value)} />
          <Button kind="primary" type="submit" className="wide" disabled={!typed.trim()}>Open</Button>
        </form>
      )}
      <ErrorText error={error} />
      {session && <OfficeFrame session={session} onClose={close} />}
    </div>
  )
}
