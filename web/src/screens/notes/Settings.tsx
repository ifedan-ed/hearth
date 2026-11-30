// Notes' section of Settings: the web clipper (a bookmark to drag to the
// bookmarks bar, or its code to paste into a new bookmark) and imports.
import { useEffect, useRef, useState } from 'react'
import { useUsable } from '../../lib/usable'
import { Button, Copy, toast } from '../../ui/ui'
import { bookmarklet } from './Clip'
import { ImportDialog } from './Import'
import './notes.css'

export function NotesSettings() {
  const link = useRef<HTMLAnchorElement>(null)
  const code = bookmarklet(location.origin)
  const [importing, setImporting] = useState(false)
  useUsable()
  // React refuses javascript: addresses in href, rightly for anything a
  // person typed; this one is Hearth's own code, set on the element.
  useEffect(() => { link.current?.setAttribute('href', code) }, [code])
  return (
    <div className="stack note-settings">
      <section className="stack">
        <h2>Web clipper</h2>
        <p>
          <a ref={link} className="btn note-bookmarklet" draggable onClick={(e) => { e.preventDefault(); toast('Drag it to your bookmarks bar') }}>Clip to Hearth</a>
        </p>
        <Copy value={code} label="Clipper code" />
      </section>
      <section className="stack">
        <h2>Import</h2>
        <p><Button onClick={() => setImporting(true)}>Import notes</Button></p>
      </section>
      <ImportDialog open={importing} onClose={() => setImporting(false)} />
    </div>
  )
}
