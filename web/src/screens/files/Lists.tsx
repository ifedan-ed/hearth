// The other views of Files: recent, favourites, tags,
// trash and the activity feed. Clicking an item opens it where it lives;
// rows select as in the folder browser (ui/selection).
import { NavToggle } from '../../ui/layout'
import { useEffect, useMemo, useState } from 'react'
import { arraySource, NameLink, SelectBox, SelectionBar, useBarAtFoot, useSelection, type BarAction } from '../../ui/selection'
import { useData } from '../../lib/data'
import { on } from '../../lib/events'
import { ago, when } from '../../lib/format'
import { useRetryOnline } from '../../lib/online'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { useTitle } from '../../lib/title'
import { Icon } from '../../ui/icons'
import { useRows } from '../../ui/find'
import { ask, Button, Empty, ErrorText, IconButton, Loading, toast, useAction } from '../../ui/ui'
import { NotNow, Waiting } from '../../ui/waiting'
import { Feed } from './details/activity'
import { wordsOf } from '../../api/client'
import { downloadItems, filesApi, type Item } from './fapi'
import { useFileMenu } from './filemenu'
import { FileIcon } from './FileIcon'
import { iconOf, kindOf, parent, placeOf, routeOf, size } from './paths'
import { signature, usePlace } from './place'
import { SortHeads, sortItems, useSort } from './sorting'
import { stickyHead } from './sticky'
import '../../ui/shared.css'

// Head is a view's top row; onSelect puts the list's Select in it.
export function Head({ title, children, onSelect }: { title: string; children?: React.ReactNode; onSelect?: () => void }) {
  useTitle(title)
  return (
    <div className="files-head" data-ring-above ref={stickyHead}><NavToggle /><div className="crumbs"><span aria-current="page">{title}</span></div>
      {(children || onSelect) && <div className="files-tools">{children}{onSelect && <IconButton icon="select" label="Select" onClick={onSelect} />}</div>}
    </div>
  )
}

// folderName is the folder an item is in, as Home and the launcher name
// it ("Documents › Taxes", "Shared with you", "My files" at the top).
const folderName = placeOf

// FlatRows lists items from all over, each with the folder it is in.
// A row has Files' menu (filemenu.tsx), and reload reads the list again
// after its work. Selected items download together; in Favourites they can
// also leave the favourites at once. head draws what stands above the rows and is
// given the list's Select; the views' heads stay while selecting, with
// the bar under them. sorted is the name its sorting is kept under, with
// column heads; without it the rows come in the order given.
export function FlatRows({ title, items, empty, reload, favourites, sorted, head }: {
  title: string; items: Item[] | null; empty: string; reload: () => void; favourites?: boolean; sorted?: string; head?: (enter?: () => void) => React.ReactNode
}) {
  useUsable(items !== null)
  const menu = useFileMenu(reload, (it) => openRow(it))
  const { fix } = menu
  const { sort, by } = useSort(sorted ?? '')
  const all = useMemo(() => {
    if (!items) return null
    const now = fix(items)
    const mine = favourites ? now.filter((it) => it.favourite) : now
    return sorted ? sortItems(mine, sort.key, sort.asc) : mine
  }, [items, fix, favourites, sorted, sort])
  const pages = useRows(all, (it) => it.path, `Search ${title}`, { of: title })
  const { rows, found } = pages
  const source = useMemo(() => arraySource(found, (it) => it.id), [found])
  // Coming back from an item opened here (Back, an editor's back arrow)
  // puts the list where it was, the item focused (place.ts).
  const sig = useMemo(() => signature(rows.map((it) => it.id)), [rows])
  const place = usePlace({
    list: `view:${location.pathname}${pages.page > 1 ? `?page=${pages.page}` : ''}`, sig, ready: items !== null, version: rows,
    focus: (id) => {
      const i = found.findIndex((it) => it.id === id)
      if (i >= 0) sel.focusRow(i)
    },
  })
  const openRow = (it: Item) => {
    place.leave(it.id)
    navigate(routeOf(it.path))
  }
  const sel = useSelection({ source, version: found, paged: pages.paged, open: (i) => openRow(found[i]) })
  // While selecting on a computer the bar is what stays at the top (files.css, .bar-top).
  const barAtFoot = useBarAtFoot()
  const chosen = found.filter((it) => sel.keys.has(it.id))
  const actions: BarAction[] = [
    { label: 'Download', icon: 'download', run: () => { if (!downloadItems(chosen, title)) toast('A download holds 1,000 items at most') } },
    { label: 'Remove from favourites', icon: 'star', hidden: !favourites, run: async () => {
      try {
        await Promise.all(chosen.map((c) => filesApi.favourite(c.path, false)))
        sel.clear()
      } catch (e) {
        toast(wordsOf(e))
      }
      reload()
    } },
  ]
  return (
    <div className={`flat-rows${sel.selecting && !barAtFoot ? ' bar-top' : ''}`} onKeyDown={sel.onKeyDown}>
      {head?.(rows.length ? sel.enter : undefined)}
      {items === null ? <Loading /> : !all?.length ? <Empty icon="file" text={empty} /> : (
        <>
          {pages.find}
          <SelectionBar sel={sel} actions={actions} label="Selection" />
          <div className="flist" role="grid" aria-label={title} {...sel.listProps} onKeyDown={undefined}>
            {sorted && !(sel.selecting && !barAtFoot) && (
              <div className="frow head" role="row"><span /><SortHeads sort={sort} by={(key) => { by(key); pages.go(1, true) }} /></div>
            )}
            {rows.map((it, k) => { const i = pages.paged.first + k; return (
              <div key={it.id} role="row" {...sel.rowProps(i)} data-place={it.id} className="frow flat-row" onClick={() => openRow(it)}
                onContextMenu={(e) => { e.preventDefault(); menu.ask({ file: it, at: { x: e.clientX, y: e.clientY }, from: e.currentTarget }) }}>
                <span className={`ficon sel-slot ${kindOf(it.mime, it.isDir)}`} role="gridcell"><FileIcon item={it} /><SelectBox sel={sel} i={i} label={it.name} /></span>
                <span className="fname" role="gridcell" style={{ flexDirection: 'column', alignItems: 'flex-start', gap: 0 }}>
                  <NameLink href={routeOf(it.path)} open={() => openRow(it)}>{it.name}</NameLink>
                  <span className="flat-path">{folderName(it.path)}</span>
                </span>
                <span className="fmeta c-size" role="gridcell">{it.isDir && !sorted ? '' : size(it.size)}</span>
                <span className="fmeta c-date" role="gridcell" title={when(it.mtime)}>{ago(it.mtime)}</span>
                <span className="c-fav" role="gridcell">{it.favourite && <Icon name="star" size={18} filled />}</span>
                <IconButton icon="more" label={`Actions for ${it.name}`} tabIndex={-1} className="icon-btn c-more" onClick={(e) => {
                  e.stopPropagation()
                  menu.ask({ file: it, at: { x: e.clientX, y: e.clientY }, from: e.currentTarget.parentElement })
                }} />
              </div>
            ) })}
          </div>
          {pages.pager}
        </>
      )}
      {menu.element}
    </div>
  )
}

