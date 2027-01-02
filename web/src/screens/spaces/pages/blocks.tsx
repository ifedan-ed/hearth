// A page's blocks (SharePoint's web parts): how each kind is drawn, and
// its settings in the page editor. Blocks that show other data (a library,
// a list, news, events) ask for it themselves, so a page's first answer
// stays one request and the rest arrive in parallel.
import { lazy, Suspense, useEffect, useRef, useState, type ReactNode } from 'react'
import { api, ApiError, type Schemas } from '../../../api/client'
import { currentBoot, offered } from '../../../lib/boot'
import { useData } from '../../../lib/data'
import { Link } from '../../../lib/router'
import { Icon, type IconName } from '../../../ui/icons'
import { Avatar, Button, Field, IconButton, toast } from '../../../ui/ui'
import { uniqueName } from '../../files/names'
import { NewsCards } from '../news'
import { docHref, libraryHref, listHref, previewURL, uploadDoc, type Block, type Folder, type ListPage, type NewsItem } from '../sapi'
import type { SpaceCtx } from '../SpacesScreen'
import { Markdown } from '../../../ui/markdown'
import { NotNow, refused, steady } from '../steady'
import '../../../ui/shared.css'

const ImmichPicker = lazy(() => import('../../immich/Picker').then((m) => ({ default: m.ImmichPicker })))

// The kinds of block, as the "Add a block" menu offers them.
export const blockKinds: { kind: Block['kind']; name: string; icon: IconName }[] = [
  { kind: 'text', name: 'Text', icon: 'text' },
  { kind: 'image', name: 'Image', icon: 'picture' },
  { kind: 'links', name: 'Quick links', icon: 'link' },
  { kind: 'news', name: 'News', icon: 'news' },
  { kind: 'library', name: 'Document library', icon: 'library' },
  { kind: 'list', name: 'List', icon: 'table' },
  { kind: 'events', name: 'Events', icon: 'calendar' },
  { kind: 'people', name: 'People', icon: 'people' },
  { kind: 'embed', name: 'Embed', icon: 'embed' },
  { kind: 'form', name: 'Form', icon: 'forms' },
  { kind: 'divider', name: 'Divider', icon: 'divider' },
]

export const blockName = (kind: Block['kind']) => blockKinds.find((k) => k.kind === kind)?.name ?? kind

// newBlock is a fresh block of a kind with its usual settings.
export function newBlock(kind: Block['kind'], ctx: SpaceCtx): Block {
  const id = 'b' + Math.random().toString(36).slice(2, 10)
  const lib = ctx.contents.libraries[0]?.id
  switch (kind) {
    case 'text':
      return { id, kind, span: 3, text: '' }
    case 'news':
      return { id, kind, span: 3, title: 'News', scope: 'space', limit: 4 }
    case 'links':
      return { id, kind, span: 1, title: 'Quick links', links: [] }
    case 'library':
      return { id, kind, span: 3, title: 'Documents', libraryId: lib, limit: 5 }
    case 'list':
      return { id, kind, span: 3, listId: ctx.contents.lists[0]?.id, limit: 5 }
    case 'image':
      return { id, kind, span: 2, libraryId: lib, path: '' }
    case 'events':
      return { id, kind, span: 1, title: 'Events', days: 30, limit: 5 }
    case 'embed':
      return { id, kind, span: 3, url: '', height: 400 }
    case 'people':
      return { id, kind, span: 1, title: 'People', userIds: [], names: [] }
    case 'form':
      return { id, kind, span: 3, formToken: '' }
  }
  return { id, kind, span: 3 }
}

