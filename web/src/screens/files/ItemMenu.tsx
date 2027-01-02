// Files' menu for one file listed anywhere: the same actions and dialogs as
// a row in its folder (itemWork.tsx), with the details pane. Its own chunk,
// fetched when a menu is first asked for (filemenu.tsx), and kept from then
// on: a dialog or the details may outlast the menu they were chosen in.
import { useEffect, useRef, useState } from 'react'
import { ApiError } from '../../api/client'
import { navigate } from '../../lib/router'
import { useRegistry } from '../../shell/registry'
import { useMoreIcons } from '../../ui/icons'
import { HeldMenu } from '../../ui/heldmenu'
import type { MenuAction } from '../../ui/rowmenu'
import { toast } from '../../ui/ui'
import { Details } from './Details'
import { filesApi, type Item } from './fapi'
import type { FileRef, MenuAsk } from './filemenu'
import { opensHere, useItemWork } from './itemWork'
import { routeOf } from './paths'

const gone = (e: unknown) => e instanceof ApiError && (e.status === 404 || e.status === 403)

/** fresh is the file as the server has it now: at the path the list knew,
 *  if the same file is still there, else wherever its id is found. */
async function fresh(file: FileRef): Promise<Item> {
  try {
    if (file.path) {
      const it = await filesApi.stat(file.path).catch((e) => { if (gone(e) && file.id) return null; throw e })
      if (it && (!file.id || it.id === file.id)) return it
    }
    return await filesApi.byId(file.id!)
  } catch (e) {
    throw gone(e) ? new ApiError(404, 'not_found', 'It is no longer here') : e
  }
}

/** whole says whether the list had all of the item (what a share tells of
 *  one is its name and place, without the rights). */
const whole = (file: FileRef): file is Item => !!file.id && !!file.path && !!file.permissions && !!file.tags

/** sealed: a file inside an end-to-end folder. Only its folder's own screen
 *  can do anything with it (E2EEBrowser.tsx). */
const sealed = (it: Item) => it.crypt?.mode === 'e2ee' && !it.crypt.own

export default function ItemMenu({ asked, change, reload, open = (it) => navigate(routeOf(it.path)) }: {
  asked: MenuAsk; change: (id: number, to: Partial<Item> | null) => void; reload: () => void; open?: (it: Item) => void
}) {
  // The menu's icons are not among the first page's.
  useMoreIcons(true)
  const registry = useRegistry()
  const [menu, setMenu] = useState<{ item: Item; asked: MenuAsk } | null>(null)
  const [details, setDetails] = useState<{ item: Item; section?: string } | null>(null)
  const openButton = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    if (whole(asked.file)) return setMenu({ item: asked.file, asked })
    let live = true
    fresh(asked.file).then((item) => live && setMenu({ item, asked }), (e: Error) => live && toast(e.message))
    return () => { live = false }
  }, [asked])

  const work = useItemWork({
    now: (chosen) => Promise.all(chosen.map(fresh)),
    open, reload, settled: reload,
    details: (item, section) => setDetails({ item, section }),
    patch: change,
    drop: (ids) => {
      ids.forEach((id) => change(id, null))
      setDetails((d) => (d && ids.has(d.item.id) ? null : d))
    },
  })
  // A tag, a share or a version changed in the pane: the row follows, and
  // the pane has the item as it is now.
  const changed = async () => {
    try {
      const item = await fresh(details!.item)
      change(item.id, item)
      setDetails((d) => (d?.item.id === item.id ? { ...d, item } : d))
    } catch {
      // Gone, or not to be asked: the list says so.
    }
    reload()
  }
  const actions = (it: Item): MenuAction[] => work.actions(it).slice(0, sealed(it) ? 2 : undefined)
  const shown = details?.item
  return (
    <>
      {menu && <HeldMenu at={menu.asked.at} actions={actions(menu.item)} close={() => { menu.asked.from?.focus({ preventScroll: true }); setMenu(null) }} />}
      {details && shown && <Details key={shown.id + (details.section ?? '')} item={shown} section={details.section}
        opener={opensHere(registry, shown) ? { button: openButton, run: () => open(shown) } : undefined}
        onClose={() => setDetails(null)} onChanged={() => void changed()} />}
      {work.elements}
    </>
  )
}
