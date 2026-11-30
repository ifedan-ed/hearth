// The ⋯ menu under an answer whose steps are hidden (Settings, Copilot,
// "Show steps": hidden): Show steps, ticked while they are shown, so the
// thoughts and tool steps stay reachable from the answer alone. Its own
// chunk, fetched when the button is first pressed. Drawn on the page's
// body: inside the thread it would stand under the composer, whose bar
// lies over the thread's foot.
import { createPortal } from 'react-dom'
import { RowMenu } from '../../ui/rowmenu'

type Props = { anchor: HTMLElement; open: boolean; onToggle: (to: boolean) => void; onClose: () => void }

/** AnswerMenu is the menu at the answer's ⋯ button. */
export default function AnswerMenu({ anchor, open, onToggle, onClose }: Props) {
  const r = anchor.getBoundingClientRect()
  return createPortal(<RowMenu at={{ x: r.left, y: r.bottom + 4 }} close={onClose}
    actions={[{ label: 'Show steps', icon: 'list', checked: open, run: () => onToggle(!open) }]} />, document.body)
}
