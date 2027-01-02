// Publishing to the web (internal/spaces publish.go): a space, its wiki or
// one page with the wiki pages under it, as a read-only public link with
// an optional password and end date. The dialog lists the thing's links
// (copy, take down) and makes new ones; Settings lists every link of the
// space. The server decides who may publish and what a link shows; the
// organisation's policy can turn publishing off (boot's sharing).
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { currentBoot } from '../../lib/boot'
import { Copy } from '../../ui/copy'
import { Badge, Button, Dialog, ErrorText, Field, IconButton, Switch, ask, toast, useAction } from '../../ui/ui'
import { PasswordField } from '../../ui/rarer'
import { Icon } from '../../ui/icons'
import { NotNow } from '../../ui/waiting'
import type { Folder, Space } from './sapi'
import './publish.css'

export type PublicLink = Schemas['PublicLink']

// publishAllowed: the organisation lets this person publish to the web.
export function publishAllowed() {
  const s = currentBoot()?.sharing
  return !s?.noLinks && !s?.noPublish
}

// mayPublish mirrors the server's rule for the space itself: managers,
// and editors where members may share.
export function mayPublish(space: Space, level = space.level) {
  return publishAllowed() && (level === 'full' || (level === 'edit' && space.membersShare))
}

const date = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' })
export const linkURL = (l: PublicLink) => `${location.origin}${l.path}`
const kindName: Record<string, string> = { space: 'Whole space', wiki: 'Wiki', page: 'Page' }

export type Include = Schemas['Include']
type LinkParts = Schemas['LinkParts']

// The dialog's default for a whole space's link: news, no files, no
// tables (as the server's when none is sent).
const fresh = (): Include => ({ news: true, lists: [] })

// useParts is what a space's link may include: the space's own libraries
// and the tables its home shows (the server checks the choice again).
function useParts(space: number, on: boolean) {
  const [parts, setParts] = useState<LinkParts | null>(null)
  useEffect(() => {
    if (on) void api<LinkParts>('GET', `/spaces/${space}/public-link-parts`).then(setParts, () => {})
  }, [space, on])
  return parts
}

// IncludeSwitches are a whole space's link's parts, one switch each:
// pages and wiki (always), news, files (with the folder shared) and each
// table of the home.
function IncludeSwitches({ space, parts, value, onChange, busy }: {
  space: number; parts: LinkParts | null; value: Include; onChange: (next: Include) => void; busy?: boolean
}) {
  const libs = parts?.libraries ?? []
  // What may no longer be included (a table gone from the home, a library
  // with permissions of its own) is not sent back: the server refuses it.
  if (parts) value = { ...value, lists: value.lists?.filter((id) => parts.lists.some((l) => l.id === id)) ?? [],
    files: libs.some((l) => l.id === value.files?.libraryId) ? value.files : undefined }
  const lists = value.lists ?? []
  const firstLib = libs[0]?.id
  return (
    <fieldset className="pub-include">
      <legend>Include</legend>
      <IncludeRow name="Pages and wiki" checked disabled />
      <IncludeRow name="News" checked={value.news} disabled={busy} onChange={(news) => onChange({ ...value, news })} />
      {libs.length > 0 && (
        <IncludeRow name="Files" checked={!!value.files} disabled={busy}
          onChange={(on) => onChange({ ...value, files: on && firstLib ? { libraryId: firstLib, path: '/' } : undefined })} />
      )}
      {value.files && parts && <FolderPick space={space} libraries={libs} value={value.files} disabled={busy}
        onChange={(files) => onChange({ ...value, files })} />}
      {parts?.lists.map((l) => (
        <IncludeRow key={l.id} name={l.title} checked={lists.includes(l.id)} disabled={busy}
          onChange={(on) => onChange({ ...value, lists: on ? [...lists, l.id] : lists.filter((x) => x !== l.id) })} />
      ))}
    </fieldset>
  )
}

function IncludeRow({ name, checked, disabled, onChange }: { name: string; checked: boolean; disabled?: boolean; onChange?: (on: boolean) => void }) {
  return (
    <div className="pub-include-row">
      <span>{name}</span>
      <Switch label={name} checked={checked} disabled={disabled} onChange={(on) => onChange?.(on)} />
    </div>
  )
}

