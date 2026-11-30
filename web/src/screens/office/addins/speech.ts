// Speech input's requests (hearth-speech): Dictate, run on this page.
// The microphone is Hearth's own page's (its frame policy allows it),
// the pieces of speech go to Hearth's /dictate/transcribe with the
// person's settings, exactly as every other microphone in Hearth; the
// add-in only types what comes back. 'listen' streams the grey words
// (interim) and each piece's final words (final) and ends after 'stop'
// once the last piece's words are in (or when the microphone fails; a
// cancel, the editor closing, stops at once); 'join' is how final words
// meet the text before the cursor (a space, a capital), as everywhere.
import { Dictation } from '../../../ui/dictate/engine'
import { joinText } from '../../../ui/dictate/join'
import { str, unknownOp, type Handler } from './handler'

/** current is the dictation running (one per page: one microphone). */
let current: Dictation | null = null

export const handle: Handler = async (op, args, io) => {
  switch (op) {
    case 'listen':
      return new Promise<null>((resolve, reject) => {
        let failed = ''
        const d = new Dictation({
          interim: (text) => io.part({ interim: text }),
          final: (text, delayMs) => io.part({ final: text, delayMs: Math.round(delayMs) }),
          error: (message) => { failed = message },
          ended: () => {
            if (current === d) current = null
            if (failed) reject(new Error(failed))
            else resolve(null)
          },
        })
        current?.stop()
        current = d
        io.signal.addEventListener('abort', () => d.stop(), { once: true })
        d.start().then(() => io.part({ listening: true }), (e: unknown) => reject(e instanceof Error ? e : new Error(String(e))))
      })
    case 'stop':
      current?.stop()
      return null
    case 'join':
      return joinText(str(args.before), str(args.text))
  }
  return unknownOp(op)
}
