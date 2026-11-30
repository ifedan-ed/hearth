// The keyboard shortcuts dialog every screen with shortcuts shows (press
// ?): one list per screen, kept beside the code that handles the keys so
// the two cannot drift apart (screens/mail/shortcuts.ts,
// screens/copilot/keys.ts). Shared, so every screen's list looks and
// reads the same.
import { Dialog } from './ui'
import './keys.css'

/** Shortcut is one row: the keys pressed together, and what they do. */
export type Shortcut = { keys: string[]; label: string }

export default function ShortcutsDialog({ open, onClose, list }: { open: boolean; onClose: () => void; list: Shortcut[] }) {
  return (
    <Dialog open={open} wide title="Keyboard shortcuts" onClose={onClose}>
      <dl className="keys-list">
        {list.map((s) => (
          <div key={s.label}><dt>{s.keys.map((k) => <kbd key={k}>{k}</kbd>)}</dt><dd>{s.label}</dd></div>
        ))}
      </dl>
    </Dialog>
  )
}
