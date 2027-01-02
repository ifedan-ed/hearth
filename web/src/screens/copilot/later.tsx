// What the chat does not need to be drawn, fetched right after it is
// (Composer.tsx): the files to send and the lines above the field, the
// watch for dropped files and for the shortcuts, and the chats of an opened folder.
import { Icon, type IconName } from '../../ui/icons'
import { ErrorText, IconButton, Loading } from '../../ui/ui'
import { capi } from './capi'
import type { Draft } from './Composer'
import { useChats, type FolderProps } from './History'
import type { Handlers } from './keys'

/** watchDrops sends files dropped on zone to add; the result stops it. The
 *  zone is marked while files are over it (copilot.css .cp-dropping). */
export function watchDrops(zone: HTMLElement, add: (files: File[]) => void): () => void {
  const over = (e: DragEvent) => {
    if (!e.dataTransfer?.types.includes('Files')) return
    e.preventDefault()
    zone.classList.add('cp-dropping')
  }
  const leave = (e: DragEvent) => {
    if (!zone.contains(e.relatedTarget as Node)) zone.classList.remove('cp-dropping')
  }
  const take = (e: DragEvent) => {
    zone.classList.remove('cp-dropping')
    if (!e.dataTransfer?.files.length) return
    e.preventDefault()
    add([...e.dataTransfer.files])
  }
  zone.addEventListener('dragover', over)
  zone.addEventListener('dragleave', leave)
  zone.addEventListener('drop', take)
  return () => {
    zone.removeEventListener('dragover', over)
    zone.removeEventListener('dragleave', leave)
    zone.removeEventListener('drop', take)
  }
}

/** Chip is a line above the field: where a question branches off, or the
 *  one that waits its turn. off takes it away. */
export function Chip({ icon, text, label, queued, off }: { icon: IconName; text: string; label: string; queued?: boolean; off?: () => void }) {
  return (
    <div className={`cp-branch-chip${queued ? ' cp-queued' : ''}`} role={queued ? 'status' : undefined}>
      <Icon name={icon} size={16} />
      <span>{text}</span>
      <IconButton icon="x" label={label} onClick={off} />
    </div>
  )
}

/** Drafts are the files to send; drop takes one away. */
export function Drafts({ files, drop }: { files: Draft[]; drop: (d: Draft) => void }) {
  return (
    <ul className="cp-drafts" aria-label="Files to send">
      {files.map((f) => <DraftChip key={f.key} d={f} onRemove={() => drop(f)} />)}
    </ul>
  )
}

// DraftChip is one file on its way: its preview (a picture) or name, its
// upload's progress, or why it was refused.
function DraftChip({ d, onRemove }: { d: Draft; onRemove: () => void }) {
  const pending = !d.att && !d.error
  const src = d.att && d.picture ? capi.preview(d.att.id, 256) : d.local
  return (
    <li className={`cp-draft${d.error ? ' cp-draft-failed' : ''}${d.picture ? ' cp-draft-picture' : ''}`} title={d.error || d.name}>
      {d.picture && src ? <img src={src} alt={d.name} width={56} height={56} decoding="async" /> : <Icon name={d.error ? 'alert' : 'file'} size={20} />}
      {(!d.picture || d.error) && <span className="cp-draft-name">{d.error || d.name}</span>}
      {pending && <span className="cp-draft-progress" role="progressbar" aria-label={`Uploading ${d.name}`} aria-valuenow={Math.round((100 * d.sent) / Math.max(1, d.size))} />}
      <IconButton icon="x" label={`Remove ${d.name}`} onClick={onRemove} />
    </li>
  )
}

/** FolderChats are an opened folder's chats. */
export function FolderChats({ folder, row, version }: FolderProps) {
  const { rows: chats, error, pager } = useChats({ folder: folder.id }, version)
  return (
    <div className="cp-folder-chats" role="group" aria-label={folder.name}>
      <ErrorText error={error} />
      {!chats && !error && <Loading />}
      {chats?.length === 0 && <p className="muted">Empty</p>}
      {chats?.map(row)}
      {pager}
    </div>
  )
}

function typing(t: EventTarget | null): boolean {
  return !!(t as HTMLElement | null)?.closest?.('input, textarea, select, [contenteditable]')
}

/** watchKeys runs the screen-wide keys' handlers (keys.ts); the result stops it. */
export function watchKeys(now: { current: Handlers }): () => void {
  const on = (e: KeyboardEvent) => {
    // Dialogs and menus handle their own keys.
    if (e.defaultPrevented || document.querySelector('dialog[open], [role=menu], .cp-models')) return
    const run = (fn: () => void) => { e.preventDefault(); fn() }
    const k = now.current
    if (e.key === 'Escape' && e.shiftKey) return run(k.focus)
    if (e.altKey && !e.ctrlKey && !e.metaKey) {
      if (e.code === 'KeyN') return run(k.fresh)
      if (e.code === 'KeyR') return run(k.again)
      if (e.code === 'KeyC') return run(k.copy)
      return
    }
    if (typing(e.target) || e.ctrlKey || e.metaKey) return
    if (e.key === '?') return run(k.help)
    if (e.key === 'Escape') return run(k.stop)
  }
  window.addEventListener('keydown', on)
  return () => window.removeEventListener('keydown', on)
}
