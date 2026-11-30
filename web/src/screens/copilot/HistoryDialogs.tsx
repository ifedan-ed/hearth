// The history's dialogs (History.tsx): naming a chat or a folder, and
// moving a chat to a folder. Their own chunk, fetched when one is first
// opened, so the chat's first use does not carry them.
import { useState, type FormEvent } from 'react'
import { Button, Dialog, ErrorText, Field, useAction } from '../../ui/ui'
import { capi, type ChatFolder, type ChatInfo } from './capi'

export function NameDialog({ title, label, value, action, onClose, onSave }: { title: string; label: string; value: string; action: string; onClose: () => void; onSave: (v: string) => Promise<void> }) {
  const [v, setV] = useState(value)
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    await onSave(v.trim())
  })
  return (
    <Dialog open title={title} onClose={onClose}>
      <form className="stack" onSubmit={(e) => void save.run(e)}>
        <Field label={label} value={v} onChange={(e) => setV(e.target.value)} maxLength={200} required autoFocus />
        <ErrorText error={save.error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={save.busy} disabled={!v.trim()}>{action}</Button>
        </div>
      </form>
    </Dialog>
  )
}

export function Rename({ chat, onClose, onDone }: { chat: ChatInfo; onClose: () => void; onDone: (c: ChatInfo) => void }) {
  return <NameDialog title="Rename chat" label="Title" value={chat.title} action="Rename" onClose={onClose}
    onSave={async (title) => onDone(await capi.change(chat.id, { title }))} />
}

// Move puts a chat in a folder (or none).
export function Move({ chat, folders, onClose, onDone }: { chat: ChatInfo; folders: ChatFolder[]; onClose: () => void; onDone: (c: ChatInfo) => void }) {
  const move = useAction(async (folder: number) => onDone(await capi.change(chat.id, { folder })))
  return (
    <Dialog open title="Move to folder" onClose={onClose}>
      <div className="cp-move">
        {[{ id: 0, name: 'No folder' }, ...folders].map((f) => (
          <button key={f.id} type="button" className={`cp-move-to${(chat.folder ?? 0) === f.id ? ' active' : ''}`} disabled={move.busy} onClick={() => void move.run(f.id)}>
            {f.name}
          </button>
        ))}
        {folders.length === 0 && <p className="muted">No folders yet</p>}
      </div>
      <ErrorText error={move.error} />
    </Dialog>
  )
}