// FlatList is a whole view of such items: its top row with Select, what
// stands above (Tags' chips), the rows.
// error is why items never came: said in their place.
function FlatList({ title, items, empty, reload, favourites, sorted, above, error }: { title: string; items: Item[] | null; empty: string; reload: () => Promise<unknown>; favourites?: boolean; sorted?: string; above?: React.ReactNode; error?: unknown }) {
  if (error && !items) return <div className="files-main"><Head title={title} />{above}<NotNow error={error} retry={reload} /></div>
  return (
    <div className="files-main">
      <FlatRows title={title} items={items} empty={empty} reload={reload} favourites={favourites} sorted={sorted} head={(enter) => <><Head title={title} onSelect={enter} />{above}</>} />
    </div>
  )
}

export function Recent() {
  const { data, error, reload } = useData(() => filesApi.recent())
  useRetryOnline(error, reload)
  return <FlatList title="Recent" error={error} items={data?.items ?? null} empty="No recent files" reload={reload} />
}

export function Favourites() {
  const { data, error, reload } = useData(() => filesApi.favourites())
  useRetryOnline(error, reload)
  return <FlatList title="Favourites" error={error} items={data?.items ?? null} empty="No favourites" favourites sorted="hearth-favourites" reload={reload} />
}

export function Tags({ id }: { id?: number }) {
  const tags = useData(() => filesApi.tags())
  // of: one tag's files are never shown as another's.
  const files = useData(async () => (id ? { of: id, ...(await filesApi.tagged(id)) } : null), [id])
  useRetryOnline(tags.error, tags.reload)
  useRetryOnline(files.error, files.reload)
  useUsable(tags.data !== null)
  const tag = tags.data?.tags.find((t) => t.id === id)
  const chips = (
    <>
      {!tags.data ? <Waiting error={tags.error} retry={tags.reload} /> : tags.data.tags.length === 0 ? <Empty icon="tag" text="No tags" /> : (
        <div className="chips">
          {tags.data.tags.map((t) => (
            <Link key={t.id} href={`/files/tags/${t.id}`} className="chip" style={{ padding: '4px 12px', background: t.id === id ? 'var(--accent-soft)' : undefined }}>
              {t.name} <span className="muted">{t.files}</span>
            </Link>
          ))}
        </div>
      )}
    </>
  )
  if (id) return <FlatList title={tag ? tag.name : 'Tags'} above={chips} error={files.error} items={files.data?.of === id ? files.data?.items ?? null : null} empty="No files with this tag" sorted="hearth-tags"
    reload={() => Promise.all([files.reload(), tags.reload()])} />
  return <div className="files-main"><Head title="Tags" />{chips}</div>
}

