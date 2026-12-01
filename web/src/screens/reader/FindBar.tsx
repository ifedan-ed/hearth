// The find bar: once a place found in a book or PDF is opened (Find.tsx),
// its count and the way to the previous and next place stay over the page
// after the side panel closes (on a phone it closes at once), as a
// browser's find does. Close ends the search and takes its marks away.
import { IconButton } from '../../ui/ui'

type Props = { at: number; of: number; more: boolean; onStep: (d: 1 | -1) => void; onClose: () => void }

export function FindBar({ at, of, more, onStep, onClose }: Props) {
  return (
    <div className="reader-findbar" role="group" aria-label="Found" data-surface="toolbar">
      <span className="reader-findbar-count" aria-live="polite">{at + 1} of {of}{more ? '+' : ''}</span>
      <IconButton icon="chevronUp" label="Previous" disabled={at === 0} onClick={() => onStep(-1)} />
      <IconButton icon="chevronDown" label="Next" disabled={at === of - 1} onClick={() => onStep(1)} />
      <IconButton icon="x" label="Close find" onClick={onClose} />
    </div>
  )
}
