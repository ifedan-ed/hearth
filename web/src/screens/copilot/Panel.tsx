// The Copilot beside any app: a panel opened from the header's button,
// docked on the right on a wide screen and over the app on a phone. It
// tells the Copilot what the person has open ("Files, folder /Projects"),
// so "this folder" means something, and keeps its chat while the person
// moves between apps (and, per tab, across a reload). The same pieces as
// the full screen (Conversation, History); only this frame is its own.
// Opening something from it where it covers the app minimises it
// (reveal.ts), so the file is seen and the chat waits behind the button.
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { navigate } from '../../lib/router'
import type { PanelProps } from '../../shell/modules'
import { useRegistry } from '../../shell/registry'
import { IconButton } from '../../ui/ui'
import type { ChatInfo } from './capi'
import { Conversation, Welcome } from './Conversation'
import { History } from './History'
import { covers, opensInApp, setRevealer } from './reveal'
import { useChatStore, useStore } from './store'
import './copilot.css'

const key = 'hearth.copilot.panel'

function remembered(): number | null {
  try {
    const v = Number(sessionStorage.getItem(key))
    return v > 0 ? v : null
  } catch {
    return null
  }
}

function remember(id: number | null) {
  try {
    if (id) sessionStorage.setItem(key, String(id))
    else sessionStorage.removeItem(key)
  } catch {
    // Storage blocked: the panel starts a new chat next time.
  }
}

export default function Panel({ boot, path, onClose, minimise }: PanelProps) {
  const store = useChatStore()
  const root = useRef<HTMLDivElement>(null)
  // Step aside for what was opened, when covering the app.
  const reveal = useRef(() => {})
  reveal.current = () => { if (covers(root.current)) minimise() }
  useEffect(() => {
    setRevealer(() => reveal.current())
    return () => setRevealer(null)
  }, [])
  const registry = useRegistry()
  const [history, setHistory] = useState(false)
  // Back from the chats, one types on (touch keeps its keyboard away).
  const field = useRef<HTMLTextAreaElement>(null)
  const was = useRef(false)
  useEffect(() => {
    if (was.current && !history) field.current?.focus()
    was.current = history
  }, [history])
  const [version, setVersion] = useState(0)
  // Before the first paint, so a remembered chat never flashes the welcome.
  useLayoutEffect(() => { void store.open(remembered()) }, [store])
  useEffect(() => {
    store.onChat = (c: ChatInfo) => {
      remember(c.id)
      setVersion((v) => v + 1)
    }
    // A chat named again later: the history lists again.
    store.onTitled = () => setVersion((v) => v + 1)
  }, [store])
  const info = useStore(store, (s) => s.thread.info)
  const where = useRef(path)
  where.current = path
  const page = useCallback(() => ({ page: registry.describe(where.current, boot), open: registry.opened(where.current, boot) }), [registry, boot])
  const show = (id: number | null) => {
    remember(id)
    setHistory(false)
    void store.open(id)
  }
  return (
    // A link followed from the chat (bubbling, after the link has
    // navigated): an Open, a citation, a source, a link in an answer.
    <div className="cp-panel" ref={root} onClick={(e) => { if (opensInApp(e)) reveal.current() }}>
      <div className="cp-panel-head">
        <IconButton icon="history" label={history ? 'Back to the chat' : 'Chats'} aria-pressed={history} onClick={() => setHistory(!history)} />
        <h2>{history ? 'Chats' : info?.title ?? 'Copilot'}</h2>
        <IconButton icon="plus" label="New chat" onClick={() => show(null)} />
        <IconButton icon="maximize" label="Open full screen" onClick={() => navigate(info?.id ? `/copilot/c/${info.id}` : '/copilot')} />
        <IconButton icon="x" label="Close Copilot" onClick={onClose} />
      </div>
      {history && (
        <History active={info?.id ?? null} version={version} onPick={(c) => show(c.id)}
          onChanged={(c) => store.renamed(c)} onGone={(id) => { if (id === info?.id) show(null) }} />
      )}
      {/* Under the chats it stays as it is: the words typed, the files and a question waiting. */}
      <div className="cp-panel-chat" hidden={history}>
        <Conversation store={store} page={page} autoFocus field={field} empty={<Welcome onPick={(t) => void store.send({ text: t, ...page() })} />} />
      </div>
    </div>
  )
}
