// The web clipper in Settings, Notes: how to get it in three steps, its
// code for a bookmark made by hand, and on a touch screen, which has no
// bookmarks bar, the way that works there.
import { useEffect, useRef } from 'react'
import { Link } from '../../lib/router'
import { Button, toast } from '../../ui/ui'
import { bookmarklet } from './bookmarklet'

const mac = /Mac/.test(navigator.platform)

export default function Clipper({ name }: { name: string }) {
  const link = useRef<HTMLAnchorElement>(null)
  const code = bookmarklet(location.origin)
  // React refuses javascript: addresses in href, rightly for anything a
  // person typed; this one is Hearth's own code, set on the element.
  useEffect(() => { link.current?.setAttribute('href', code) }, [code])
  const copy = () => navigator.clipboard.writeText(code).then(() => toast('Copied'), () => toast('The browser did not allow copying'))
  return (
    <>
      <ol className="note-steps">
        <li>Show the bookmarks bar: <kbd>{mac ? 'Cmd' : 'Ctrl'}+Shift+B</kbd></li>
        <li>Drag this button to it: <a ref={link} className="btn note-bookmarklet" draggable onClick={(e) => { e.preventDefault(); toast('Drag it to the bookmarks bar') }}>{name}</a></li>
        <li>On a web page, click {name} in the bar</li>
      </ol>
      <p className="note-clip-hand">
        <Button icon="copy" onClick={() => void copy()}>Copy the code</Button>
        <span className="muted">Or make a bookmark yourself, with this code as its address</span>
      </p>
      <p className="muted">On a phone, use <Link href="/notes?save">Save a web page</Link> in Notes</p>
    </>
  )
}
