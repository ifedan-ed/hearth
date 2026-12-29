// The Spaces home, as SharePoint's start page: one's spaces, and the news
// from every space one can read, newest first. Members (not guests) make
// communication spaces here; team spaces come with their teams. With no
// space yet, New space stands in the empty state itself (one button, not a
// second one in the header), so the first step is where the eye lands.
import { useState } from 'react'
import { api, type User } from '../../api/client'
import { useData } from '../../lib/data'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Button, Empty, Page } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import { NewsCards } from './news'
import NewSpace from './NewSpace'
import { spaceHref, type NewsItem, type Space } from './sapi'

export default function SpacesHome({ user, spaces, error, reload }: { user: User; spaces: Space[] | null; error: unknown; reload: () => Promise<unknown> }) {
  const news = useData(() => api<{ news: NewsItem[] }>('GET', '/spaces/news?scope=all&limit=12'), [], 'spaces:news')
  const [creating, setCreating] = useState(false)
  useUsable(spaces !== null)
  const canCreate = user.kind !== 'guest'
  const create = <Button kind="primary" icon="plus" onClick={() => setCreating(true)}>New space</Button>
  const none = spaces !== null && spaces.length === 0
  return (
    <Page title="Spaces" action={canCreate && !none && create}>
      {spaces === null ? <Waiting error={error} retry={reload} /> : none ? (
        <Empty icon="spaces" text="No spaces yet">{canCreate && create}</Empty>
      ) : (
        <>
          <h2 className="space-section">Your spaces</h2>
          <div className="space-cards">
            {spaces.map((s) => (
              <Link key={s.id} href={spaceHref(s.slug)} className="space-card">
                <span className="space-logo big" aria-hidden>{s.title.slice(0, 1).toUpperCase()}</span>
                <span className="space-card-text">
                  <strong>{s.title}</strong>
                  <span className="muted">{s.isHub ? 'Hub' : s.kind === 'team' ? 'Team space' : 'Space'}</span>
                </span>
              </Link>
            ))}
          </div>
        </>
      )}
      <h2 className="space-section">News</h2>
      {news.data === null ? <Waiting error={news.error} retry={news.reload} /> : news.data.news.length === 0
        ? <p className="muted">No news yet.</p>
        : <NewsCards news={news.data.news} />}
      <NewSpace open={creating} onClose={() => setCreating(false)} onMade={(s) => { void reload(); navigate(spaceHref(s.slug)) }} />
    </Page>
  )
}
