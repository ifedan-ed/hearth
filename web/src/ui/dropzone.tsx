// The overlay shown over an area while files are dragged over it, for
// every screen that takes them (Files, Home, a space's library, Mail's
// composer, Talk, the PDF pages). It names where the drop goes ("Upload
// to Documents › Taxes", "Attach"). Taking the drop itself is
// lib/filedrop.ts (useFileDrop), apart from this file and its stylesheet
// so that Home can take drops from its first drawing and fetch the
// overlay only when a drag starts (speed.spec: Home's requests).
import { Icon } from './icons'
import './dropzone.css'

/** The overlay over an area while files are dragged over it (fixed: over
 * the whole window, for a page that takes drops anywhere, as Home). It is
 * a frame and a label, never a veil over the content. */
export function DropOverlay({ text, fixed }: { text: string; fixed?: boolean }) {
  return (
    <div className={`dropzone-overlay${fixed ? ' fixed' : ''}`} role="status">
      <span className="dropzone-label"><Icon name="upload" size={20} />{text}</span>
    </div>
  )
}
