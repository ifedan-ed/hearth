// The open chat's turns made on the person's other devices and tabs: the
// live event copilot_chat comes as a turn starts and once it has ended
// (internal/copilot, EventChat), and the chat is read again unless this
// screen is writing a turn (its own turn's events come while it does);
// the same after the event stream was down (events may have been
// missed). A chat named again as its conversation moved on
// (copilot_title, internal/copilot retitle.go) shows its new title in
// the header at once, and the history lists again (store.onTitled). In
// the stream helpers' chunk (stream/helpers.ts), which an open chat
// waits for anyway: nothing of it is on the way to the first word.
import { on, onCatchUp } from '../../lib/events'
import { capi } from './capi'
import { FIRST, type ChatStore } from './store'
import { fromChat } from './thread'

/** watch follows store's open chat; it returns the end of the watch. */
export function watch(store: ChatStore): () => void {
  // idle: nothing is being written on this screen (nor a shared chat shown).
  const idle = () => !store.shared && !store.abort && !store.state.live
  // asked counts the reads: only the latest is shown, so a read begun
  // before a new title was stored never puts the old one back.
  let asked = 0
  const again = async () => {
    const n = ++asked
    const id = store.id
    const gen = store.opened
    if (!id || !idle()) return
    try {
      // As many turns as are shown, so older ones read in stay.
      const c = await capi.chat(id, { turns: Math.max(FIRST, store.state.thread.turns.length) })
      if (n === asked && gen === store.opened && idle()) store.set({ thread: fromChat(c) })
    } catch {
      // The next event, or the next open, reads it.
    }
  }
  const offs = [
    on('copilot_chat', (d: { chat: number }) => { if (d.chat === store.id) void again() }),
    on('copilot_title', (d: { chat: number; title: string }) => {
      store.renamed({ id: d.chat, title: d.title })
      if (d.chat === store.id) void again()
      store.onTitled()
    }),
    onCatchUp(() => void again()),
  ]
  return () => {
    offs.forEach((f) => f())
  }
}
