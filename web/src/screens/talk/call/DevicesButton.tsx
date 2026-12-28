// What opens a call's devices from its bar (LiveView.tsx): on a computer
// an arrow, the narrow half of the microphone's and of the camera's
// button, with the menu of that kind over it; on a phone, without a kind,
// the Devices button with its window (both in Devices.tsx, fetched on the
// first press).
import { lazy, Suspense, useState } from 'react'
import { LineIcon as Icon } from '../../../ui/lineIcons'
import './devicesButton.css'

const Devices = lazy(() => import('./Devices'))

export default function DevicesButton({ kind }: { kind?: 'microphone' | 'camera' }) {
  // The button itself while what it opened is there.
  const [open, setOpen] = useState<HTMLElement | null>(null)
  const label = kind ? `Choose ${kind}` : 'Devices'
  return (
    <>
      <button type="button" className={kind ? 'call-ctl call-arrow' : 'call-ctl big'} aria-label={label} title={label}
        aria-haspopup={kind ? 'menu' : 'dialog'} aria-expanded={kind && !!open} onClick={(e) => setOpen(open ? null : e.currentTarget)}>
        <Icon name={kind ? 'chevronDown' : 'devices'} size={kind ? 20 : 24} />
      </button>
      {open && <Suspense><Devices first={kind} from={open} onClose={() => setOpen(null)} /></Suspense>}
    </>
  )
}
