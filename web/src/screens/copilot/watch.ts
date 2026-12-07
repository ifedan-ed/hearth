// The open chat's turns made on the person's other devices and tabs: the
// live event copilot_chat comes as a turn starts and once it has ended
// (internal/copilot, EventChat), and the chat is read again unless this
// screen is writing that turn itself; the same after the event stream was
// down (events may have been missed). It also reads the chat again after
// a question of this screen went after answers asked elsewhere (store.ts,
// finish). In the stream helpers' chunk (stream/helpers.ts), which an
// open chat waits for anyway: nothing of it is on the way to the first
// word.
import { on, onCatchUp } from '../../lib/events'
import { capi } from './capi'
import { FIRST, type ChatStore } from './store'

/** watch follows store's open chat; it returns the end of the watch. */
export function watch(store: ChatStore): () => void {
  const again = async () => {
    const id = store.id
    const gen = store.gen
    if (!id || !store.idle) return
    try {
      // As many turns as are shown, so older ones read in stay.
      store.take(gen, await capi.chat(id, { turns: Math.max(FIRST, store.state.thread.turns.length) }))
    } catch {
      // The next event, or the next open, reads it.
    }
  }
  store.reread = again
  const offs = [
    on('copilot_chat', (d: { chat: number; run: number }) => { if (d.chat === store.id && !store.mine.has(d.run)) void again() }),
    onCatchUp(() => void again()),
  ]
  return () => {
    store.reread = undefined
    offs.forEach((f) => f())
  }
}
