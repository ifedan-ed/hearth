// PageRow is one page in a list of pages (a section's, a diary's): its
// icon or day where the selection box shows, its title, the start of its
// text, and its menu. The list is a grid with useSelection's handlers
// (ui/selection).
import type { MouseEvent, ReactNode } from 'react'
import { navigate } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { SelectMark, type SelectionApi } from '../../ui/selection'
import type { PageInfo } from './napi'

type Props = {
  page: PageInfo
  i: number
  sel: SelectionApi<string>
  href: string
  active: boolean
  onMenu: (e: MouseEvent) => void
  // lead: what stands where the page's icon does; label: the page's name
  // in full, when title is shortened; date: beside the title.
  lead?: ReactNode
  title?: string
  label?: string
  date?: string
}

export function PageRow({ page: p, i, sel, href, active, onMenu, lead, title = p.title, label, date }: Props) {
  const name = label ?? title
  return (
    <li role="row" {...sel.rowProps(i)} className={active ? 'active' : ''} onContextMenu={onMenu}>
      <span className="np-lead sel-slot" role="gridcell">
        {lead ?? <Icon name={p.placed ? 'fileIn' : 'doc'} size={18} />}
        <SelectMark on={sel.keys.has(p.id)} tab={sel.focus === i} label={name} onPick={(shift) => (shift ? sel.extendTo(i) : sel.toggle(i))} />
      </span>
      {/* A grid row holds cells only: the link and the menu button each
          sit in one (the button stays placed by the row, the cell around
          it is static). Ctrl or Cmd-click on the title opens the page in
          a new tab (data-name-link: useSelection lets it through);
          elsewhere on the row it selects, as in every list. */}
      <span className="np-cell" role="gridcell">
        <a href={href} tabIndex={-1} onClick={(e) => { e.preventDefault(); navigate(href) }} aria-current={active ? 'page' : undefined}>
          <span className="np-title"><span data-name-link="">{title}</span></span>
          <span className="np-snippet">{p.snippet || 'No text'}</span>
          {date && <span className="np-date">{date}</span>}
        </a>
      </span>
      <span role="gridcell"><button className="icon-btn np-more" tabIndex={-1} aria-label={`Actions for ${name}`} onClick={onMenu}><Icon name="more" size={18} /></button></span>
    </li>
  )
}