// BlockView draws one block for readers (and as the editor's preview).
export function BlockView({ block, ctx }: { block: Block; ctx: SpaceCtx }) {
  const titled = (body: ReactNode) => (
    <section className="blk-section" aria-label={block.title || blockName(block.kind)}>
      {block.title && <h3 className="blk-title">{block.title}</h3>}
      {body}
    </section>
  )
  switch (block.kind) {
    case 'text':
      return <Markdown text={block.text ?? ''} />
    case 'divider':
      return <hr className="blk-divider" />
    case 'image':
      return <ImageBlock block={block} ctx={ctx} />
    case 'links':
      return titled(
        <ul className="blk-links">
          {(block.links ?? []).map((l, i) => (
            <li key={i}><Link href={l.url} {...(/^https?:/.test(l.url) ? { target: '_blank', rel: 'noopener noreferrer' } : {})}><Icon name="link" size={18} />{l.title}</Link></li>
          ))}
        </ul>,
      )
    case 'embed':
      return titled(
        block.url ? <iframe className="blk-embed" src={block.url} height={block.height || 400} title={block.title || 'Embedded page'}
          sandbox="allow-scripts allow-same-origin allow-popups" loading="lazy" referrerPolicy="no-referrer" /> : null,
      )
    case 'news':
      return titled(<NewsBlock block={block} ctx={ctx} />)
    case 'library':
      return titled(<LibraryBlock block={block} ctx={ctx} />)
    case 'list':
      return titled(<ListBlock block={block} ctx={ctx} />)
    case 'people':
      return titled(
        <ul className="blk-people">
          {(block.userIds ?? []).map((id, i) => {
            const name = block.names?.[i] ?? `#${id}`
            return <li key={id}><Avatar name={name} size={36} /><span>{name}</span></li>
          })}
        </ul>,
      )
    case 'events':
      return titled(<EventsBlock block={block} />)
    case 'form':
      return titled(block.formToken && offered('forms') ? <FormBlock token={block.formToken} title={block.title || 'Form'} /> : null)
  }
  return null
}

// FormBlock is a form's own page in a frame (/p/f/<token>?embed=1), so
// the form's sharing decides who may answer it here, as anywhere: a
// reader it is not for reads why. The page tells its height (fill.js),
// only to Hearth's own address, and the frame takes it: no scroll inside
// the page's scroll.
function FormBlock({ token, title }: { token: string; title: string }) {
  const frame = useRef<HTMLIFrameElement>(null)
  const [height, setHeight] = useState(480)
  useEffect(() => {
    const told = (e: MessageEvent) => {
      if (e.origin !== location.origin || e.source !== frame.current?.contentWindow) return
      const d = e.data as { hearthForm?: string; height?: number }
      if (d?.hearthForm === 'height' && typeof d.height === 'number') setHeight(Math.max(160, Math.min(20000, Math.ceil(d.height))))
    }
    window.addEventListener('message', told)
    return () => window.removeEventListener('message', told)
  }, [])
  return <iframe ref={frame} className="blk-form" src={`/p/f/${encodeURIComponent(token)}?embed=1`} height={height} title={title} loading="lazy" />
}

function ImageBlock({ block, ctx }: { block: Block; ctx: SpaceCtx }) {
  if (!block.libraryId || !block.path) return null
  return (
    <figure className="blk-image">
      <Link href={docHref(ctx.space.slug, block.libraryId, block.path)}>
        <img src={previewURL(ctx.space.id, block.libraryId, block.path, 1024)} alt={block.alt ?? ''} loading="lazy" />
      </Link>
      {block.caption && <figcaption>{block.caption}</figcaption>}
    </figure>
  )
}

function NewsBlock({ block, ctx }: { block: Block; ctx: SpaceCtx }) {
  const { data, error, reload } = useData(() => api<{ news: NewsItem[] }>('GET', `/spaces/news?scope=${block.scope || 'space'}&space=${ctx.space.id}&limit=${block.limit || 4}`), [block.scope, block.limit],
    `spaces:news-block:${ctx.space.id}:${block.scope}:${block.limit}`)
  if (!data) return error ? <NotNow error={error} retry={reload} /> : <div className="blk-loading" />
  if (data.news.length === 0) return <p className="muted">No news yet</p>
  return <NewsCards news={data.news} showSpace={block.scope !== 'space'} />
}

