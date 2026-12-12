// NavTreeRow is one row of a tree in the navigation (References'
// collections): a NavItem indented by its depth, with the chevron that
// opens and closes the rows inside it standing beside the row's link,
// never inside it (a button in a link is not allowed, and the row stays
// one link to its place). Its own module and stylesheet, so the first
// page carries none of it: only the screens with a tree load it.
//
// The screen keeps what is open (and should open the active row's
// parents); rowProps take a drop target's handlers and .drop-here.
import type { ComponentProps, HTMLAttributes } from 'react'
import { Icon } from './icons'
import { NavItem } from './layout'
import './navtree.css'

type Props = ComponentProps<typeof NavItem> & {
  depth: number
  // fold: present when the row has rows inside it. label names the row
  // for the chevron when its name is not plain text; controls is the id
  // of what it opens and closes.
  fold?: { open: boolean; toggle: () => void; label?: string; controls?: string }
  rowProps?: HTMLAttributes<HTMLDivElement>
}

export function NavTreeRow({ depth, fold, rowProps, ...item }: Props) {
  const name = fold?.label ?? (typeof item.name === 'string' ? item.name : '')
  return (
    <div {...rowProps} className={`nav-tree nav-depth-${Math.min(depth, 6)}${rowProps?.className ? ' ' + rowProps.className : ''}`}>
      {fold && (
        <button type="button" className="nav-fold" aria-expanded={fold.open} aria-controls={fold.controls} aria-label={`${fold.open ? 'Close' : 'Open'} ${name}`.trim()} onClick={fold.toggle}>
          <Icon name={fold.open ? 'chevronDown' : 'chevron'} size={16} />
        </button>
      )}
      <NavItem {...item} />
    </div>
  )
}
