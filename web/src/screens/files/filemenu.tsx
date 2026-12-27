// Files' row menu for a file listed anywhere but in its folder (Home,
// Recent, Favourites, a tag, Shared, a search): the row's ways in to it (a
// right click, the menu key, a press and hold on a touch screen, its …
// button) and what the list needs so that its rows are right at once after
// an action. The menu itself, with everything it does, is ItemMenu.tsx, a
// chunk fetched when a menu is first asked for; this part is drawn with
// the rows, on Home too, so it stays small.
import { lazy, Suspense, useCallback, useEffect, useRef, useState, type KeyboardEvent, type MouseEvent, type PointerEvent, type ReactNode } from 'react'
import { IconButton } from '../../ui/ui'
import type { Item } from './fapi'

const load = () => import('./ItemMenu')
const ItemMenu = lazy(load)
const warm = () => void load()

/** What a list knows of the file in a row: the whole item, or its name and
 *  its id or path, the rest asked for when the menu is. */
export type FileRef = Partial<Item> & { name: string }
export type MenuAsk = { file: FileRef; at: { x: number; y: number }; from: HTMLElement | null }
type Change = { id: number; to: Partial<Item> | null }

export type FileMenu = {
  ask: (a: MenuAsk) => void
  /** The rows as the actions here have left them: renamed, moved, starred,
   *  tagged, gone. of: the answer the rows come from, when they are made
   *  anew from it at each drawing; an answer newer than a change already
   *  has it. */
  fix: <T extends { id: number }>(rows: T[], of?: object) => T[]
  /** The menu and its dialogs, drawn once beside the list. */
  element: ReactNode
}

/** useFileMenu is a list's menu. reload reads the list again after an
 *  action; open is the list's own way to open an item. */
export function useFileMenu(reload: () => void, open?: (it: Item) => void): FileMenu {
  const [asked, setAsked] = useState<MenuAsk | null>(null)
  const [changes, setChanges] = useState<Change[]>([])
  // How many changes there were when an answer was first drawn.
  const seen = useRef(new WeakMap<object, number>()).current
  const fix = useCallback(<T extends { id: number }>(rows: T[], of: object = rows): T[] => {
    const from = seen.get(of) ?? changes.length
    seen.set(of, from)
    const since = changes.slice(from)
    if (!since.length) return rows
    return rows.flatMap((r) => {
      for (const c of since) {
        if (c.id !== r.id) continue
        if (!c.to) return []
        r = { ...r, ...c.to }
      }
      return [r]
    })
  }, [changes, seen])
  const change = useCallback((id: number, to: Partial<Item> | null) => setChanges((xs) => [...xs, { id, to }]), [])
  return {
    ask: setAsked, fix,
    element: asked && <Suspense fallback={null}><ItemMenu asked={asked} change={change} reload={reload} open={open} /></Suspense>,
  }
}

// A press and hold, as ui/hold.ts has it (500 ms, 10 px of play). Said here
// again on purpose, not imported: a module Home shares with Talk and the
// lists that select becomes a file of its own, one more request before
// Home is usable, or weight on every screen (docs/performance.md, "A
// file's menu").
const HOLD = 500, PLAY = 10

/** useRowMenu is one row's ways in to the menu, for the row's element. */
export function useRowMenu(menu: FileMenu, file: FileRef) {
  const row = useRef<HTMLElement | null>(null)
  const show = (at?: { x: number; y: number }) => {
    const b = row.current!.getBoundingClientRect()
    menu.ask({ file, at: at ?? { x: b.right - 48, y: Math.min(b.bottom - 16, b.top + 48) }, from: row.current!.querySelector('a') })
  }
  // The touch being held, and whether it brought the menu: the click the
  // lifted finger makes, and Android's own long press, are then not the row's.
  const touch = useRef({ timer: 0, x: 0, y: 0, held: false }).current
  const end = () => clearTimeout(touch.timer)
  useEffect(() => () => clearTimeout(touch.timer), [touch])
  return {
    show,
    props: {
      onPointerDown: (e: PointerEvent) => {
        end()
        touch.held = false
        if (e.pointerType !== 'touch' || !e.isPrimary) return
        const at = { x: touch.x = e.clientX, y: touch.y = e.clientY }
        touch.timer = window.setTimeout(() => {
          touch.held = true
          navigator.vibrate?.(15)
          show(at)
        }, HOLD)
      },
      // The finger's moves: a mouse resting over the row says it moved, too.
      onPointerMove: (e: PointerEvent) => { if (e.pointerType === 'touch' && Math.hypot(e.clientX - touch.x, e.clientY - touch.y) > PLAY) end() },
      onPointerUp: end,
      onPointerCancel: end,
      onContextMenu: (e: MouseEvent) => {
        e.preventDefault()
        end()
        if (touch.held) return
        touch.held = (e.nativeEvent as globalThis.PointerEvent).pointerType === 'touch'
        show({ x: e.clientX, y: e.clientY })
      },
      onClickCapture: (e: MouseEvent) => {
        if (!touch.held) return
        touch.held = false
        e.preventDefault()
        e.stopPropagation()
      },
      ref: (el: HTMLElement | null) => { row.current = el },
      onKeyDown: (e: KeyboardEvent) => {
        touch.held = false
        if (e.key !== 'ContextMenu' && !(e.shiftKey && e.key === 'F10')) return
        e.preventDefault()
        show()
      },
    },
  }
}

/** FileRow is a row, tile or cell whose file has the menu: what the list
 *  draws, then the … button, which shows on hover, with the keyboard in the
 *  row and always on a touch screen (ui/filerow.css). */
export function FileRow({ menu, file, as: As = 'li', className = '', children }: { menu: FileMenu; file: FileRef; as?: 'li' | 'td'; className?: string; children: ReactNode }) {
  const { show, props } = useRowMenu(menu, file)
  return <As className={`file-row ${className}`} {...props}>{children}<MoreButton name={file.name} show={show} /></As>
}

/** MoreButton is the row's … button. */
export function MoreButton({ name, show }: { name: string; show: (at?: { x: number; y: number }) => void }) {
  const press = (e: MouseEvent<HTMLElement>) => {
    e.stopPropagation()
    const b = e.currentTarget.getBoundingClientRect()
    show({ x: b.left, y: b.bottom + 4 })
  }
  return <IconButton icon="more" label={`Actions for ${name}`} aria-haspopup="menu" className="icon-btn file-more" onPointerEnter={warm} onFocus={warm} onClick={press} />
}
