// firstLink is the first https link of a message's words, as written: the
// one its preview is of (docs/talk-format.md). The apps' rule, their
// core/crates/talk preview.rs, first_link; '' when there is none.
export function firstLink(text: string): string {
  const w = text.split(/[\s<>"()]+/).find((x) => x.length > 8 && /^https:\/\//i.test(x))
  return w ? w.replace(/[.,;:!?']+$/, '') : ''
}

// The switch for cards, kept for this browser, as the apps' own is for the
// phone; on unless turned off.
const OFF = 'hearth.talk.noPreviews'
export function previewsOn(): boolean {
  try {
    return !localStorage.getItem(OFF)
  } catch {
    return true
  }
}
export function setPreviews(on: boolean) {
  try {
    if (on) localStorage.removeItem(OFF)
    else localStorage.setItem(OFF, '1')
  } catch {
    /* private mode: they stay on */
  }
}
