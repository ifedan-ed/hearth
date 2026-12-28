// Loading a thread for the thread panel (thread.tsx): its root, replies
// and their reactions, then marking it read. Apart from store.ts so that
// it loads with the panel's lazy chunk rather than with Talk's first
// screen; the state it fills is store.ts's.
import { useSyncExternalStore } from 'react'
import { api, ApiError, type Schemas } from '../../api/client'
import { applyDeletes, fold, hooks, kept, mergeThread, openPage, ready, refresh, roomState, setRoom, setThread, setThreadInfo, subscribe, threadStates, tkey, viewThread, type ThreadState } from './store'

const noThread: ThreadState = { messages: [], loading: true, more: false, maxSeq: 0, version: -1 }

hooks.threads = (id) => {
  for (const [k, t] of threadStates) {
    const [room, root] = k.split('/').map(Number)
    if (room !== id) continue
    const messages = kept(id, t.messages)
    const top = t.root && kept(id, [t.root])[0]
    // The thread's own message deleted: the open panel says so.
    if (messages !== t.messages || top !== t.root) setThread(id, root, { messages, root: top, error: t.root && !top ? 'This message was deleted' : t.error })
  }
}

// useThread is one thread's state.
export function useThread(id: number, root: number): ThreadState {
  return useSyncExternalStore(subscribe, () => threadStates.get(tkey(id, root)) ?? noThread)
}

// readThread marks a thread read: its unread off the root and the room.
export async function readThread(id: number, root: number) {
  setThreadInfo(id, root, (t) => ({ ...t, unread: 0 }))
  await api('PUT', `/talk/rooms/${id}/threads/${root}/read`).catch(() => {})
  void refresh()
}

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
      const b = await openPage(id, page)
      if (b.reactions.length) setRoom(id, { reacts: fold(id, b.reactions, roomState(id).reacts) })
      applyDeletes(id, b.deletes, b.edits)
      const top = kept(id, b.msgs).find((m) => m.seq === root)
      if (top) setThread(id, root, { root: { ...top, thread: { replies: page.replies, lastAt: top.thread?.lastAt ?? top.at, unread: 0 } } })
      mergeThread(id, root, b.replies.filter((m) => m.ref === root))
      after = b.max || after
      if (!page.more) {
        if (page.unread > 0) void readThread(id, root)
        break
      }
    }
    setThread(id, root, { loading: false, error: undefined })
  } catch (e) {
    setThread(id, root, { loading: false, error: e instanceof ApiError ? e.message : 'Something went wrong' })
  }
}