const day = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' })

function LibraryBlock({ block, ctx }: { block: Block; ctx: SpaceCtx }) {
  const path = block.path || '/'
  const { data, error, reload } = useData(() => steady(() => api<Folder>('GET', `/spaces/${ctx.space.id}/libraries/${block.libraryId}?path=${encodeURIComponent(path)}&limit=${block.limit || 5}${block.viewId ? `&view=${block.viewId}` : ''}`)),
    [block.libraryId, path, block.limit, block.viewId], `spaces:library-block:${block.libraryId}:${block.viewId}:${block.limit}:${path}`)
  if (error && !refused(error)) return <NotNow retry={reload} />
  if (error) return <p className="muted">Not available</p>
  if (!data) return <div className="blk-loading" />
  const slug = ctx.space.slug
  return (
    <>
      <ul className="blk-rows">
        {data.items.map((d) => {
          const href = d.isDir ? libraryHref(slug, data.library.id, d.path) : docHref(slug, data.library.id, d.path, d.id)
          return (
            <li key={d.id}>
              <Link href={href}><Icon name={d.isDir ? 'folder' : 'file'} size={18} /><span className="blk-row-name">{d.name}</span></Link>
              <span className="muted">{day.format(new Date(d.mtime))}</span>
            </li>
          )
        })}
        {data.items.length === 0 && <li className="muted">Empty</li>}
      </ul>
      <Link href={libraryHref(slug, data.library.id, path)} className="blk-more">See all</Link>
    </>
  )
}

function ListBlock({ block, ctx }: { block: Block; ctx: SpaceCtx }) {
  const { data, error, reload } = useData(() => steady(() => api<ListPage>('GET', `/spaces/${ctx.space.id}/lists/${block.listId}?limit=${block.limit || 5}${block.viewId ? `&view=${block.viewId}` : ''}`)),
    [block.listId, block.limit, block.viewId], `spaces:list-block:${block.listId}:${block.viewId}:${block.limit}`)
  if (error && !refused(error)) return <NotNow retry={reload} />
  if (error) return <p className="muted">Not available</p>
  if (!data) return <div className="blk-loading" />
  const slug = ctx.space.slug
  // The date a row is about (an event's start, a task's due date): the
  // list's first date column, else when the row last changed.
  const dated = data.columns.find((c) => c.kind === 'date' || c.kind === 'datetime')?.key
  const dateOf = (it: (typeof data.items)[number]) => {
    const v = dated ? it.data[dated] : undefined
    // A day alone is the reader's own, not midnight in UTC.
    return new Date(typeof v === 'string' && v ? (v.length === 10 ? `${v}T00:00:00` : v) : it.modified)
  }
  return (
    <>
      {!block.title && <h3 className="blk-title">{data.list.title}</h3>}
      <ul className="blk-rows">
        {data.items.map((it) => (
          <li key={it.id}>
            <Link href={`${listHref(slug, data.list.id)}?item=${it.id}`}><Icon name="table" size={18} /><span className="blk-row-name">{String(it.data.title ?? `#${it.id}`)}</span></Link>
            <span className="muted">{day.format(dateOf(it))}</span>
          </li>
        ))}
        {data.items.length === 0 && <li className="muted">Empty</li>}
      </ul>
      <Link href={listHref(slug, data.list.id)} className="blk-more">See all</Link>
    </>
  )
}

const when = new Intl.DateTimeFormat(undefined, { weekday: 'short', day: 'numeric', month: 'short', hour: 'numeric', minute: '2-digit' })

