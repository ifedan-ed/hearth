// The history's dialogs (History.tsx): naming a chat or a folder, moving
// a chat to a folder, a folder's menu, and a folder's project (its
// instructions and files). Their own chunk, fetched when one is first
// opened, so the chat's first use does not carry them.
import { useRef, useState, type FormEvent } from 'react'
import { api } from '../../api/client'
import { navigate } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { RowMenu } from '../../ui/rowmenu'
import { ask, Button, Dialog, ErrorText, Field, IconButton, toast, useAction } from '../../ui/ui'
import { PickFiles } from '../files/pick'
import { capi, type ChatFolder, type ChatInfo } from './capi'
import './project.css'

// NameDialog asks for one name (a chat's title, a folder's name). It
// opens with the field focused and its text selected, so typing replaces
// the name and an arrow key keeps it to change.
export function NameDialog({ title, label, value, action, onClose, onSave }: { title: string; label: string; value: string; action: string; onClose: () => void; onSave: (v: string) => Promise<void> }) {
  const [v, setV] = useState(value)
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    await onSave(v.trim())
  })
  return (
    <Dialog open title={title} onClose={onClose}>
      <form className="stack" onSubmit={(e) => void save.run(e)}>
        <Field label={label} value={v} onChange={(e) => setV(e.target.value)} maxLength={200} required autoFocus onFocus={(e) => e.currentTarget.select()} />
        <ErrorText error={save.error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={save.busy} disabled={!v.trim()}>{action}</Button>
        </div>
      </form>
    </Dialog>
  )
}

export function NewFolder({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  return <NameDialog title="New folder" label="Name" value="" action="Make folder" onClose={onClose}
    onSave={async (name) => { await capi.addFolder(name); onClose(); onDone() }} />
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

type ProjectFile = NonNullable<ChatFolder['files']>[number]

/**
 * Project makes a folder a project, or changes one: instructions every
 * chat in it is told, and files it names (the Copilot reads them when a
 * question needs them). Emptied of both, it is an ordinary folder again.
 */
export function Project({ folder, onClose, onDone }: { folder: ChatFolder; onClose: () => void; onDone: () => void }) {
  const [text, setText] = useState(folder.instructions ?? '')
  const [files, setFiles] = useState<ProjectFile[]>(folder.files ?? [])
  const [picking, setPicking] = useState(false)
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    await api('PUT', `/copilot/folders/${folder.id}/project`, { instructions: text.trim(), files: files.map((f) => f.id) })
    onDone()
  })
  return (
    <Dialog open title={`Project: ${folder.name}`} onClose={onClose}>
      <form className="stack" onSubmit={(e) => void save.run(e)}>
        <div className="field cp-project-text">
          <label htmlFor="cp-project-instructions">Instructions</label>
          <textarea id="cp-project-instructions" rows={5} maxLength={4000} value={text} onChange={(e) => setText(e.target.value)} />
        </div>
        <div className="field">
          <span className="field-name">Files</span>
          {files.length > 0 && (
            <ul className="plain-list cp-project-files">
              {files.map((f) => (
                <li key={f.id}>
                  <Icon name="file" size={18} />
                  <span className="cp-project-file" title={f.path}>{f.name}</span>
                  <IconButton icon="x" label={`Remove ${f.name}`} onClick={() => setFiles(files.filter((x) => x.id !== f.id))} />
                </li>
              ))}
            </ul>
          )}
          <div><Button type="button" icon="plus" onClick={() => setPicking(true)} disabled={files.length >= 50}>Add files</Button></div>
        </div>
        <ErrorText error={save.error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={save.busy}>Save</Button>
        </div>
      </form>
      {picking && <PickFiles title="Add files" action="Add" multiple accept={(it) => !it.crypt} onClose={() => setPicking(false)}
        onPick={(picked) => {
          const have = new Set(files.map((f) => f.id))
          setFiles([...files, ...picked.filter((it) => !have.has(it.id)).map((it) => ({ id: it.id, name: it.name, path: it.path }))].slice(0, 50))
          setPicking(false)
        }} />}
    </Dialog>
  )
}

/**
 * FolderMenu is a chat folder's menu (New chat in it, Project, Rename,
 * Delete folder) and the dialog an action opens, which replaces the menu
 * until it closes. Here, not in History.tsx: the menu is opened rarely,
 * and the history is in the Copilot's first use (web/size-budget.json).
 */
export function FolderMenu({ folder, at, onClose, onChange }: { folder: ChatFolder; at: { x: number; y: number }; onClose: () => void; onChange: () => void }) {
  const [dialog, setDialog] = useState<'name' | 'project' | null>(null)
  // A pick that opens a dialog keeps this mounted when the menu closes.
  const opening = useRef(false)
  const open = (d: 'name' | 'project') => () => { opening.current = true; setDialog(d) }
  if (dialog === 'name') {
    return <NameDialog title="Rename folder" label="Name" value={folder.name} action="Rename" onClose={onClose}
      onSave={async (name) => { await capi.renameFolder(folder.id, name); onChange(); onClose() }} />
  }
  if (dialog === 'project') return <Project folder={folder} onClose={onClose} onDone={() => { onChange(); onClose() }} />
  return (
    // RowMenu closes before it runs the pick: the check waits for the
    // pick to have said whether it opens a dialog.
    <RowMenu at={at} close={() => queueMicrotask(() => { if (!opening.current) onClose() })} actions={[
      { label: 'New chat', icon: 'plus', run: () => navigate(`/copilot?folder=${folder.id}`) },
      { label: 'Project', icon: 'settings', run: open('project') },
      { label: 'Rename', icon: 'pencil', run: open('name') },
      { label: 'Delete folder', icon: 'trash', danger: true, run: () => void (async () => {
        if (await ask(`Delete "${folder.name}"? Its chats stay.`, 'Delete folder')) {
          await capi.removeFolder(folder.id).then(onChange, (e: Error) => toast(e.message))
        }
      })() },
    ]} />
  )
}

// shareLink shares a chat by link (on: making the link when it has none,
// then copying it) or stops sharing it, and gives the chat as it is now.
// Here rather than in History.tsx, so the list carries none of it until
// it is used.
export async function shareLink(c: ChatInfo, on: boolean): Promise<ChatInfo> {
  if (!on) return capi.share(c.id, false)
  const s = c.share ? c : await capi.share(c.id, true)
  void navigator.clipboard?.writeText(`${location.origin}/copilot/shared/${s.share}`)
  toast('Link copied')
  return s
}
