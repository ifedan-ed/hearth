// One voice at a time: the reader's read aloud and the audiobook player
// each say when they start to speak, and each gives way when the other
// does (read aloud pauses; the audiobook is put away, its place saved),
// so a book and a read-aloud voice never talk over one another.
// An event on the window, since the two do not know each other (the
// audiobook player loads only when an audiobook is opened).
const PLAYING = 'hearth:playing'

export type Voice = 'aloud' | 'audiobook'

// speaking says that who has started to speak.
export function speaking(who: Voice) {
  window.dispatchEvent(new CustomEvent(PLAYING, { detail: who }))
}

// whenAnotherSpeaks calls quiet when a voice other than who starts; it
// returns how to stop listening.
export function whenAnotherSpeaks(who: Voice, quiet: () => void): () => void {
  const heard = (e: Event) => { if ((e as CustomEvent).detail !== who) quiet() }
  window.addEventListener(PLAYING, heard)
  return () => window.removeEventListener(PLAYING, heard)
}
