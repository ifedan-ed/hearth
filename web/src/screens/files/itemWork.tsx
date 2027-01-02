// What Files does to an item: the row menu's actions, and the work and the
// dialogs behind them (rename, move, copy, compress, extract, delete, the
// pictures' and the modules' actions). The folder browser (Browser.tsx)
// and the menu of a file listed anywhere else (ItemMenu.tsx: Home,
// Recent, a search) both use this one, so an action, its words, its
// rights and its dialog are the same wherever the file is met.
//
// What differs is the list the item stands in, and that is the host's: how
// an item is found again before it is changed, and how its row follows.
import { lazy, Suspense, useState } from 'react'
import { ApiError } from '../../api/client'
import { currentBoot, offered } from '../../lib/boot'
import { inApp } from '../../lib/inApp'
import { navigate } from '../../lib/router'
import type { Registry, SelectionAction } from '../../shell/modules'
import { useRegistry } from '../../shell/registry'
import type { MenuAction } from '../../ui/rowmenu'
import { ask, toast } from '../../ui/ui'
import { immichApi, isMedia } from '../immich/api'
import { mayRequest, maySign, requestHref } from '../signing/request'
import { can, downloadItems, filesApi, P, type Item } from './fapi'
import { forget, rest } from './listings'
import { FolderPicker, NameDialog } from './parts'
import { isArchive, join, parent, routeOf } from './paths'
import { uniqueName } from './names'
import { editPictures, makeOfPictures } from './pictureActions'
import { viewable } from './viewerKinds'

// Compress and Extract (archives/), loaded when one is chosen.
const CompressDialog = lazy(() => import('./archives/Compress').then((m) => ({ default: m.CompressDialog })))
const ExtractDialog = lazy(() => import('./archives/Extract').then((m) => ({ default: m.ExtractDialog })))

export type ItemHost = {
  /** The items as the server has them now; throws why when none is there. */
  now: (chosen: Item[]) => Promise<Item[]>
  open: (it: Item) => void
  /** Shows an item's details, at a section of theirs when named. */
  details: (it: Item, section?: string) => void
  /** Changes one row on screen. */
  patch: (id: number, p: Partial<Item>) => void
  /** Takes rows off the screen (deleted). */
  drop: (ids: Set<number>) => void
  /** The list may hold something else now: it is read again. */
  reload: () => void
  /** After a small change the row already shows (a star, a new name). */
  settled?: () => void
  /** The work on the chosen items is done with them: a selection ends. */
  done?: () => void
  /** The folder on screen, where move and copy start; else the item's own. */
  dir?: string
  /** The names in the folder on screen, when they are known. */
  names?: () => string[] | undefined
}

/** opensHere is what opens a file on screen, for Details' Open button and a
 *  link that asks for a file. The registry also takes unknown formats, for
 *  a page that only downloads: not those. */
export function opensHere(registry: Registry, it: Item) {
  if (it.isDir || it.crypt || it.virus || !can(it, P.read)) return
  const opener = registry.openWith(it)
  if (opener?.id !== 'viewer' || viewable(it)) return opener
}

/** extractable: an archive Files can extract (not in an end-to-end folder). */
export const extractable = (it: Item) => !it.isDir && !it.crypt && isArchive(it.name)

// External storage has no trash: what is deleted there is gone.
export const noTrash = (it: Item) => it.mountKind === 'external'

const isShare = (it: Item) => it.mount === 'share' || it.mount === 'remote'

