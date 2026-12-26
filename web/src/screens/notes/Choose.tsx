// Notes' small choices, loaded when one is asked for: a notebook's or
// section's colour, the section a page goes to, and where a section goes.
import { useEffect, useRef, useState } from 'react'
import { api, ApiError, type Schemas } from '../../api/client'
import { navigate } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { ask, Button, Dialog, ErrorText, toast } from '../../ui/ui'
import { isDiary } from './diary'
import { napi, type Notebook, type Page, type Section } from './napi'

// remove deletes a notebook (a shared one is only left), a section or a page,
// once the person has said so; false when it is still there.
export async function remove({ nb, sec, page }: { nb?: Notebook; sec?: Section; page?: { id: string; title: string } }): Promise<boolean> {
  const what = nb ? `${nb.name} and all its pages` : sec ? `the section ${sec.name} and its pages` : `“${page!.title}”`
  if (!(await (nb?.shared ? ask(`Stop seeing ${nb.name}?`, 'Leave') : ask(`Delete ${what}? It goes to the trash in Files.`, 'Delete')))) return false
  try {
    await (nb ? napi.deleteNotebook(nb.id) : sec ? napi.deleteSection(sec.id) : napi.deletePage(page!.id))
    return true
  } catch (e) {
    toast(e instanceof ApiError ? e.message : 'Could not delete it')
    return false
  }
}

/** sure asks before several pages are deleted ("3 pages"). */
export const sure = (pages: string) => ask(`Delete ${pages}? They go to the trash in Files.`, 'Delete')

// showInFiles opens a page's file in its folder; a page only listed is read
// first for its file.
export async function showInFiles(id: string, page?: Page | null) {
  try {
    navigate(`/files/id/${(page ?? (await napi.page(id))).fileId}`)
  } catch (e) {
    toast(e instanceof ApiError ? e.message : 'Could not open it')
  }
}

// each does fn to every page chosen, one after the other, and says done or how
// many it could not be done to.
export async function each<P>(chosen: P[], fn: (p: P) => Promise<unknown>, done: string) {
  let failed = 0
  for (const p of chosen) await fn(p).catch(() => failed++)
  toast(failed ? `${failed} could not be changed` : done)
}

const palette = ['', '#0070ad', '#2e7d32', '#c62828', '#6a1b9a', '#ef6c00', '#00838f', '#5d4037']

export function ColourDialog({ color, onPick, onClose }: { color: string; onPick: (color: string) => Promise<void>; onClose: () => void }) {
  return (
    <Dialog open title="Colour" onClose={onClose}>
      <div className="note-colors" role="radiogroup" aria-label="Colour">
        {palette.map((c) => (
          <button key={c || 'none'} type="button" role="radio" aria-checked={color === c} aria-label={c || 'No colour'} className="note-color"
            style={{ background: c || 'var(--surface-3)' }} onClick={async () => {
              try {
                await onPick(c)
                onClose()
              } catch (e) {
                toast(e instanceof ApiError ? e.message : 'Could not change it')
              }
            }} />
        ))}
      </div>
    </Dialog>
  )
}

// SectionPicker lists every section one may add pages to.
export function SectionPicker({ books, ...rest }: { books: Notebook[]; title: string; action: string; onPick: (id: number) => Promise<void>; onClose: () => void }) {
  return <Picker {...rest} label="Sections" groups={books.filter((b) => b.canEdit).map((b) => ({ id: b.id, name: b.name, items: b.sections }))} />
}

