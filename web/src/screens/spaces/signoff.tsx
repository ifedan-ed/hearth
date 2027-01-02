// The "Request sign-off" dialog: chosen approvers (any one of them, or
// all), an optional due date and a message, for a file or a list item.
// The server checks that each approver may see it.
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { Button, Dialog, ErrorText, Field, IconButton, toast, useAction } from '../../ui/ui'
import '../../ui/shared.css'

type Target = { target: 'item' | 'file'; targetId?: number; path?: string; containerId: number }
type Person = Schemas['Person']

export function SignOffDialog({ open, onClose, space, target, onSent }: { open: boolean; onClose: () => void; space: number; target: Target; onSent: () => void }) {
  const [approvers, setApprovers] = useState<Person[]>([])
  const [mode, setMode] = useState<'any' | 'all'>('any')
  const [due, setDue] = useState('')
  const [message, setMessage] = useState('')
  const [q, setQ] = useState('')
  const [found, setFound] = useState<Person[]>([])
  useEffect(() => {
    if (!open) return
    setApprovers([])
    setMode('any')
    setDue('')
    setMessage('')
    setQ('')
  }, [open])
  useEffect(() => {
    if (!q.trim()) {
      setFound([])
      return
    }
    let old = false
    const t = setTimeout(() => api<Schemas['PeopleOutputBody']>('GET', `/people?q=${encodeURIComponent(q.trim())}`).then((r) => old || setFound(r.people ?? []), () => old || setFound([])), 200)
    return () => {
      old = true
      clearTimeout(t)
    }
  }, [q])
  const send = useAction(async () => {
    await api('POST', `/spaces/${space}/signoffs`, { ...target, approvers: approvers.map((p) => p.id), mode, message, dueAt: due ? new Date(due).toISOString() : undefined })
    toast('Sign-off requested')
    onSent()
    onClose()
  })
  return (
    <Dialog open={open} title="Request sign-off" onClose={onClose}>
      <form className="stack" onSubmit={(e: FormEvent) => { e.preventDefault(); void send.run() }}>
        <div className="field">
          <label htmlFor="signoff-q">Approvers</label>
          {approvers.length > 0 && (
            <div className="chips">
              {approvers.map((p) => (
                <span key={p.id} className="chip">{p.displayName || p.username}
                  <IconButton icon="x" type="button" label={`Remove ${p.displayName || p.username}`} onClick={() => setApprovers((a) => a.filter((x) => x.id !== p.id))} />
                </span>
              ))}
            </div>
          )}
          <input id="signoff-q" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Name or username" autoComplete="off" />
          {found.length > 0 && (
            <ul className="space-picks" aria-label="People found">
              {found.map((p) => (
                <li key={p.id}><button type="button" onClick={() => { setApprovers((a) => a.some((x) => x.id === p.id) ? a : [...a, p]); setQ('') }}>
                  {p.displayName || p.username} <span className="muted">{p.username}</span></button></li>
              ))}
            </ul>
          )}
        </div>
        <fieldset className="choice">
          <legend>Decided by</legend>
          <label><input type="radio" name="signoff-mode" checked={mode === 'any'} onChange={() => setMode('any')} />Any one approver</label>
          <label><input type="radio" name="signoff-mode" checked={mode === 'all'} onChange={() => setMode('all')} />Everyone</label>
        </fieldset>
        <Field label="Due" type="datetime-local" value={due} onChange={(e) => setDue(e.target.value)} />
        <div className="field">
          <label htmlFor="signoff-msg">Message</label>
          <textarea id="signoff-msg" className="space-textarea" rows={3} maxLength={2000} value={message} onChange={(e) => setMessage(e.target.value)} />
        </div>
        <ErrorText error={send.error} />
        <div className="actions"><Button kind="primary" type="submit" disabled={approvers.length === 0} busy={send.busy}>Send</Button></div>
      </form>
    </Dialog>
  )
}
