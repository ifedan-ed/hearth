// An end-to-end encrypted folder: the server lists random names and sealed
// bytes; this view opens the folder's signed metadata on the device and
// shows the real names, uploads by sealing first, downloads by opening
// after, and renames and deletes through the metadata. Loaded only when
// such a folder is opened (with the encryption worker behind it).
import { lazy, Suspense, useCallback, useEffect, useRef, useState, type MouseEvent } from 'react'
import { ApiError } from '../../api/client'
import { createFolder, decrypt, forget, mkdir, openFolder, rename, upload, type Entry, type Folder, type Identity } from '../../crypt/e2ee'
import { E2EE_LIMITS } from '../../crypt/Folder'
import { KeysGate, NotReviewed } from '../../crypt/Keys'
import type { LinkItem } from '../../crypt/LinksDialog'
import { currentBoot } from '../../lib/boot'
import { ago, when } from '../../lib/format'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { NavToggle } from '../../ui/layout'
import { ask, Button, Dialog, Empty, ErrorText, IconButton, Loading, toast } from '../../ui/ui'
import { can, filesApi, P, type Item } from './fapi'
import { DocumentView, isPDF } from './DocumentView'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { NameLink } from '../../ui/selection'
import { NameDialog } from './parts'
import { crumbs, kindOf, routeOf, size } from './paths'
import { uploadFile } from './upload'
import '../../crypt/crypt.css'

type Row = { name: string; entry: Entry | null; item: Item }

// The links dialog (end-to-end public links) loads when first opened.
const LinksDialog = lazy(() => import('../../crypt/LinksDialog'))

export default function E2EEBrowser({ dir, folder, items, reload }: { dir: string; folder: Item; items: Item[]; reload: () => void }) {
  return (
    <div className="files-main">
      <KeysGate why="This folder is end-to-end encrypted. Unlock your keys to open it.">
        {(me) => <Opened dir={dir} folder={folder} items={items} reload={reload} me={me} />}
      </KeysGate>
    </div>
  )
}