// FolderPick chooses the shared folder: a library of the space, then a
// folder in it, opened one level at a time; the folder shown is the one
// chosen.
function FolderPick({ space, libraries, value, onChange, disabled }: {
  space: number; libraries: LinkParts['libraries']; value: NonNullable<Include['files']>; onChange: (f: NonNullable<Include['files']>) => void; disabled?: boolean
}) {
  const [folders, setFolders] = useState<string[] | null>(null)
  useEffect(() => {
    let gone = false
    setFolders(null)
    api<Folder>('GET', `/spaces/${space}/libraries/${value.libraryId}?path=${encodeURIComponent(value.path)}`).then(
      (f) => !gone && setFolders(f.items.filter((d) => d.isDir).map((d) => d.name).sort((a, b) => a.localeCompare(b))),
      () => !gone && setFolders([]))
    return () => { gone = true }
  }, [space, value.libraryId, value.path])
  const names = value.path.split('/').filter(Boolean)
  const lib = libraries.find((l) => l.id === value.libraryId)
  const go = (path: string) => onChange({ libraryId: value.libraryId, path })
  return (
    <div className="pub-folder">
      {libraries.length > 1 && (
        <label className="pub-folder-lib"><span className="sr-only">Library</span>
          <select value={value.libraryId} disabled={disabled} onChange={(e) => onChange({ libraryId: Number(e.target.value), path: '/' })}>
            {libraries.map((l) => <option key={l.id} value={l.id}>{l.title}</option>)}
          </select>
        </label>
      )}
      <nav className="pub-folder-path" aria-label="Shared folder">
        <button type="button" disabled={disabled} onClick={() => go('/')} aria-current={names.length === 0 ? 'location' : undefined}>{lib?.title ?? 'Files'}</button>
        {names.map((n, i) => (
          <span key={i}><Icon name="chevron" size={14} />
            <button type="button" disabled={disabled} onClick={() => go('/' + names.slice(0, i + 1).join('/'))}
              aria-current={i === names.length - 1 ? 'location' : undefined}>{n}</button></span>
        ))}
      </nav>
      {folders && folders.length > 0 && (
        <ul className="pub-folder-list" aria-label="Folders">
          {folders.map((n) => (
            <li key={n}><button type="button" disabled={disabled} onClick={() => go(`${value.path.replace(/\/$/, '')}/${n}`)}>
              <Icon name="folder" size={18} /><span>{n}</span></button></li>
          ))}
        </ul>
      )}
    </div>
  )
}

// LinkRow is one link: its address to copy, what it shows, its password
// and end, and Take down.
export function LinkRow({ space, link, onGone, what }: { space: number; link: PublicLink; onGone: () => void; what?: boolean }) {
  const down = useAction(async () => {
    if (!(await ask('Anyone using this link loses access.', 'Take down'))) return
    await api('DELETE', `/spaces/${space}/public-links/${link.id}`)
    toast('Link taken down')
    onGone()
  })
  // A whole space's link's parts change at once; the server's answer is
  // what shows.
  const [include, setInclude] = useState<Include>(link.include ?? fresh())
  const parts = useParts(space, link.kind === 'space')
  const change = useAction(async (next: Include) => {
    setInclude(next)
    try {
      const l = await api<PublicLink>('PUT', `/spaces/${space}/public-links/${link.id}`, { include: next })
      setInclude(l.include)
    } catch (e) {
      setInclude(include)
      throw e
    }
  })
  return (
    <li className="pub-link">
      <div className="pub-link-head">
        {what && <span className="pub-link-what">{link.kind === 'page' ? link.title : kindName[link.kind]}</span>}
        {link.hasPassword && <Badge>Password</Badge>}
        {link.expiresAt && <Badge>Ends {date.format(new Date(link.expiresAt))}</Badge>}
        <span className="muted pub-link-by">{link.createdBy}</span>
        <IconButton icon="trash" label="Take down" onClick={() => void down.run()} />
      </div>
      <Copy value={linkURL(link)} label="Link" />
      {link.kind === 'space' && <IncludeSwitches space={space} parts={parts} value={include} busy={change.busy} onChange={(next) => void change.run(next)} />}
      <ErrorText error={down.error ?? change.error} />
    </li>
  )
}

// lastMoment is when a link ends: at the end of the chosen day, in the
// person's own zone, or at the server's limit of days when that is sooner
// (a minute less, for the way there).
export function lastMoment(day: string, days: number | undefined, now = Date.now()): string {
  const end = new Date(`${day}T23:59:59`).getTime()
  return new Date(days ? Math.min(end, now + days * 864e5 - 60_000) : end).toISOString()
}

// dayIn is the date so many days from now, as the person's calendar has it.
const dayIn = (days: number) => {
  const t = new Date(Date.now() + days * 864e5)
  return new Date(t.getTime() - t.getTimezoneOffset() * 60_000).toISOString().slice(0, 10)
}

