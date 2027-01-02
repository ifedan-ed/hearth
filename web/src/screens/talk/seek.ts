// Going to a message of the open chat (a pin, a reply's quote): what is
// older than the messages shown is read first, a page at a time. Its own
// chunk, fetched when one is selected.
import { older, roomState } from './store'

export async function seek(room: number, seq: number) {
  for (let paged = false; ; paged = true) {
    const el = document.querySelector(`.talk-messages [data-seq="${seq}"]`)
    if (el) return el.scrollIntoView({ block: 'center', behavior: paged ? 'auto' : 'smooth' })
    const was = roomState(room)
    if (!was.more || was.minSeq <= seq) return
    await older(room)
    // Drawn, or the page already on its way (older does nothing then).
    await new Promise((done) => setTimeout(done, 50))
    const now = roomState(room)
    if (now.minSeq === was.minSeq && !now.loading) return
  }
}
