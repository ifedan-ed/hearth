// Search within a space: pages, list items and files, each as the person
// may see them (the server filters by permission). The screen has its own
// field, to search again in place and as the phone's way in (the header's
// field is a button there); each hit shows what it is by its icon.
import { useEffect, useState } from 'react'
import { api } from '../../api/client'
import { useData } from '../../lib/data'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Icon, type IconName } from '../../ui/icons'
import { Empty, Loading } from '../../ui/ui'
import { spaceHref, type SearchHit } from './sapi'
import { SpacePage, type SpaceCtx } from './SpacesScreen'
import { NotNow, steady } from './steady'

// A page's icon by its kind (where), as Contents and the navigation draw it.
const pageIcon: Record<string, IconName> = { news: 'news', wiki: 'wiki', page: 'pageEdit' }
const whereName: Record<string, string> = { news: 'News', wiki: 'Wiki', page: 'Page' }

function hitIcon(h: SearchHit): IconName {
  if (h.kind === 'page') return pageIcon[h.where] ?? 'pageEdit'
  return h.kind === 'item' ? 'table' : 'file'
}

export default function SpaceSearch({ ctx, q }: { ctx: SpaceCtx; q: string }) {
  const [text, setText] = useState(q)
  useEffect(() => setText(q), [q])
  const asked = q.trim().length > 1
  // Nothing asked yet (the phone's search button): the field alone.
  // The answer keeps its words: the one before is not shown under these.
  const { data, error, reload } = useData(async () => ({
    q, hits: asked ? (await steady(() => api<{ hits: SearchHit[] }>('GET', `/spaces/${ctx.space.id}/search?q=${encodeURIComponent(q)}`))).hits : [],
  }), [q])
  useUsable(data !== null || !!error)
  const go = (v: string) => { if (v.trim().length > 1) navigate(spaceHref(ctx.space.slug, `/search?q=${encodeURIComponent(v.trim())}`), true) }
  return (
    <SpacePage title={asked ? `Results for “${q}”` : 'Search'}>
      <form className="space-search in-page" role="search" onSubmit={(e) => { e.preventDefault(); go(text) }}>
        <Icon name="search" size={18} />
        <input type="search" aria-label="Search for" placeholder={`Search ${ctx.space.title}`} value={text} autoFocus={!asked}
          enterKeyHint="search" onChange={(e) => setText(e.target.value)} />
      </form>
      {!asked ? null : error ? <NotNow retry={reload} /> : data?.q !== q ? <Loading /> : data.hits.length === 0 ? <Empty icon="search" text="Nothing found" /> : (
        <ul className="space-hits">
          {data.hits.map((h, i) => (
            <li key={i}>
              {/* The whole row is the link: a large target, and the title
                  no longer grew to the phone's 44 px on its own, which
                  pushed the kind's line away from it. */}
              <Link href={h.link} className="space-hit">
                <Icon name={hitIcon(h)} />
                <span className="hit-text">
                  <span className="hit-title">{h.title}</span>
                  <span className="hit-where">{whereName[h.where] ?? h.where}</span>
                  {h.snippet && <span className="hit-snippet">{h.snippet}</span>}
                </span>
              </Link>
            </li>
          ))}
        </ul>
      )}
    </SpacePage>
  )
}