// PublishDialog shows and makes the links of one thing: the space, its
// wiki, or a page (and its subpages).
export function PublishDialog({ space, kind, pageId, title, open, onClose }: {
  space: Space; kind: 'space' | 'wiki' | 'page'; pageId?: number; title: string; open: boolean; onClose: () => void
}) {
  const [links, setLinks] = useState<PublicLink[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [password, setPassword] = useState('')
  const [ends, setEnds] = useState('')
  const [include, setInclude] = useState<Include>(fresh)
  const parts = useParts(space.id, open && kind === 'space')
  const policy = currentBoot()?.sharing
  // It stays mounted from page to page: another's links are not shown under
  // this title, nor an answer that comes late.
  const what = `${kind} ${pageId}`
  const shown = useRef(what)
  shown.current = what
  const load = () => api<{ links: PublicLink[] }>('GET', `/spaces/${space.id}/public-links${kind === 'page' ? `?page=${pageId}` : ''}`).then((r) => {
    if (shown.current !== what) return
    setLinks(r.links.filter((l) => l.kind === kind && (kind !== 'page' || l.targetId === pageId)))
    setError(null)
  }, (e) => { if (shown.current === what) setError(e) })
  useEffect(() => {
    if (!open) return
    setLinks(null)
    setError(null)
    void load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, kind, pageId])
  const make = useAction(async () => {
    const expiresAt = ends ? lastMoment(ends, policy?.linkDays) : undefined
    await api<PublicLink>('POST', `/spaces/${space.id}/public-links`, { kind, pageId, password: password || undefined, expiresAt, include: kind === 'space' ? include : undefined })
    setPassword('')
    setEnds('')
    setInclude(fresh())
    toast('Published')
    await load()
  })
  const tomorrow = dayIn(1)
  const last = policy?.linkDays ? dayIn(policy.linkDays) : undefined
  return (
    <Dialog open={open} title={`Publish ${title}`} onClose={onClose}>
      <div className="stack">
        {error !== null && <NotNow error={error} retry={load} />}
        {links && links.length > 0 && (
          <ul className="pub-links" aria-label="Public links">
            {links.map((l) => <LinkRow key={l.id} space={space.id} link={l} onGone={() => void load()} />)}
          </ul>
        )}
        <form className="stack" onSubmit={(e: FormEvent) => { e.preventDefault(); void make.run() }}>
          <div className="field-row pub-new">
            <PasswordField label={policy?.linkPassword ? 'Password' : 'Password (optional)'} required={policy?.linkPassword} maxLength={200}
              autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} className="grow" />
            <Field label={last ? 'Ends' : 'Ends (optional)'} type="date" min={tomorrow} max={last} required={!!last} value={ends}
              onChange={(e) => setEnds(e.target.value)} className="grow" />
          </div>
          {kind === 'space' && <IncludeSwitches space={space.id} parts={parts} value={include} onChange={setInclude} />}
          <ErrorText error={make.error} />
          <div className="actions"><Button kind="primary" icon="globe" type="submit" busy={make.busy}>Create link</Button></div>
        </form>
      </div>
    </Dialog>
  )
}

// SpaceLinks is Settings' list of every public link of the space, with
// Publish for the space and its wiki.
export function SpaceLinks({ space }: { space: Space }) {
  const [links, setLinks] = useState<PublicLink[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [open, setOpen] = useState<'space' | 'wiki' | null>(null)
  const load = () => api<{ links: PublicLink[] }>('GET', `/spaces/${space.id}/public-links`).then((r) => { setLinks(r.links); setError(null) }, setError)
  useEffect(() => {
    void load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [space.id])
  if (!publishAllowed()) return null
  return (
    <section className="stack">
      <h3>Published to the web</h3>
      {error !== null && <NotNow error={error} retry={load} />}
      {links && links.length > 0 && (
        <ul className="pub-links" aria-label="Public links">
          {links.map((l) => <LinkRow key={l.id} space={space.id} link={l} what onGone={() => void load()} />)}
        </ul>
      )}
      <div className="actions pub-start">
        <Button type="button" icon="globe" onClick={() => setOpen('space')}>Publish space</Button>
        <Button type="button" icon="wiki" onClick={() => setOpen('wiki')}>Publish wiki</Button>
      </div>
      <PublishDialog space={space} kind={open ?? 'space'} title={open === 'wiki' ? 'wiki' : space.title} open={open !== null}
        onClose={() => { setOpen(null); void load() }} />
    </section>
  )
}
