// The viewer's frame over the page for something opened on the device (a
// file of an end-to-end folder, SealedViewer.tsx; one sent in a chat,
// talk/media/open.tsx): the bar with the way out, the name and the
// actions, the stage, and Previous and Next beside it. Escape, the arrows
// and a phone's back gesture work it. Its look is files.css's.
import { useEffect, useRef, type ReactNode } from 'react'
import { useBackCloses } from '../../lib/viewport'
import { Icon } from '../../ui/icons'
import { IconButton } from '../../ui/ui'
import { focusViewerClose } from './viewerFocus'
import './textEditor.css'

// ground: nothing to look at but words and a button, which stand on the
// app's own ground, not on a picture's black (as in Viewer.tsx).
export function ViewerFrame({ name, actions, prev, next, ground, onClose, children }: {
  name: string; actions: ReactNode; prev?: () => void; next?: () => void; ground?: boolean; onClose: () => void; children: ReactNode
}) {
  const box = useRef<HTMLDivElement>(null)
  useBackCloses(true, onClose)
  useEffect(() => {
    const k = (e: KeyboardEvent) => {
      // A dialog opened over the viewer has the keys; one it stands in has not.
      const top = [...document.querySelectorAll('dialog[open]')].pop()
      if (top && !top.contains(box.current)) return
      if (e.key === 'Escape') onClose()
      else if (e.key === 'ArrowLeft') prev?.()
      else if (e.key === 'ArrowRight') next?.()
    }
    addEventListener('keydown', k)
    return () => removeEventListener('keydown', k)
  }, [prev, next, onClose])
  return (
    <div ref={box} className={`viewer${ground ? ' writing' : ''}`} role="dialog" aria-modal="true" aria-label={name} onKeyDown={(e) => {
      // From inside a player's frame, whose keys the window never hears.
      if (e.key === 'Escape' && (e.target as Element).ownerDocument !== document) onClose()
    }}>
      <div className="viewer-bar">
        <IconButton icon="x" label="Close" ref={focusViewerClose} onClick={onClose} />
        <span className="vname">{name}</span>
        {actions}
      </div>
      <div className="viewer-stage">
        {children}
        {prev && <button className="viewer-nav prev" aria-label="Previous" onClick={prev}><Icon name="chevron" /></button>}
        {next && <button className="viewer-nav next" aria-label="Next" onClick={next}><Icon name="chevron" /></button>}
      </div>
    </div>
  )
}
