// The chat's shortcuts dialog (press ?): the list of what useChatKeys
// (keys.ts) handles, loaded with the dialog when it is first asked for
// rather than with the chat. Change both together.
import ShortcutsDialog, { type Shortcut } from '../../ui/keys'

const SHORTCUTS: Shortcut[] = [
  { keys: ['Enter'], label: 'Send' },
  { keys: ['Shift', 'Enter'], label: 'New line' },
  { keys: ['Esc'], label: 'Stop the answer' },
  { keys: ['↑'], label: 'Edit the last question (empty field)' },
  { keys: ['Shift', 'Esc'], label: 'Go to the message field' },
  { keys: ['Alt', 'N'], label: 'New chat' },
  { keys: ['Alt', 'R'], label: 'Answer again' },
  { keys: ['Alt', 'C'], label: 'Copy the last answer' },
  { keys: ['?'], label: 'Shortcuts' },
]

export default function ChatShortcuts({ onClose }: { onClose: () => void }) {
  return <ShortcutsDialog open onClose={onClose} list={SHORTCUTS} />
}