export function useItemWork(host: ItemHost) {
  const registry = useRegistry()
  // A selection action's dialog (Pictures' batch actions), with the items
  // it was started on.
  const [selAction, setSelAction] = useState<{ action: SelectionAction; items: Item[] } | null>(null)
  const [archiving, setArchiving] = useState<{ kind: 'compress' | 'extract'; items: Item[] } | null>(null)
  const [dialog, setDialog] = useState<null | { kind: 'rename'; item: Item } | { kind: 'move' | 'copy'; items: Item[] }>(null)

  const remove = async (list: Item[]) => {
    if (!list.length) return
    const what = list.length === 1 ? list[0].name : `${list.length} items`
    // Someone else's share is left, not deleted.
    const leaving = list.length === 1 && isShare(list[0])
    const final = list.some(noTrash)
    if (!(await (leaving ? ask(`Leave ${what}?`, 'Leave share') : ask(`Delete ${what}${final ? ' for good' : ''}?`, 'Delete')))) return
    try {
      list = await host.now(list)
    } catch (e) {
      return toast((e as Error).message)
    }
    // Gone from the list at once; anything the server refuses comes back.
    host.drop(new Set(list.map((i) => i.id)))
    host.done?.()
    let failed = 0
    let unlisted = false
    let refusal: ApiError | null = null
    for (const it of list) {
      await filesApi.remove(it.path).then((r) => {
        forget(it.path)
        if (r?.unlisted) unlisted = true
      }, (e) => {
        failed++
        if (!refusal && e instanceof ApiError) refusal = e
      })
    }
    // One refused: the server's own words (the top of a space's library
    // says to delete or leave the space, with a way there).
    const why = failed === 1 && list.length === 1 ? (refusal as ApiError | null) : null
    const space = typeof why?.details?.space === 'string' && why.details.space ? why.details.space : ''
    if (why) toast(why.message, space ? { label: 'Open space', run: () => navigate(`/spaces/${space}`) } : undefined)
    else if (unlisted) toast(failed ? `${failed} could not be deleted. Something Files does not show, such as a Google document, was deleted with the rest`
      : `${what} deleted, with something in it that Files does not show, such as a Google document`)
    else toast(leaving ? (failed ? `${what} could not be left` : `You left ${what}`) : failed ? `${failed} could not be deleted` : `${what} ${final ? 'deleted' : 'moved to the trash'}`)
    if (failed) host.reload()
    else host.settled?.()
  }

  // Starred at once; put back if the server refuses.
  const favourite = async (it: Item) => {
    try {
      it = (await host.now([it]))[0]
      host.patch(it.id, { favourite: !it.favourite })
      await filesApi.favourite(it.path, !it.favourite)
      host.settled?.()
    } catch (e) {
      host.patch(it.id, { favourite: it.favourite })
      toast(e instanceof ApiError ? e.message : 'Not saved')
    }
  }

  const rename = async (item: Item, name: string) => {
    if (name === item.name) return
    const [it] = await host.now([item])
    const to = join(parent(it.path), name)
    // Keep the original row while the dialog shows progress.
    // An immediate refresh can cancel a move still on the wire.
    await filesApi.move(it.path, to)
    forget(it.path)
    host.patch(it.id, { name, path: to })
    host.settled?.()
  }

  // relocate moves or copies items into a folder.
  const relocate = async (kind: 'move' | 'copy', list: Item[], to: string) => {
    list = await host.now(list)
    // Only copies need an available name. A move keeps its name and the
    // server refuses a collision, without listing the destination again.
    const taken = kind === 'copy' ? (to === host.dir && host.names?.()) || (await filesApi.list(to)).children.map((i) => i.name) : null
    for (const it of list) {
      if (taken) {
        const name = uniqueName(it.name, taken)
        taken.push(name)
        await filesApi.copy(it.path, join(to, name))
      } else if (parent(it.path) !== to) {
        await filesApi.move(it.path, join(to, it.name))
        forget(it.path)
        // Out of the folder on screen: its next listing says so.
        if (host.dir === undefined) host.patch(it.id, { path: join(to, it.name) })
      }
    }
    // A folder asked for early may be the one they went to.
    rest(null)
    toast(`${list.length === 1 ? list[0].name : `${list.length} items`} ${kind === 'move' ? 'moved' : 'copied'}`)
    host.done?.()
    host.reload()
  }

  // withNow opens a dialog over these items as the folder has them now.
  const withNow = (on: Item[], open: (items: Item[]) => void) => void host.now(on).then(open, (e: Error) => toast(e.message))
  // pane opens an item's details, at a section of theirs when named.
  const pane = (it: Item, section?: string) => withNow([it], ([x]) => host.details(x, section))
  // starts turns a selection action into a menu or bar entry that opens
  // its dialog over these items.
  const starts = (on: Item[]) => (a: SelectionAction) => ({ label: a.label, icon: a.icon, run: () => withNow(on, (items) => setSelAction({ action: a, items })) })
  const archive = (kind: 'compress' | 'extract', on: Item[]) => withNow(on, (items) => setArchiving({ kind, items }))

  const sendToImmich = async (it: Item) => {
    try {
      const r = await immichApi.send(it.id)
      toast(r.already ? 'Already in Immich' : 'Sent to Immich')
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'Not sent')
    }
  }
  const immich = !!currentBoot()?.immichSend

  const actions = (it: Item): MenuAction[] => [
    { label: 'Open', icon: it.isDir ? 'folder' : 'file', run: () => host.open(it) },
    // The menu stands where the browser's own, with this in it, would.
    // The apps' web views have no tabs.
    { label: 'Open in new tab', icon: 'openInNew', hidden: inApp, run: () => void window.open(routeOf(it.path), '_blank', 'noopener') },
    // Listed outside its folder: there, on its page, selected and marked
    // (Browser.tsx, ?select=).
    { label: 'Open in folder', icon: 'folder', hidden: host.dir !== undefined, run: () => withNow([it], ([x]) => navigate(`${routeOf(parent(x.path))}?select=${x.id}`)) },
    { label: 'Download', icon: 'download', run: () => void downloadItems([it], it.name) },
    // On a phone the row has no Share button of its own. Guests share nothing.
    { label: 'Share', icon: 'userPlus', hidden: currentBoot()?.user?.kind === 'guest', run: () => pane(it, 'sharing') },
    { label: it.favourite ? 'Remove from favourites' : 'Add to favourites', icon: 'star', run: () => void favourite(it) },
    { label: 'Tags', icon: 'tag', run: () => pane(it, 'tags') },
    { label: 'Details', icon: 'info', run: () => pane(it) },
    // A folder of audio files as one audiobook in the Library: opening
    // it in the reader adds it (the server says so when it has no audio).
    // Not in end-to-end folders: the server cannot read them.
    { label: 'Add to Library', icon: 'book', hidden: !it.isDir || !!it.crypt || !offered('reader'), run: () => navigate('/reader/' + it.id) },
    // A person's own Immich (Settings, Immich): a picture or video sent
    // there as a new asset.
    { label: 'Send to Immich', icon: 'upload', hidden: !immich || it.isDir || !!it.crypt || !isMedia(it.mime), run: () => void sendToImmich(it) },
    'sep',
    { label: 'Rename', icon: 'pencil', run: () => setDialog({ kind: 'rename', item: it }), hidden: !can(it, P.update) && !can(it, P.delete) },
    { label: 'Move', icon: 'move', run: () => setDialog({ kind: 'move', items: [it] }), hidden: !can(it, P.delete) },
    { label: 'Copy', icon: 'copy', run: () => setDialog({ kind: 'copy', items: [it] }) },
    // Not in end-to-end folders: the server cannot read them.
    { label: 'Compress', icon: 'archive', hidden: !!it.crypt || (!it.mount && !can(it, it.isDir ? P.create : P.update)), run: () => archive('compress', [it]) },
    { label: 'Extract', icon: 'unarchive', hidden: !extractable(it), run: () => archive('extract', [it]) },
    // A PDF's pages as pictures: the workspace's tool, open at once.
    { label: 'Make pictures', icon: 'pictures', hidden: !currentBoot()?.pdf || !!it.crypt || it.mime !== 'application/pdf', run: () => navigate(`/pdf/${it.id}?tool=images`) },
    { label: 'Sign', icon: 'signature', hidden: !maySign(it), run: () => navigate(`/pdf/signing/sign?file=${it.id}`) },
    { label: 'Request signatures', icon: 'signature', hidden: !mayRequest(it), run: () => navigate(requestHref(it.id)) },
    // Pictures' actions and the modules' on one file (Office's Repair a copy).
    ...[...editPictures([it]), ...makeOfPictures([it]), ...registry.selectionActions([it])].map(starts([it])),
    { label: isShare(it) ? 'Leave share' : 'Delete', icon: 'trash', danger: true, run: () => void remove([it]), hidden: !can(it, P.delete) && it.mount !== 'share' },
  ]

  const first = dialog && ('items' in dialog ? dialog.items[0] : dialog.item)
  const elements = (
    <>
      {archiving && <Suspense fallback={null}>{archiving.kind === 'compress'
        ? <CompressDialog items={archiving.items} onDone={() => {}} onClose={() => { setArchiving(null); host.done?.() }} />
        : <ExtractDialog items={archiving.items} onDone={() => {}} onClose={() => { setArchiving(null); host.done?.() }} />}</Suspense>}
      {selAction && <Suspense fallback={null}><selAction.action.dialog items={selAction.items} onDone={host.reload} onClose={() => setSelAction(null)} /></Suspense>}
      <NameDialog open={dialog?.kind === 'rename'} title="Rename" action="Rename" initial={dialog?.kind === 'rename' ? dialog.item.name : ''}
        isFile={dialog?.kind === 'rename' && !dialog.item.isDir}
        onSave={async (name) => { if (dialog?.kind === 'rename') await rename(dialog.item, name) }} onClose={() => setDialog(null)} />
      <FolderPicker open={dialog?.kind === 'move' || dialog?.kind === 'copy'} start={host.dir ?? (first ? parent(first.path) : '/')}
        copy={dialog?.kind === 'copy'}
        onPick={(to) => relocate(dialog?.kind === 'copy' ? 'copy' : 'move', dialog && 'items' in dialog ? dialog.items : [], to)} onClose={() => setDialog(null)} />
    </>
  )
  return {
    actions, remove, favourite, relocate, withNow, pane, starts, archive, elements,
    rename: (item: Item) => setDialog({ kind: 'rename', item }),
    /** Asks where to, then moves or copies. */
    send: (kind: 'move' | 'copy', items: Item[]) => setDialog({ kind, items }),
  }
}
