// Taking files and folders dragged in from the computer: one hook and one
// overlay for every screen that accepts them (Files, Home, a space's
// library, Mail's composer). The overlay names where the drop goes
// ("Upload to Documents › Taxes", "Attach").
//
// dragenter and dragleave fire for every child the pointer crosses, so
// counting them flickers or sticks; instead the area is "over" while
// dragover keeps coming (browsers send it every 50 ms or so while the
// pointer is held over the area, moving or not) and stops being so 300 ms
// after the last one, at the drop, or when the pointer leaves the window.
// Only drags that carry files count: a row dragged inside Hearth (a move)
// is the screen's own business.
import { useCallback, useEffect, useRef, useState, type DragEvent } from 'react'
import { Icon } from './icons'
import './dropzone.css'

const QUIET_MS = 300

/** Whether a drag carries files or folders from outside the page. */
export const carriesFiles = (e: DragEvent | globalThis.DragEvent) => !!e.dataTransfer && Array.from(e.dataTransfer.types).includes('Files')

/**
 * useFileDrop makes an area take dropped files. onDrop gets the drop's
 * DataTransfer, in the event's handler (read it there: it is emptied once
 * the handler returns), and the target named when the drop was on a
 * part that has its own (target(key)). over is the key being hovered:
 * "" for the area itself, null when nothing is.
 */
export function useFileDrop(onDrop: (dt: DataTransfer, key: string) => void, enabled = true) {
  const [over, setOver] = useState<string | null>(null)
  const quiet = useRef<ReturnType<typeof setTimeout>>(undefined)
  const done = useCallback(() => { clearTimeout(quiet.current); setOver(null) }, [])
  useEffect(() => {
    // Leaving the window, or a drop anywhere (Escape ends a drag with dragend).
    const end = () => done()
    const left = (e: globalThis.DragEvent) => { if (!e.relatedTarget) end() }
    addEventListener('dragend', end)
    addEventListener('drop', end)
    document.addEventListener('dragleave', left)
    return () => {
      removeEventListener('dragend', end)
      removeEventListener('drop', end)
      document.removeEventListener('dragleave', left)
      clearTimeout(quiet.current)
    }
  }, [done])
  const hover = (e: DragEvent, key: string) => {
    if (!enabled || !carriesFiles(e)) return false
    e.preventDefault()
    e.dataTransfer.dropEffect = 'copy'
    setOver(key)
    clearTimeout(quiet.current)
    quiet.current = setTimeout(() => setOver(null), QUIET_MS)
    return true
  }
  const handlers = (key: string, inner: boolean) => ({
    onDragEnter: (e: DragEvent) => { if (hover(e, key) && inner) e.stopPropagation() },
    onDragOver: (e: DragEvent) => { if (hover(e, key) && inner) e.stopPropagation() },
    onDrop: (e: DragEvent) => {
      // Taken already by something inside (an editor's own picture drop).
      if (e.defaultPrevented) { done(); return }
      if (!enabled || !carriesFiles(e)) return
      e.preventDefault()
      e.stopPropagation()
      done()
      onDrop(e.dataTransfer, key)
    },
  })
  return {
    over,
    /** The whole area's handlers. */
    area: handlers('', false),
    /** A part with its own destination (a folder row, a place in the navigation). */
    target: (key: string) => handlers(key, true),
  }
}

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