function Opened({ dir, folder, items, reload, me }: { dir: string; folder: Item; items: Item[]; reload: () => void; me: Identity }) {
  const [f, setF] = useState<Folder | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState<string | null>(null)
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; row: Row } | null>(null)
  const [dialog, setDialog] = useState<null | { kind: 'mkdir' } | { kind: 'rename'; row: Row }>(null)
  const [viewing, setViewing] = useState<{ name: string; url: string } | null>(null)
  const [linking, setLinking] = useState<LinkItem | null>(null)
  const input = useRef<HTMLInputElement>(null)
  const root = folder.crypt?.root || dir

  const load = useCallback(async () => {
    try {
      setF(await openFolder(dir))
      setError(null)
    } catch (e) {
      setError(e)
    }
  }, [dir])
  useEffect(() => {
    void load()
  }, [load, items])
  useUsable(f !== null || error !== null)

  // Made end to end at birth (the organisation's encryption policy): its
  // first metadata, with its key, is made here on the owner's device.
  const unset = error instanceof ApiError && error.code === 'crypt_unset' && dir === root

  // Where we are inside the folder: the last server name, '' at its top.
  const here = dir === root ? '' : dir.slice(dir.lastIndexOf('/') + 1)
  const rows: Row[] = items.map((it) => ({ name: it.name, entry: f?.entries[it.name] ?? null, item: it }))
    .sort((a, b) => (a.item.isDir === b.item.isDir ? (a.entry?.name ?? '~').localeCompare(b.entry?.name ?? '~') : a.item.isDir ? -1 : 1))
  const writable = can(folder, P.create) && (f?.write ?? false)

  const run = async (what: string, fn: () => Promise<unknown>) => {
    setBusy(what)
    try {
      await fn()
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'That did not work')
    } finally {
      setBusy(null)
      reload()
    }
  }

  const sendFiles = (files: File[]) => run(`Encrypting and uploading ${files.length === 1 ? files[0].name : `${files.length} files`}`, async () => {
    for (const file of files) {
      await upload(root, here, file, (sealed, dest) => uploadFile(sealed, dest, { overwrite: false, signal: new AbortController().signal, onProgress: () => {} }).then(() => {}))
    }
    toast(files.length === 1 ? `${files[0].name} uploaded, encrypted` : `${files.length} files uploaded, encrypted`)
  })

  const save = (row: Row) => run(`Decrypting ${row.entry?.name}`, async () => {
    const blob = await decrypt(f!, row.name)
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = row.entry!.name
    document.body.appendChild(a)
    a.click()
    a.remove()
    setTimeout(() => URL.revokeObjectURL(url), 60_000)
  })

  const [pdf, setPdf] = useState<{ name: string; data: Uint8Array } | null>(null)
  const open = (row: Row) => {
    if (row.item.isDir) return navigate(routeOf(row.item.path))
    if (!row.entry) return
    if (isPDF(row.entry.name, row.entry.mime)) {
      void run(`Decrypting ${row.entry.name}`, async () => {
        const blob = await decrypt(f!, row.name)
        setPdf({ name: row.entry!.name, data: new Uint8Array(await blob.arrayBuffer()) })
      })
    } else if (kindOf(row.entry.mime) === 'image') {
      void run(`Decrypting ${row.entry.name}`, async () => setViewing({ name: row.entry!.name, url: URL.createObjectURL(await decrypt(f!, row.name)) }))
    } else void save(row)
  }

  const remove = async (row: Row) => {
    const label = row.entry?.name ?? 'this unreadable item'
    if (!(await ask(`Delete ${label}?`, 'Delete'))) return
    await run(`Deleting ${label}`, async () => {
      await filesApi.remove(row.item.path)
      if (row.entry) await forget(root, row.name)
    })
  }

  // Links: for whoever may share the item, unless the organisation's
  // policy has them off (the server judges every link itself).
  const linksOn = !currentBoot()?.sharing?.noLinks
  const hereLabel = dir === root ? root.slice(root.lastIndexOf('/') + 1) : f?.entries[here]?.name ?? ''
  const actions = (row: Row): MenuAction[] => [
    { label: row.item.isDir ? 'Open' : 'Download', icon: row.item.isDir ? 'folder' : 'download', run: () => (row.item.isDir ? open(row) : void save(row)), hidden: !row.entry },
    { label: 'Share link', icon: 'link', run: () => setLinking({ name: row.name, path: row.item.path, id: row.item.id, label: row.entry!.name }), hidden: !row.entry || !linksOn || !can(row.item, P.share) },
    { label: 'Rename', icon: 'pencil', run: () => setDialog({ kind: 'rename', row }), hidden: !row.entry || !writable },
    { label: 'Delete', icon: 'trash', danger: true, run: () => void remove(row), hidden: !can(row.item, P.delete) },
  ]
  const rowMenu = (e: MouseEvent, row: Row) => {
    e.preventDefault()
    e.stopPropagation()
    setMenu({ at: { x: e.clientX, y: e.clientY }, row })
  }

  // Breadcrumbs: plain names down to the folder, then the real names.
  const trail = crumbs(dir).map((c) => {
    if (c.path.length <= root.length) return c
    const name = c.path.slice(c.path.lastIndexOf('/') + 1)
    return { ...c, name: f?.entries[name]?.name ?? '…' }
  })

  return (
    <>
      <div className="files-head">
        <NavToggle />
        {writable && <Button kind="primary" icon="upload" className="files-new" onClick={() => input.current?.click()}>Upload</Button>}
        {writable && <IconButton icon="folderPlus" label="New folder" onClick={() => setDialog({ kind: 'mkdir' })} />}
        {f && linksOn && can(folder, P.share) && (
          <IconButton icon="link" label="Share link" onClick={() => setLinking({ name: dir === root ? null : here, path: dir, id: folder.id, label: hereLabel })} />
        )}
        <nav className="crumbs" aria-label="Folder">
          {trail.map((c, i, all) => (
            <span key={c.path} className="row" style={{ gap: 2, minWidth: 0 }}>
              {i > 0 && <Icon name="chevron" size={16} />}
              {i === all.length - 1 ? <span aria-current="page">{c.name}</span> : <Link href={routeOf(c.path)}>{c.name}</Link>}
            </span>
          ))}
        </nav>
        <input ref={input} type="file" multiple hidden aria-label="Choose files to encrypt and upload"
          onChange={(e) => { void sendFiles([...e.target.files!]); e.target.value = '' }} />
      </div>
      <div className="e2ee-banner" role="note">
        <Icon name="lock" size={20} />
        <div className="stack" style={{ gap: 4 }}>
          <p>End-to-end encrypted: files and names are encrypted on your device. Only the people this folder is shared with can open them.</p>
          <p>{E2EE_LIMITS}</p>
        </div>
      </div>
      <div style={{ padding: '0 16px 8px' }}><NotReviewed /></div>
      {busy && <p className="e2ee-progress muted" role="status">{busy}…</p>}
      {unset ? (
        <div className="e2ee-gate">
          <Button kind="primary" icon="lock" busy={busy !== null} onClick={() => void run('Turning on end-to-end encryption', () => createFolder(root, folder.id, me))}>Turn on end-to-end encryption</Button>
        </div>
      ) : error ? <div className="e2ee-gate"><ErrorText error={error} /></div>
        : !f ? <Loading />
        : rows.length === 0 ? <Empty icon="lock" text="Empty encrypted folder">{writable && <Button icon="upload" onClick={() => input.current?.click()}>Upload</Button>}</Empty>
        : (
          <div className="flist" role="grid" aria-label="Encrypted files">
            {rows.map((row) => (
              // The row is what is pressed (and focused, Enter opens): a
              // whole row's height on a phone, as other lists' rows.
              <div key={row.name} role="row" className="frow" tabIndex={0} onClick={() => open(row)} onContextMenu={(e) => rowMenu(e, row)}
                onKeyDown={(e) => { if (e.key === 'Enter' && e.target === e.currentTarget) open(row) }}>
                <span className={`ficon ${kindOf(row.entry?.mime ?? '', row.item.isDir)}`}><Icon name={row.item.isDir ? 'folder' : 'file'} /></span>
                <span className="fname">
                  {/* A folder has an address of its own, so its name is a link (a new
                      tab opens it); a file is opened here, on the device, and has none. */}
                  {row.item.isDir && row.entry ? <NameLink href={routeOf(row.item.path)} open={() => open(row)}>{row.entry.name}</NameLink>
                    : <button className="link" tabIndex={-1} onClick={(e) => { e.stopPropagation(); open(row) }}>{row.entry?.name ?? 'Unreadable item'}</button>}
                  <span className="sub">{row.item.isDir ? ago(row.item.mtime) : `${size(row.entry?.size ?? row.item.size)} · ${ago(row.item.mtime)}`}</span>
                </span>
                <span className="fmeta c-size">{row.item.isDir ? '' : size(row.entry?.size ?? row.item.size)}</span>
                <span className="fmeta c-date" title={when(row.item.mtime)}>{ago(row.item.mtime)}</span>
                <span className="c-share" /><span className="c-fav" />
                <IconButton icon="more" label={`Actions for ${row.entry?.name ?? 'unreadable item'}`} onClick={(e) => rowMenu(e, row)} />
              </div>
            ))}
          </div>
        )}
      {menu && <RowMenu at={menu.at} actions={actions(menu.row)} close={() => setMenu(null)} />}
      <NameDialog open={dialog?.kind === 'mkdir'} title="New encrypted folder" action="Create" initial="New folder"
        onSave={async (name) => { await mkdir(root, here, name, async (dest) => { await filesApi.mkdir(dest) }); reload() }} onClose={() => setDialog(null)} />
      <NameDialog open={dialog?.kind === 'rename'} title="Rename" action="Rename" initial={dialog?.kind === 'rename' ? dialog.row.entry?.name ?? '' : ''}
        isFile={dialog?.kind === 'rename' && !dialog.row.item.isDir}
        onSave={async (name) => { if (dialog?.kind === 'rename') { await rename(root, dialog.row.name, name); await load() } }} onClose={() => setDialog(null)} />
      {linking && <Suspense fallback={null}><LinksDialog root={root} item={linking} onClose={() => setLinking(null)} /></Suspense>}
      {pdf && <DocumentView {...pdf} onClose={() => setPdf(null)} />}
      <Dialog open={viewing !== null} title={viewing?.name ?? ''} wide onClose={() => { if (viewing) URL.revokeObjectURL(viewing.url); setViewing(null) }}>
        {viewing && <div className="e2ee-viewer"><img src={viewing.url} alt={viewing.name} /></div>}
      </Dialog>
    </>
  )
}
