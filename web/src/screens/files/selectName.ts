// Stable input refs run when the dialog mounts its field. Focusing again
// during an edit must leave a hand-picked range (including the suffix) alone.
import { splitExt } from './paths'

function selectName(input: HTMLInputElement | null, file: boolean) {
  if (!input) return
  const path = input.value
  const start = path.lastIndexOf('/') + 1
  const name = path.slice(start)
  const stem = file && !name.startsWith('.') && !name.endsWith('.') ? splitExt(name)[0] : name
  input.focus()
  input.setSelectionRange(start, start + stem.length)
}

export function selectFileName(input: HTMLInputElement | null) {
  selectName(input, true)
}

export function selectFolderName(input: HTMLInputElement | null) {
  selectName(input, false)
}