function EventsBlock({ block }: { block: Block }) {
  const { data, error } = useData(() => {
    const from = new Date()
    const to = new Date(from.getTime() + (block.days || 30) * 86_400_000)
    return api<Schemas['ViewsOutputBody']>('GET', `/pim/events?from=${encodeURIComponent(from.toISOString())}&to=${encodeURIComponent(to.toISOString())}&calendars=${block.calendarId}`)
  }, [block.calendarId, block.days], `events-block:${block.calendarId}:${block.days}`)
  if (error) return <p className="muted">Calendar not available</p>
  if (!data) return <div className="blk-loading" />
  const list = (data.events ?? []).filter((e) => e.calendarId === block.calendarId).sort((a, b) => a.start.localeCompare(b.start)).slice(0, block.limit || 5)
  if (list.length === 0) return <p className="muted">No upcoming events</p>
  return (
    <ul className="blk-events">
      {list.map((e) => {
        const start = new Date(e.allDay && e.day ? `${e.day}T00:00:00` : e.start)
        return (
          <li key={`${e.uri}:${e.recurrenceId ?? ''}`}>
            <span className="blk-event-date" aria-hidden><b>{start.getDate()}</b>{start.toLocaleString(undefined, { month: 'short' })}</span>
            <span className="blk-event-text"><Link href={`/calendar/day/${e.day ?? start.toLocaleDateString('sv')}`}>{e.title || '(no title)'}</Link>
              <span className="muted">{e.allDay ? day.format(start) : when.format(start)}{e.location ? ` · ${e.location}` : ''}</span></span>
          </li>
        )
      })}
    </ul>
  )
}

// BlockSettings edits a block's own settings in the page editor.
export function BlockSettings({ block, ctx, onChange }: { block: Block; ctx: SpaceCtx; onChange: (b: Block) => void }) {
  const set = (patch: Partial<Block>) => onChange({ ...block, ...patch })
  const limit = <Field label="How many" type="number" min={1} max={50} placeholder="5" value={block.limit || ''} onChange={(e) => set({ limit: Number(e.target.value) || undefined })} />
  const title = <Field label="Heading" maxLength={200} value={block.title ?? ''} onChange={(e) => set({ title: e.target.value })} />
  const libs = ctx.contents.libraries
  switch (block.kind) {
    case 'text':
      return (
        <div className="field">
          <label htmlFor={`t-${block.id}`}>Text</label>
          <textarea id={`t-${block.id}`} className="space-textarea mono" rows={12} value={block.text ?? ''} onChange={(e) => set({ text: e.target.value })} />
        </div>
      )
    case 'divider':
      return null
    case 'image':
      return (
        <>
          <LibrarySelect libs={libs} value={block.libraryId} onChange={(libraryId) => set({ libraryId, path: '' })} />
          {block.libraryId && <PicturePicker ctx={ctx} lib={block.libraryId} value={block.path ?? ''} onChange={(path) => set({ path })} />}
          <Field label="Alternative text" maxLength={300} value={block.alt ?? ''} onChange={(e) => set({ alt: e.target.value })} />
          <Field label="Caption" maxLength={500} value={block.caption ?? ''} onChange={(e) => set({ caption: e.target.value })} />
        </>
      )
    case 'links':
      return (
        <>
          {title}
          {(block.links ?? []).map((l, i) => (
            <div className="blk-link-edit" key={i}>
              <input aria-label={`Link ${i + 1} title`} placeholder="Title" value={l.title} onChange={(e) => set({ links: (block.links ?? []).map((x, j) => j === i ? { ...x, title: e.target.value } : x) })} />
              <input aria-label={`Link ${i + 1} address`} placeholder="https:// or /files" value={l.url} onChange={(e) => set({ links: (block.links ?? []).map((x, j) => j === i ? { ...x, url: e.target.value } : x) })} />
              <IconButton icon="x" label={`Remove link ${i + 1}`} type="button" onClick={() => set({ links: (block.links ?? []).filter((_, j) => j !== i) })} />
            </div>
          ))}
          <div><Button type="button" kind="ghost" icon="plus" onClick={() => set({ links: [...(block.links ?? []), { title: '', url: '' }] })}>Add link</Button></div>
        </>
      )
    case 'embed':
      return (
        <>
          {title}
          <Field label="Address" type="url" placeholder="https://" value={block.url ?? ''} onChange={(e) => set({ url: e.target.value })} />
          <Field label="Height (pixels)" type="number" min={100} max={2000} placeholder="400" value={block.height || ''} onChange={(e) => set({ height: Number(e.target.value) || undefined })} />
        </>
      )
    case 'news':
      return (
        <>
          {title}
          <div className="field">
            <label htmlFor={`s-${block.id}`}>News from</label>
            <select id={`s-${block.id}`} value={block.scope || 'space'} onChange={(e) => set({ scope: e.target.value as Block['scope'] })}>
              <option value="space">This space</option><option value="hub">This hub</option><option value="all">All spaces</option>
            </select>
          </div>
          {limit}
        </>
      )
    case 'library':
      return (
        <>
          {title}
          <LibrarySelect libs={libs} value={block.libraryId} onChange={(libraryId) => set({ libraryId })} />
          {limit}
        </>
      )
    case 'list':
      return (
        <>
          {title}
          <div className="field">
            <label htmlFor={`l-${block.id}`}>List</label>
            <select id={`l-${block.id}`} value={block.listId ?? ''} onChange={(e) => set({ listId: Number(e.target.value), viewId: undefined })}>
              <option value="" disabled>Pick a list</option>
              {ctx.contents.lists.map((l) => <option key={l.id} value={l.id}>{l.title}</option>)}
            </select>
          </div>
          {limit}
        </>
      )
    case 'people':
      return (
        <>
          {title}
          <PeoplePicker block={block} onChange={(userIds, names) => set({ userIds, names })} />
        </>
      )
    case 'form':
      return (
        <>
          {title}
          <FormSelect value={block.formToken ?? ''} onChange={(formToken) => set({ formToken })} />
        </>
      )
    case 'events':
      return (
        <>
          {title}
          <CalendarSelect value={block.calendarId} onChange={(calendarId) => set({ calendarId })} />
          <Field label="Days ahead" type="number" min={1} max={365} placeholder="30" value={block.days || ''} onChange={(e) => set({ days: Number(e.target.value) || undefined })} />
          {limit}
        </>
      )
  }
  return null
}

