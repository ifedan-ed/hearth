// Editing a question in place of its bubble (Thread.tsx, Question): its
// own chunk, loaded when Edit is pressed, so a chat's first use does not
// carry it.
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Button } from '../../ui/ui'
import { touchScreen } from './keys'
import './edit.css'

// EditQuestion is a question being changed: sent, it becomes a new
// version beside the old one (nothing is overwritten).
export default function EditQuestion({ text, onCancel, onSend }: { text: string; onCancel: () => void; onSend: (t: string) => Promise<string> }) {
  const [t, setT] = useState(text)
  const [busy, setBusy] = useState(false)
  const field = useRef<HTMLTextAreaElement>(null)
  useLayoutEffect(() => {
    const el = field.current
    if (!el) return
    el.style.height = 'auto'
    el.style.height = Math.min(el.scrollHeight, innerHeight / 2) + 'px'
  }, [t])
  useEffect(() => {
    const el = field.current
    el?.focus()
    el?.setSelectionRange(el.value.length, el.value.length)
  }, [])
  const send = async () => {
    if (!t.trim() || busy) return
    setBusy(true)
    if (await onSend(t.trim())) setBusy(false)
  }
  return (
    <div className="cp-edit">
      <textarea ref={field} value={t} aria-label="Edit question" onChange={(e) => setT(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Escape') { e.preventDefault(); onCancel() }
          else if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing && !touchScreen()) { e.preventDefault(); void send() }
        }} />
      <div className="cp-edit-buttons">
        <Button onClick={onCancel}>Cancel</Button>
        <Button kind="primary" busy={busy} disabled={!t.trim()} onClick={() => void send()}>Send</Button>
      </div>
    </div>
  )
}
