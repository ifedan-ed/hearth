// Loading a thread for the thread panel (thread.tsx): its root, replies
// and their reactions, then marking it read. Apart from store.ts so that
// it loads with the panel's lazy chunk rather than with Talk's first
// screen; the state it fills is store.ts's.
import { api, type Schemas } from '../../api/client'
import { applyDeletes, applyEdits, fold, mergeThread, openPage, readThread, ready, roomState, setRoom, setThread, viewThread } from './store'

// openThread loads a thread (its root, replies and their reactions) and
// marks it read; viewing it, replies that come are read too.
export async function openThread(id: number, root: number) {
  viewThread(id, root)
  await ready()
  setThread(id, root, { loading: true })
  try {
    let after = 0
    for (let i = 0; i < 10; i++) {
      const page = await api<Schemas['TalkThreadPage']>('GET', `/talk/rooms/${id}/threads/${root}?after=${after}&limit=500`)
      const b = await openPage(page)
      if (b.reactions.length) setRoom(id, { reacts: fold(id, b.reactions, roomState(id).reacts) })
      applyDeletes(id, b.deletes)
      applyEdits(id, b.edits)
      const top = b.msgs.find((m) => m.seq === root)
      if (top) setThread(id, root, { root: { ...top, thread: { replies: page.replies, lastAt: top.thread?.lastAt ?? top.at, unread: 0 } } })
      mergeThread(id, root, b.replies)
      after = b.max || after
      if (!page.more) {
        if (page.unread > 0) void readThread(id, root)
        break
      }
    }
    setThread(id, root, { loading: false, error: undefined })
  } catch (e) {
    setThread(id, root, { loading: false, error: e instanceof Error ? e.message : String(e) })
  }
}
