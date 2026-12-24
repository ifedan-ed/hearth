// Words between a person on an interview day and its organiser, on the
// person's own page: what the organiser wrote stands over the page and over a
// call until it is put away, and a small form writes back.
import { useState, type FormEvent } from 'react'
import { api } from '../../api/client'
import { Button, ErrorText, Field, IconButton, useAction } from '../../ui/ui'
import type { MyPage } from './iapi'

const READ = 'hearth.interviewWords'

export function Words({ words, time }: { words: MyPage['words']; time: (t: string) => string }) {
  // The last one put away, kept for this tab: a reload does not bring it back.
  const [read, setRead] = useState(() => Number(sessionStorage.getItem(READ)) || 0)
  const fresh = words.filter((w) => w.id > read)
  if (!fresh.length) return null
  const away = () => {
    const last = fresh.at(-1)!.id
    sessionStorage.setItem(READ, String(last))
    setRead(last)
  }
  return (
    <div className="iv-words" role="log" aria-label="Messages from the organiser" data-surface="card">
      <div>{fresh.map((w) => <p key={w.id}><span className="muted">{time(w.at)}</span> {w.text}</p>)}</div>
      <IconButton icon="x" label="Dismiss" onClick={away} />
    </div>
  )
}

export function AskOrganiser({ base }: { base: string }) {
  const [open, setOpen] = useState(false)
  const [text, setText] = useState('')
  const [sent, setSent] = useState(false)
  const send = useAction(async () => {
    await api('POST', `${base}/messages`, { text: text.trim() })
    setText('')
    setOpen(false)
    setSent(true)
  })
  if (!open) return <Button icon="chat" onClick={() => { setSent(false); setOpen(true) }}>{sent ? 'Message sent' : 'Message the organiser'}</Button>
  return (
    <form className="iv-ask" onSubmit={(e: FormEvent) => { e.preventDefault(); void send.run() }}>
      <Field label="Message to the organiser" value={text} maxLength={500} autoFocus onChange={(e) => setText(e.target.value)} />
      <Button type="button" onClick={() => setOpen(false)}>Cancel</Button>
      <Button type="submit" kind="primary" busy={send.busy} disabled={!text.trim()}>Send</Button>
      <ErrorText error={send.error} />
    </form>
  )
}