function LibrarySelect({ libs, value, onChange }: { libs: { id: number; title: string }[]; value?: number; onChange: (id: number) => void }) {
  return (
    <div className="field">
      <label htmlFor="blk-lib">Library</label>
      <select id="blk-lib" value={value ?? ''} onChange={(e) => onChange(Number(e.target.value))}>
        <option value="" disabled>Pick a library</option>
        {libs.map((l) => <option key={l.id} value={l.id}>{l.title}</option>)}
      </select>
    </div>
  )
}

// PicturePicker lists the pictures at the top of a library; with Immich
// connected, a photo from there is put in the library and chosen.
function PicturePicker({ ctx, lib, value, onChange }: { ctx: SpaceCtx; lib: number; value: string; onChange: (p: string) => void }) {
  const { data, error, reload } = useData(() => api<Folder>('GET', `/spaces/${ctx.space.id}/libraries/${lib}?path=/`), [lib])
  const [immich, setImmich] = useState(false)
  const pics = (data?.items ?? []).filter((d) => !d.isDir && d.mime.startsWith('image/'))
  const fromImmich = async (f: File) => {
    setImmich(false)
    try {
      const taken = new Set((data?.items ?? []).map((d) => d.name))
      const doc = await uploadDoc(ctx.space.id, lib, '/' + uniqueName(f.name, taken), f)
      reload()
      onChange(doc.path)
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Not added')
    }
  }
  if (!data && error) return <NotNow error={error} retry={reload} />
  return (
    <div className="field">
      <label htmlFor="blk-pic">Picture</label>
      <div className="row blk-pic-row">
        <select id="blk-pic" value={value} onChange={(e) => onChange(e.target.value)}>
          <option value="" disabled>{pics.length ? 'Pick a picture' : 'No pictures in this library'}</option>
          {pics.map((d) => <option key={d.id} value={d.path}>{d.name}</option>)}
        </select>
        {currentBoot()?.immich && <Button type="button" icon="photos" onClick={() => setImmich(true)}>From Immich</Button>}
      </div>
      {immich && <Suspense fallback={null}><ImmichPicker multiple={false} onClose={() => setImmich(false)} onPick={(files) => void fromImmich(files[0])} /></Suspense>}
    </div>
  )
}

