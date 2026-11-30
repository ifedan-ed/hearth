// Search within a space: pages, list items and files, each as the person
// may see them (the server filters by permission).
import { api } from '../../api/client'
import { useData } from '../../lib/data'
import { Link } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { Empty, Loading } from '../../ui/ui'
import type { SearchHit } from './sapi'
import { SpacePage, type SpaceCtx } from './SpacesScreen'

const icon = { page: 'pageEdit', item: 'table', file: 'file' } as const

export default function SpaceSearch({ ctx, q }: { ctx: SpaceCtx; q: string }) {
  const { data, error } = useData(() => api<{ hits: SearchHit[] }>('GET', `/spaces/${ctx.space.id}/search?q=${encodeURIComponent(q)}`), [q])
  useUsable(data !== null || !!error)
  return (
    <SpacePage title={`Results for “${q}”`}>
      {error ? <Empty icon="search" text="Type at least two letters" /> : !data ? <Loading /> : data.hits.length === 0 ? <Empty icon="search" text="Nothing found" /> : (
        <ul className="space-hits">
          {data.hits.map((h, i) => (
            <li key={i}>
              <Icon name={icon[h.kind]} />
              <span className="hit-text">
                <Link href={h.link}>{h.title}</Link>
                <span className="muted">{h.where === 'news' ? 'News' : h.where === 'wiki' ? 'Wiki' : h.where === 'page' ? 'Page' : h.where}</span>
                {h.snippet && <span>{h.snippet}</span>}
              </span>
            </li>
          ))}
        </ul>
      )}
    </SpacePage>
  )
}