// PlaceSection moves a section to another notebook, or merges it into
// another section: among the notebooks of the same owner one may write in.
export function PlaceSection({ sec, nb, merge, books, onDone, onClose }: { sec: Section; nb: Notebook; merge: boolean; books: Notebook[]; onDone: (section: number) => void; onClose: () => void }) {
  const mine = books.filter((b) => b.canEdit && !isDiary(b) && b.shared === nb.shared && b.owner === nb.owner)
  const path = (b: Notebook, s?: Section) => (s ? `${b.path}/${s.name}` : b.path)
  const post = (what: string, body: object) => api<Section>('POST', `/notes/sections/${sec.id}/${what}`, body).then((s) => onDone(s.id))
  return merge ? (
    <Picker title={`Merge ${sec.name} into`} action="Merge" label="Sections" onClose={onClose} onPick={(into) => post('merge', { into })}
      notes={(id) => { const b = mine.find((x) => x.sections.some((s) => s.id === id))!; return sharing([path(nb, sec), path(nb)], [path(b, b.sections.find((s) => s.id === id)), path(b)]) }}
      groups={mine.map((b) => ({ id: b.id, name: b.name, items: b.sections.filter((s) => s.id !== sec.id) })).filter((g) => g.items.length)} />
  ) : (
    <Picker title={`Move ${sec.name} to`} action="Move" label="Notebooks" onClose={onClose} onPick={(notebookId) => post('move', { notebookId })}
      // The section keeps shares of its own.
      notes={(id) => sharing([path(nb, sec), path(nb)], [path(nb, sec), path(mine.find((b) => b.id === id)!)])}
      groups={[{ id: 0, name: '', items: mine.filter((b) => b.id !== nb.id) }]} />
  )
}

// audience is who the items at these paths are shared with: each once, by
// name. Only the shares one may see: all of them in one's own files.
async function audience(paths: string[]): Promise<Map<string, string>> {
  const all = await Promise.all(paths.map((p) => api<{ shares: Schemas['Share'][] }>('GET', `/shares?path=${encodeURIComponent(p)}`)))
  return new Map(all.flatMap((r) => r.shares).map((s) => (s.type === 'link' ? ['link', 'anyone with its link'] : [`${s.type}:${s.withId || s.with}`, s.withName || s.with])))
}

// sharing says whom the pages would lose, and whom they would gain, when
// they go from one place to another; nothing where the two are the same.
async function sharing(from: string[], to: string[]): Promise<string[]> {
  const [a, b] = await Promise.all([audience(from), audience(to)])
  const only = (x: Map<string, string>, y: Map<string, string>) => {
    const names = [...x].filter(([k]) => !y.has(k)).map(([, name]) => name)
    return names.length > 3 ? `${names.slice(0, 2).join(', ')} and ${names.length - 2} others` : names.length > 1 ? `${names.slice(0, -1).join(', ')} and ${names.at(-1)}` : names.join('')
  }
  const lose = only(a, b), gain = only(b, a)
  return [lose && `No longer shared with ${lose}`, gain && `Will be shared with ${gain}`].filter(Boolean)
}

// Picker is one choice from a list in groups, then its action. notes are
// lines about the choice made; the action waits until they are there.
function Picker({ title, action, label, groups, notes, onPick, onClose }: { notes?: (id: number) => Promise<string[]>; title: string; action: string; label: string; groups: { id: number; name: string; items: { id: number; name: string }[] }[]; onPick: (id: number) => Promise<void>; onClose: () => void }) {
  const [sel, setSel] = useState(0)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const [lines, setLines] = useState<string[] | null>([])
  const asked = useRef(notes)
  useEffect(() => {
    if (!sel || !asked.current) return
    let live = true
    setLines(null)
    asked.current(sel).then((l) => { if (live) setLines(l) }, (e) => { if (live) { setError(e); setLines([]) } })
    return () => { live = false }
  }, [sel])
  const none = !groups.some((g) => g.items.length)
  return (
    <Dialog open title={title} onClose={onClose}>
      {none ? <p className="muted">There is no other to choose</p> : (
        <div className="note-picker" role="listbox" aria-label={label}>
          {groups.map((g) => (
            <div key={g.id} role="group" aria-label={g.name || label}>
              {g.name && <div className="note-picker-book"><Icon name="notebook" size={18} /> {g.name}</div>}
              {g.items.map((s) => (
                <button key={s.id} type="button" role="option" aria-selected={sel === s.id} className={sel === s.id ? 'on' : ''} onClick={() => setSel(s.id)}>{s.name}</button>
              ))}
            </div>
          ))}
        </div>
      )}
      <div className="note-picker-notes" role="status">{lines?.map((l) => <p key={l}>{l}</p>)}</div>
      <ErrorText error={error} />
      <div className="actions">
        <Button onClick={onClose}>Cancel</Button>
        <Button kind="primary" disabled={!sel || !lines} busy={busy} onClick={async () => {
          setBusy(true)
          try {
            await onPick(sel)
            onClose()
          } catch (e) {
            setError(e)
            setBusy(false)
          }
        }}>{action}</Button>
      </div>
    </Dialog>
  )
}
