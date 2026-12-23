// A large grid's pages (LiveView.tsx): the arrows and where one is, under
// the tiles. Loaded with the first grid that has more than one page.
import { Ctl } from './LiveView'
import * as live from './live'
import './pages.css'

export default function Pages({ at, pages }: { at: number; pages: number }) {
  return (
    <nav className="call-pages" aria-label="Pages">
      <Ctl icon="chevronLeft" label="Previous page" onClick={() => live.setPage(at - 1)} disabled={at === 0} />
      <span>{at + 1} / {pages}</span>
      <Ctl icon="chevron" label="Next page" onClick={() => live.setPage(at + 1)} disabled={at === pages - 1} />
    </nav>
  )
}
