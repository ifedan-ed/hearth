// Notes' section of Settings: the web clipper and imports.
import { lazy, Suspense, useState } from 'react'
import { useUsable } from '../../lib/usable'
import { Button, Loading } from '../../ui/ui'
import './notes.css'

const Clipper = lazy(() => import('./Clipper'))
const ImportDialog = lazy(() => import('./Import').then((m) => ({ default: m.ImportDialog })))

export function NotesSettings() {
  const [importing, setImporting] = useState(false)
  useUsable()
  return (
    <div className="stack note-settings">
      <section className="stack">
        <h2>Web clipper</h2>
        <Suspense fallback={<Loading />}><Clipper name="Clip to Hearth" /></Suspense>
      </section>
      <section className="stack">
        <h2>Import</h2>
        <p><Button onClick={() => setImporting(true)}>Import notes</Button></p>
      </section>
      {importing && <Suspense fallback={null}><ImportDialog open onClose={() => setImporting(false)} /></Suspense>}
    </div>
  )
}
