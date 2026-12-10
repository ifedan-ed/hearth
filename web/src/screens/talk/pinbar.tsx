// A chat's pinned bar (pins.ts), its own chunk: loaded as a chat opens,
// it reads the chat's pins when it has any (showPins), keeps them live, tells the chat which
// messages are pinned (for their Pin or Unpin) and shows the bar under
// the chat's header: the pin shown ("Pinned", or "Pinned 2 of 3") and its
// words without their marks; a click goes to the message when it is loaded, and the bar
// on to the next pin.
import { useEffect, useState } from 'react'
import { Icon } from '../../ui/icons'
import { showPins, usePins } from './pins'
import plainText from './md/plain'

export default function PinBar({ room, pinned, onPinned }: { room: number; pinned: boolean; onPinned: (seqs: Set<number>) => void }) {
  const pins = usePins(room)
  const [at, setAt] = useState(0)
  useEffect(() => showPins(room, pinned), [room, pinned])
  useEffect(() => onPinned(new Set(pins.map((p) => p.seq))), [pins, onPinned])
  if (!pins.length) return null
  const shown = at % pins.length
  const p = pins[shown]
  const go = () => {
    document.querySelector(`.talk-messages [data-seq="${p.seq}"]`)?.scrollIntoView({ block: 'center', behavior: 'smooth' })
    setAt(shown + 1)
  }
  return (
    <button type="button" className="talk-pinned-bar" onClick={go} data-ring-above>
      <Icon name="pinned" size={16} />
      <span className="talk-pinned-text">
        <span className="talk-pinned-label">{pins.length > 1 ? `Pinned ${shown + 1} of ${pins.length}` : 'Pinned'}</span>
        <span className="talk-pinned-line">{p.msg.ok ? plainText(p.msg.text) || (p.msg.rich ? 'Attachment' : 'Message') : 'This message could not be opened'}</span>
      </span>
    </button>
  )
}