// FormSelect lists one's forms (those whose tables one may edit) by
// their addresses; who may answer stays the form's own setting.
function FormSelect({ value, onChange }: { value: string; onChange: (token: string) => void }) {
  const { data, error, reload } = useData(() => api<Schemas['FormsList']>('GET', '/forms'))
  if (!data && error) return <NotNow error={error} retry={reload} />
  const forms = (data?.forms ?? []).map((f) => ({ title: f.title, token: f.address.slice(f.address.lastIndexOf('/') + 1) }))
  return (
    <div className="field">
      <label htmlFor="blk-form">Form</label>
      <select id="blk-form" value={value} onChange={(e) => onChange(e.target.value)}>
        <option value="" disabled>{data && forms.length === 0 ? 'No forms yet' : 'Pick a form'}</option>
        {forms.map((f) => <option key={f.token} value={f.token}>{f.title}</option>)}
      </select>
    </div>
  )
}

// CalendarSelect lists the calendars one can see (the team's shared ones
// among them); readers of the page see its events only if they can too.
function CalendarSelect({ value, onChange }: { value?: number; onChange: (id: number) => void }) {
  const { data, error, reload } = useData(() => api<Schemas['CollectionsOutputBody']>('GET', '/pim/collections?kind=calendar'))
  if (!data && error) return <NotNow error={error} retry={reload} />
  return (
    <div className="field">
      <label htmlFor="blk-cal">Calendar</label>
      <select id="blk-cal" value={value ?? ''} onChange={(e) => onChange(Number(e.target.value))}>
        <option value="" disabled>Pick a calendar</option>
        {(data?.collections ?? []).map((c) => <option key={c.id} value={c.id}>{c.name}{c.owned ? '' : ` (${c.owner})`}</option>)}
      </select>
    </div>
  )
}

// PeoplePicker finds people by name and keeps their ids and names.
function PeoplePicker({ block, onChange }: { block: Block; onChange: (ids: number[], names: string[]) => void }) {
  const ids = block.userIds ?? []
  const names = block.names ?? []
  const [q, setQ] = useState('')
  const [found, setFound] = useState<Schemas['Person'][]>([])
  useEffect(() => {
    if (!q.trim()) {
      setFound([])
      return
    }
    let old = false
    const t = setTimeout(() => api<Schemas['PeopleOutputBody']>('GET', `/people?q=${encodeURIComponent(q)}`).then((r) => old || setFound(r.people ?? []), () => old || setFound([])), 200)
    return () => {
      old = true
      clearTimeout(t)
    }
  }, [q])
  return (
    <div className="field">
      <label htmlFor={`p-${block.id}`}>People</label>
      {ids.length > 0 && (
        <div className="chips">
          {ids.map((id, i) => (
            <span key={id} className="chip">{names[i]}<IconButton icon="x" label={`Remove ${names[i]}`} type="button"
              onClick={() => onChange(ids.filter((_, j) => j !== i), names.filter((_, j) => j !== i))} /></span>
          ))}
        </div>
      )}
      <input id={`p-${block.id}`} value={q} placeholder="Find a person" autoComplete="off" onChange={(e) => setQ(e.target.value)} />
      {found.length > 0 && (
        <ul className="space-picks" aria-label="People found">
          {found.filter((p) => !ids.includes(p.id)).map((p) => (
            <li key={p.id}><button type="button" onClick={() => { onChange([...ids, p.id], [...names, p.displayName || p.username]); setQ('') }}>{p.displayName || p.username}</button></li>
          ))}
        </ul>
      )}
    </div>
  )
}
