// A space's pages (/pages) and news (/news). Pages: every page one may see,
// with its state and version, as SharePoint's Space Pages library. News:
// the space's published posts as cards, and editors' unpublished posts
// below them.
import { useState } from 'react'
import { api } from '../../../api/client'
import { useData } from '../../../lib/data'
import { Link } from '../../../lib/router'
import { useUsable } from '../../../lib/usable'
import { Icon } from '../../../ui/icons'
import { useRows } from '../../../ui/find'
import { Badge, Button, Empty } from '../../../ui/ui'
import { Waiting } from '../../../ui/waiting'
import { NewsCards } from '../news'
import { can, pageHref, type NewsItem, type PageInfo } from '../sapi'
import { NewPage } from '../SpaceContents'
import { steady } from '../steady'
import { SpacePage, type SpaceCtx } from '../SpacesScreen'
import './pages.css'

const when = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

function StateBadge({ p }: { p: PageInfo }) {
  if (p.state === 'pending') return <Badge tone="warn">Waiting for approval</Badge>
  if (p.state === 'draft') return <Badge tone="warn">Draft</Badge>
  return <Badge tone="ok">Published</Badge>
}

export default function PagesList({ ctx, kind }: { ctx: SpaceCtx; kind: 'page' | 'news' }) {
  const { space } = ctx
  const pages = useData(() => steady(() => api<{ pages: PageInfo[] }>('GET', `/spaces/${space.id}/pages?kind=${kind}`)), [kind], `spaces:pages:${space.id}:${kind}`)
  const news = useData(() => (kind === 'news' ? api<{ news: NewsItem[] }>('GET', `/spaces/news?scope=space&space=${space.id}&limit=50`) : Promise.resolve(null)), [kind], `spaces:news:${space.id}:${kind}`)
  const [making, setMaking] = useState(false)
  const listed = useRows(pages.data?.pages.filter((p) => kind === 'page' || p.state !== 'published'), (p) => p.title, kind === 'news' ? 'Search not published' : 'Search pages', { of: kind, name: kind === 'news' ? 'drafts' : 'page' })
  const posted = useRows(news.data?.news, (n) => n.title, 'Search news', { of: kind, name: 'news' })
  const edit = can(space.level, 'edit')
  useUsable(pages.data !== null)
  const newButton = edit && <Button kind="primary" icon="plus" onClick={() => setMaking(true)}>{kind === 'news' ? 'New news post' : 'New page'}</Button>
  const table = <>
    {listed.find}
    <div className="space-table-wrap">
      <table className="space-table" aria-label={kind === 'news' ? 'Unpublished news' : 'Pages'}>
        <thead><tr><th>Title</th><th>State</th><th className="pg-hide-phone">Version</th><th className="pg-hide-phone">Modified</th></tr></thead>
        <tbody>
          {listed.rows.map((p) => (
            <tr key={p.id}>
              <td><Link href={pageHref(space.slug, p.id)} className="row"><Icon name={p.kind === 'news' ? 'news' : 'pageEdit'} />{p.title}{space.homePageId === p.id && <Badge>Home</Badge>}</Link></td>
              <td><StateBadge p={p} /></td>
              <td className="pg-hide-phone">{p.version}</td>
              <td className="pg-hide-phone">{when.format(new Date(p.modifiedAt))}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
    {listed.pager}
  </>
  let body
  if (!pages.data || (kind === 'news' && news.data === null)) body = <Waiting error={pages.error ?? news.error} retry={() => Promise.all([pages.reload(), news.reload()])} />
  else if (kind === 'page') body = pages.data.pages.length === 0 ? <Empty icon="pageEdit" text="No pages" /> : table
  else {
    const drafts = pages.data.pages.filter((p) => p.state !== 'published')
    const posts = news.data?.news ?? []
    body = posts.length === 0 && drafts.length === 0 ? <Empty icon="news" text="No news yet" /> : (
      <>
        {posted.find}
        {posts.length > 0 && <NewsCards news={posted.rows} showSpace={false} />}
        {posted.pager}
        {edit && drafts.length > 0 && <><h3 className="space-section pg-drafts">Not published</h3>{table}</>}
      </>
    )
  }
  return (
    <SpacePage title={kind === 'news' ? 'News' : 'Pages'} actions={newButton}>
      {body}
      {making && <NewPage kind={kind} ctx={ctx} onClose={() => setMaking(false)} />}
    </SpacePage>
  )
}
