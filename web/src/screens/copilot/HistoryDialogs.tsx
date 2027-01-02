// The history's menus and dialogs (History.tsx): a chat's menu and a
// folder's, naming either, moving a chat to a folder, and a folder's
// project (its instructions and files). Their own chunk, fetched when one is first
// opened, so the chat's first use does not carry them.
import { useRef, useState, type Dispatch, type FormEvent, type SetStateAction } from 'react'
import { api } from '../../api/client'
import { navigate } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { RowMenu } from '../../ui/rowmenu'
import { copyText } from '../../ui/copy'
import { ask, Button, Dialog, ErrorText, Field, IconButton, toast, useAction } from '../../ui/ui'
import { PickFiles } from '../files/pick'
import { capi, deleting, type ChatFolder, type ChatInfo } from './capi'
import './project.css'

// NameDialog asks for one name (a chat's title, a folder's name). It
// opens with the field focused and its text selected, so typing replaces
// the name and an arrow key keeps it to change.
function NameDialog({ title, label, value, action, onClose, onSave }: { title: string; label: string; value: string; action: string; onClose: () => void; onSave: (v: string) => Promise<void> }) {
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

function Rename({ chat, onClose, onDone }: { chat: ChatInfo; onClose: () => void; onDone: (c: ChatInfo) => void }) {
  return <NameDialog title="Rename chat" label="Title" value={chat.title} action="Rename" onClose={onClose}
    onSave={async (title) => onDone(await capi.change(chat.id, { title }))} />
}

// Move puts a chat in a folder (or none).
function Move({ chat, folders, onClose, onDone }: { chat: ChatInfo; folders: ChatFolder[]; onClose: () => void; onDone: (c: ChatInfo) => void }) {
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
function Project({ folder, onClose, onDone }: { folder: ChatFolder; onClose: () => void; onDone: () => void }) {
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

// useMenuDialog is a menu whose picks may open a dialog in its place: a
// pick that does keeps the menu's component mounted when the menu closes.
// RowMenu closes before it runs the pick, so the check waits for the
// pick to have said whether it opens one.
function useMenuDialog<D extends string>(onClose: () => void) {
  const [dialog, setDialog] = useState<D | null>(null)
  const opening = useRef(false)
  return {
    dialog,
    open: (d: D) => () => { opening.current = true; setDialog(d) },
    close: () => queueMicrotask(() => { if (!opening.current) onClose() }),
  }
}

type At = { x: number; y: number }

type ChatMenuProps = {
  chat: ChatInfo
  folders: ChatFolder[]
  at: At
  onClose: () => void
  onChange: (c: ChatInfo) => void
  // onGone: the chat was archived or deleted. setGone: the chats the
  // history leaves out, being deleted.
  onGone?: (id: number) => void
  setGone: Dispatch<SetStateAction<Set<number>>>
  reload: () => void
}

// UNDO_MS is how long Undo is offered (the toast with an action stays 7 s).
const UNDO_MS = 7000

function deleteNow(id: number, keepalive = false) {
  clearTimeout(deleting.get(id))
  deleting.delete(id)
  return api('DELETE', `/copilot/chats/${id}`, undefined, { keepalive })
}

// Leaving the page does not cancel a delete the person asked for.
addEventListener('pagehide', () => { for (const id of [...deleting.keys()]) deleteNow(id, true).catch(() => {}) })

/** ChatMenu is a chat's menu and the dialog an action opens. */
export function ChatMenu({ chat: c, folders, at, onClose, onChange, onGone, setGone, reload }: ChatMenuProps) {
  const remove = () => {
    setGone((g) => new Set(g).add(c.id))
    onGone?.(c.id)
    const back = () => setGone((g) => { const n = new Set(g); n.delete(c.id); return n })
    deleting.set(c.id, window.setTimeout(() => void deleteNow(c.id).then(reload, () => {
      back()
      toast('The chat could not be deleted')
      reload()
    }), UNDO_MS))
    toast('Chat deleted', {
      label: 'Undo', run: () => {
        clearTimeout(deleting.get(c.id))
        deleting.delete(c.id)
        back()
      },
    })
  }
  const { dialog, open, close } = useMenuDialog<'name' | 'move'>(onClose)
  const done = (after: ChatInfo) => { onChange(after); onClose() }
  if (dialog === 'name') return <Rename chat={c} onClose={onClose} onDone={done} />
  if (dialog === 'move') return <Move chat={c} folders={folders} onClose={onClose} onDone={done} />
  const run = (work: () => Promise<ChatInfo>) => () => void work().then(onChange, (e: Error) => toast(e.message))
  return (
    <RowMenu at={at} close={close} actions={[
      { label: 'Rename', icon: 'pencil', run: open('name') },
      { label: c.pinned ? 'Unpin' : 'Pin', icon: c.pinned ? 'unpin' : 'pinned', run: run(() => capi.change(c.id, { pinned: !c.pinned })) },
      { label: 'Move to folder', icon: 'move', run: open('move') },
      { label: c.archived ? 'Unarchive' : 'Archive', icon: c.archived ? 'unarchive' : 'archive', run: run(async () => {
        const after = await capi.change(c.id, { archived: !c.archived })
        if (after.archived) onGone?.(c.id)
        return after
      }) },
      'sep',
      { label: c.share ? 'Copy link' : 'Share link', icon: c.share ? 'link' : 'share', run: run(() => shareLink(c)) },
      { label: 'Stop sharing', icon: 'ban', hidden: !c.share, run: run(() => capi.share(c.id, false)) },
      'sep',
      { label: 'Delete', icon: 'trash', danger: true, run: remove },
    ]} />
  )
}

/**
 * FolderMenu is a chat folder's menu (New chat in it, Project, Rename,
 * Delete folder) and the dialog an action opens.
 */
export function FolderMenu({ folder, at, onClose, onChange }: { folder: ChatFolder; at: At; onClose: () => void; onChange: () => void }) {
  const { dialog, open, close } = useMenuDialog<'name' | 'project'>(onClose)
  if (dialog === 'name') {
    return <NameDialog title="Rename folder" label="Name" value={folder.name} action="Rename" onClose={onClose}
      onSave={async (name) => { await capi.renameFolder(folder.id, name); onChange(); onClose() }} />
  }
  if (dialog === 'project') return <Project folder={folder} onClose={onClose} onDone={() => { onChange(); onClose() }} />
  return (
    <RowMenu at={at} close={close} actions={[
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

// shareLink copies a chat's link, made first when it has none, and gives
// the chat as it is now.
async function shareLink(c: ChatInfo): Promise<ChatInfo> {
  const s = c.share ? c : await capi.share(c.id, true)
  // Safari may refuse after the wait for the server; Copy link then does it.
  if (await copyText(`${location.origin}/copilot/shared/${s.share}`)) toast('Link copied')
  return s
}
