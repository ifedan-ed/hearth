// The PDF reader's zoom control: zoom out, the factor shown (pressed, the
// zoom menu: Fit width, Fit page and the usual factors) and zoom in. On a
// computer or tablet it sits in the reader's bar; on a phone, where two
// fingers zoom, in Text and display. The keys are the Reader's (Ctrl or
// Cmd with + - 0), the gestures the view's (zoom.ts).
import { useState } from 'react'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { IconButton } from '../../ui/ui'
import { MAX_ZOOM, MIN_ZOOM, stepZoom, ZOOMS, type Zoom } from './layout'

type Props = {
  // zoom is the zoom chosen, shown the factor it comes to now.
  zoom: Zoom
  shown: number
  onZoom: (z: Zoom) => void
}

export function ZoomControl({ zoom, shown, onZoom }: Props) {
  // The menu, open at a point under the factor.
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const actions: MenuAction[] = [
    { label: 'Fit width', icon: 'fitWidth', checked: zoom === 'width', run: () => onZoom('width') },
    { label: 'Fit page', icon: 'fitPage', checked: zoom === 'page', run: () => onZoom('page') },
    'sep',
    ...ZOOMS.map((z): MenuAction => ({ label: `${Math.round(z * 100)}%`, checked: zoom === z, run: () => onZoom(z) })),
  ]
  return (
    <div className="reader-stepper reader-zoom" role="group" aria-label="Zoom">
      <IconButton icon="zoomOut" label="Zoom out" disabled={shown <= MIN_ZOOM} onClick={() => onZoom(stepZoom(shown, -1))} />
      <button className="reader-zoom-value" aria-label={`Zoom ${Math.round(shown * 100)}%`} aria-haspopup="menu" aria-expanded={!!menu}
        onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setMenu(menu ? null : { x: r.left, y: r.bottom + 4 }) }}>
        <span aria-live="polite">{Math.round(shown * 100)}%</span>
      </button>
      <IconButton icon="zoomIn" label="Zoom in" disabled={shown >= MAX_ZOOM} onClick={() => onZoom(stepZoom(shown, 1))} />
      {menu && <RowMenu at={menu} close={() => setMenu(null)} actions={actions} />}
    </div>
  )
}
