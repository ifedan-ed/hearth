// Pieces the Files screens share: a file's icon or thumbnail, the folder
// picker for move and copy, and the small dialogs.
import { useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { Icon } from '../../ui/icons'
import { Button, Dialog, ErrorText, Field, Loading } from '../../ui/ui'
import { filesApi, urls, type Item } from './fapi'
import { crumbs, iconOf, join, kindOf, splitExt, uniqueName, validName, type Kind } from './paths'
import '../../ui/shared.css'

const pageKinds = new Set<Kind>(['pdf', 'doc', 'sheet', 'slides'])

// FileIcon is a thumbnail when there is one, else the type's icon. Images
// load lazily, so a long folder asks only for what is on screen.
export function FileIcon({ item, size = 20, thumb = 64 }: { item: Item; size?: number; thumb?: number }) {
  const [failed, setFailed] = useState(false)
  if (item.preview && !failed) {
    const img = <img src={urls.preview(item.path, thumb) + '&v=' + item.etag} alt="" loading="lazy" decoding="async" onError={() => setFailed(true)} />
    // A page (PDF, document) at row size is mostly white: its type's icon
    // sits on the corner so the row still says what the file is.
    if (!pageKinds.has(kindOf(item.mime))) return img
    return <>{img}<span className="kbadge"><Icon name={iconOf(item.mime)} size={14} /></span></>
  }
  return <Icon name={item.isDir && item.mount ? (item.mount === 'share' ? 'share' : item.mount === 'team' ? 'users' : 'folder') : iconOf(item.mime, item.isDir)} size={size} />
}

// VirusMark warns beside a file's name that the virus scan found
// something in it. The file stays readable: the mark is the warning.
export function VirusMark({ item }: { item: Item }) {
  if (!item.virus) return null
  return <span className="badge badge-warn virus-mark" title={item.virus.signature}><Icon name="alert" size={14} />Virus found</span>
}

// ShareMark is the mark of a shared item in a list: people when named
// people, groups or teams reach it (or it is shared with you), a globe
// when anyone with a link does (docs/plans/sharing-and-sites.md,
// section 4). Its words are for screen readers and the pointer's tip.
export function ShareMark({ item }: { item: Item }) {
  if (!item.shared) return null
  const pub = item.shared === 'public'
  const label = pub ? 'Anyone with the link' : 'Shared'
  return <span className={`share-mark${pub ? ' public' : ''}`} role="img" aria-label={label} title={label}><Icon name={pub ? 'globe' : 'people'} size={16} /></span>
}

// FolderPicker chooses a folder to move or copy into. New folder makes
// one in the folder shown (the same name rules and refusals as Files'
// own New folder) and goes into it, so it is the one chosen.
export function FolderPicker({ open, title, action, start, onPick, onClose }: {
  open: boolean; title: string; action: string; start: string; onPick: (dir: string) => Promise<void>; onClose: () => void
}) {
  const [dir, setDir] = useState(start)
  const [list, setList] = useState<Item[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const [naming, setNaming] = useState(false)
  useEffect(() => {
    if (open) setDir(start)
  }, [open, start])
  useEffect(() => {
    if (!open) return
    setList(null)
    // Only the latest folder's answer counts. On reopening, this runs once
    // for the folder left open last time and again for start; were the
    // first answer to come back last, the picker would show the old
    // folder's contents under the new folder's name.
    let current = true
    filesApi.list(dir).then((r) => { if (current) setList(r.children.filter((c) => c.isDir)) }, (e) => { if (current) setError(e) })
    return () => { current = false }
  }, [open, dir])
  const pick = async () => {
    setBusy(true)
    setError(null)
    try {
      await onPick(dir)
      onClose()
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
    <Dialog open={open} title={title} onClose={onClose}>
      <div className="stack">
        <nav className="picker-crumbs" aria-label="Folder">
          {crumbs(dir).map((c, i, all) => (
            <span key={c.path}>
              <button onClick={() => setDir(c.path)}>{c.name}</button>{i < all.length - 1 && '/'}
            </span>
          ))}
        </nav>
        <div className="picker" role="list">
          {list === null ? <Loading /> : list.length === 0 ? <p className="muted" style={{ padding: 12, margin: 0 }}>No folders</p> : list.map((f) => (
            <button key={f.id} role="listitem" onClick={() => setDir(f.path)}><Icon name="folder" size={18} />{f.name}</button>
          ))}
        </div>
        <ErrorText error={error} />
        <div className="actions">
          <Button icon="folderPlus" onClick={() => setNaming(true)} disabled={list === null}>New folder</Button>
          <Button kind="primary" onClick={pick} busy={busy}>{action}</Button>
        </div>
      </div>
    </Dialog>
    <NameDialog open={naming} title="New folder" action="Create" initial={uniqueName('New folder', (list ?? []).map((f) => f.name))}
        onSave={async (name) => {
          const made = await filesApi.mkdir(join(dir, name))
          setError(null)
          setDir(made.path)
        }} onClose={() => setNaming(false)} />
    </>
  )
}

// NameDialog asks for a name (new folder, rename), selecting the name
// without its extension when renaming a file.
export function NameDialog({ open, title, action, initial, isFile, onSave, onClose, children }: {
  open: boolean; title: string; action: string; initial: string; isFile?: boolean; onSave: (name: string) => Promise<void>; onClose: () => void
  // children: more of the form under the name (New folder's switch).
  children?: ReactNode
}) {
  const [name, setName] = useState(initial)
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  useEffect(() => {
    if (!open) return
    setName(initial)
    setError(null)
    requestAnimationFrame(() => {
      const el = input.current
      if (!el) return
      el.focus()
      el.setSelectionRange(0, isFile ? splitExt(initial)[0].length : initial.length)
    })
  }, [open, initial, isFile])
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (!validName(name)) return setError(null)
    setBusy(true)
    try {
      await onSave(name.trim())
      onClose()
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog open={open} title={title} onClose={onClose}>
      <form className="stack" onSubmit={submit}>
        <Field ref={input} label="Name" required maxLength={250} value={name} onChange={(e) => setName(e.target.value)}
          error={name && !validName(name) ? 'Not a valid name' : undefined} />
        {children}
        <ErrorText error={error} />
        <div className="actions"><Button kind="primary" type="submit" busy={busy}>{action}</Button></div>
      </form>
    </Dialog>
  )
}

export { join }
