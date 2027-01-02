// A meeting's chat beside the call (chat.ts): what was said in the call
// so far, newest at the bottom, and a line to write. Its own chunk, loaded
// the first time the chat is opened.
import { useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore, type FormEvent } from 'react'
import { IconButton } from '../../../ui/ui'
import { Icon } from '../../../ui/icons'
import { guestMark } from './names'
import * as chat from './chat'
import './chat.css'

const time = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit' })

export default function ChatPanel({ onClose }: { onClose: () => void }) {
  const c = useSyncExternalStore(chat.subscribe, chat.getChat)
  const [text, setText] = useState('')
  const [failed, setFailed] = useState(false)
  const list = useRef<HTMLOListElement>(null)
  const input = useRef<HTMLTextAreaElement>(null)
  useEffect(() => {
    chat.setOpen(true)
    input.current?.focus()
    return () => chat.setOpen(false)
  }, [])
  // The newest message in view as messages arrive.
  useLayoutEffect(() => {
    const el = list.current
    if (el) el.scrollTop = el.scrollHeight
  }, [c.msgs.length])
  const submit = async (e?: FormEvent) => {
    e?.preventDefault()
    if (!text.trim()) return
    setText('')
    const ok = await chat.send(text)
    setFailed(!ok)
    // Not sent: back in the field, before what was typed since.
    if (!ok) setText((now) => (now ? `${text}\n${now}` : text))
  }
  return (
    <aside className="call-chat" aria-label="Meeting chat">
      <header className="call-chat-head">
        <h2>Chat</h2>
        <IconButton icon="x" label="Close the chat" onClick={onClose} />
      </header>
      {c.msgs.length === 0 ? (
        <p className="call-chat-empty">No messages yet</p>
      ) : (
        <ol className="call-chat-list" ref={list} aria-live="polite">
          {c.msgs.map((m) => (
            <li key={m.id} className={m.mine ? 'mine' : undefined}>
              <span className="call-chat-meta"><span className="call-chat-name">{m.mine ? 'You' : m.name + guestMark(m.from)}</span> <time>{time.format(m.at)}</time></span>
              <span className="call-chat-text">{m.text}</span>
            </li>
          ))}
        </ol>
      )}
      <form className="call-chat-form" onSubmit={(e) => void submit(e)}>
        <textarea ref={input} rows={1} value={text} maxLength={chat.MAX_TEXT} aria-label="Message" placeholder="Message everyone"
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
              e.preventDefault()
              void submit()
            }
          }} />
        <button type="submit" className="call-chat-send" aria-label="Send" disabled={!text.trim()}><Icon name="send" size={20} /></button>
      </form>
      {failed && <p className="call-chat-failed" role="alert">Not sent. Check your connection and try again.</p>}
    </aside>
  )
}
