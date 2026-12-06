// Copying a secret: written to the clipboard, then the clipboard is
// emptied after the person's chosen time (Passwords settings), unless
// something else was copied from here meanwhile. A page cannot read the
// clipboard without asking, so it cannot tell whether the person copied
// something else in another program since; clearing it then is the safe
// side.
//
// A browser may refuse that emptying: Safari writes to the clipboard only
// in answer to a press on the page, and Chromium only while the page has
// the focus, which it seldom has once the person went to another window
// to paste. The refusal was swallowed and the secret stayed in the
// clipboard. A refused emptying now waits for the first moment the
// browser allows it: the page getting the focus back (Chromium) or the
// next press or key on it (Safari).
let timer: ReturnType<typeof setTimeout> | undefined
let waiting: (() => void) | undefined

export async function copySecret(value: string, clearAfterSeconds: number): Promise<void> {
  await navigator.clipboard.writeText(value)
  clearTimeout(timer)
  timer = undefined
  // The new copy is what will be emptied; an older refused emptying is
  // no longer wanted.
  waiting?.()
  if (clearAfterSeconds > 0) {
    timer = setTimeout(() => {
      timer = undefined
      empty()
    }, clearAfterSeconds * 1000)
  }
}

// clearNow empties the clipboard at once (on lock, if a copy is pending
// or its emptying was refused).
export function clearNow() {
  if (timer === undefined && waiting === undefined) return
  clearTimeout(timer)
  timer = undefined
  empty()
}

// empty writes nothing to the clipboard; refused, it tries again when the
// browser next allows a write.
function empty() {
  navigator.clipboard.writeText('').then(() => waiting?.(), retryLater)
}

// The events after which a write is allowed: the focus for Chromium, a
// press or a key (user activation) for Safari. Listened to in the capture
// phase, so the write is made inside the event, before a press on a Copy
// button copies something new.
const allowing = ['focus', 'pointerdown', 'keydown'] as const

function retryLater() {
  if (waiting) return
  const again = () => { navigator.clipboard.writeText('').then(() => waiting?.(), () => {}) }
  for (const e of allowing) window.addEventListener(e, again, true)
  waiting = () => {
    for (const e of allowing) window.removeEventListener(e, again, true)
    waiting = undefined
  }
}