export function Trash() {
  const { data, error, reload } = useData(() => filesApi.trash())
  useRetryOnline(error, reload)
  // Live, as a folder is: what is deleted while the trash is open (in
  // another tab, or a delete still finishing when it was opened) comes in
  // (a burst of changes, one reload).
  useEffect(() => {
    let t: ReturnType<typeof setTimeout> | undefined
    const off = on('files', () => {
      clearTimeout(t)
      t = setTimeout(() => void reload(), 300)
    })
    return () => {
      off()
      clearTimeout(t)
    }
  }, [reload])
  const act = useAction(async (fn: () => Promise<unknown>, done: string) => {
    try {
      await fn()
      toast(done)
    } finally {
      await reload()
    }
  })
  useUsable(data !== null)
  const items = data?.items ?? null
  const pages = useRows(items, (t) => `${t.originalPath} ${t.name}`, 'Search Trash')
  const { rows, found } = pages
  const source = useMemo(() => arraySource(found, (t) => t.id), [found])
  // Nothing in the trash opens: a click on a row selects it.
  const sel = useSelection({ source, version: found, paged: pages.paged })
  const barAtFoot = useBarAtFoot()
  const chosen = found.filter((t) => sel.keys.has(t.id))
  const many = (what: string) => (chosen.length === 1 ? chosen[0].name : `${chosen.length} items`) + ' ' + what
  // One that fails keeps none of the others; it stays chosen.
  const each = async (fn: (id: number) => Promise<unknown>) => {
    const failed: unknown[] = []
    for (const t of chosen) await fn(t.id).catch((e) => failed.push(e))
    if (failed.length) throw failed[0]
    sel.clear()
  }
  const actions: BarAction[] = [
    { label: 'Restore', icon: 'restore', run: () => act.run(() => each(filesApi.restore), many('restored')) },
    { label: 'Delete for good', icon: 'trash', danger: true, run: async () => {
      if (await ask(`Delete ${chosen.length === 1 ? chosen[0].name : `${chosen.length} items`} for good?`, 'Delete')) {
        await act.run(() => each(filesApi.purge), many('deleted'))
      }
    } },
  ]
  return (
    <div className={`files-main${sel.selecting && !barAtFoot ? ' bar-top' : ''}`} onKeyDown={sel.onKeyDown}>
      <Head title="Trash" onSelect={rows.length ? sel.enter : undefined}>
        {items && items.length > 0 && <Button kind="danger" icon="trash" onClick={async () => {
          if (await ask('Delete everything in the trash for good?', 'Empty trash')) await act.run(() => filesApi.emptyTrash(), 'Trash emptied')
        }}>Empty trash</Button>}
      </Head>
      <ErrorText error={act.error ?? (items && error)} />
      {items === null ? <Waiting error={error} retry={reload} /> : items.length === 0 ? <Empty icon="trash" text="The trash is empty" /> : (
        <>
          {pages.find}
          <SelectionBar sel={sel} actions={actions} label="Selection" />
          <div className="flist" role="grid" aria-label="Trash" {...sel.listProps} onKeyDown={undefined}>
            {rows.map((t, k) => { const i = pages.paged.first + k; return (
              <div key={t.id} role="row" {...sel.rowProps(i)} className="frow trash-row" onClick={() => sel.toggle(i)}>
                <span className={`ficon sel-slot ${kindOf(t.mime, t.isDir)}`} role="gridcell"><Icon name={iconOf(t.mime, t.isDir)} /><SelectBox sel={sel} i={i} label={t.name} /></span>
                <span className="fname" role="gridcell" style={{ flexDirection: 'column', alignItems: 'flex-start', gap: 0 }}>
                  <span className="row" style={{ gap: 8 }}>{t.name}{t.virus && <span className="badge badge-warn virus-mark"><Icon name="alert" size={14} />Virus found</span>}</span>
                  <span className="flat-path">{parent(t.originalPath)}</span>
                </span>
                <span className="fmeta c-size" role="gridcell">{size(t.size)}</span>
                <span className="fmeta c-date" role="gridcell" title={when(t.deletedAt)}>{ago(t.deletedAt)}</span>
                <IconButton icon="restore" label={`Restore ${t.name}`} tabIndex={-1} onClick={(e) => { e.stopPropagation(); act.run(() => filesApi.restore(t.id), `${t.name} restored`) }} />
                <IconButton icon="x" label={`Delete ${t.name} for good`} tabIndex={-1} onClick={async (e) => {
                  e.stopPropagation()
                  if (await ask(`Delete ${t.name} for good?`, 'Delete')) await act.run(() => filesApi.purge(t.id), `${t.name} deleted`)
                }} />
              </div>
            ) })}
          </div>
          {pages.pager}
        </>
      )}
    </div>
  )
}

export function Activity() {
  const [ready, setReady] = useState(false)
  useUsable(ready)
  useEffect(() => setReady(true), [])
  return <div className="files-main"><Head title="Activity" /><div className="files-feed"><Feed all /></div></div>
}
