// Copying a secret: written to the clipboard, then the clipboard is
// emptied after the person's chosen time (Passwords settings), unless
// something else was copied from here meanwhile. A page cannot read the
// clipboard without asking, so it cannot tell whether the person copied
// something else in another program since; clearing it then is the safe
// side.
let timer: ReturnType<typeof setTimeout> | undefined

export async function copySecret(value: string, clearAfterSeconds: number): Promise<void> {
  await navigator.clipboard.writeText(value)
  clearTimeout(timer)
  if (clearAfterSeconds > 0) {
    timer = setTimeout(() => {
      navigator.clipboard.writeText('').catch(() => {})
    }, clearAfterSeconds * 1000)
  }
}

// clearNow empties the clipboard at once (on lock, if a copy is pending).
export function clearNow() {
  if (timer === undefined) return
  clearTimeout(timer)
  timer = undefined
  navigator.clipboard.writeText('').catch(() => {})
}
