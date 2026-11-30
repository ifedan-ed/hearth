// News cards: a post's picture, title, teaser, space and date, as
// SharePoint's news web part shows them. Used by the Spaces home, a space's
// News screen and the news block.
import { Link } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { pageHref, previewURL, type NewsItem } from './sapi'

const when = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' })

export function NewsCards({ news, showSpace = true }: { news: NewsItem[]; showSpace?: boolean }) {
  return (
    <div className="news-grid">
      {news.map((n) => (
        <Link key={n.id} href={pageHref(n.spaceSlug, n.id)} className="news-card">
          {n.imagePath && n.imageLibraryId
            ? <img src={previewURL(n.spaceId, n.imageLibraryId, n.imagePath, 512)} alt="" loading="lazy" />
            : <span className="news-noimg" aria-hidden><Icon name="news" size={36} /></span>}
          <span className="news-card-body">
            <h3>{n.title}</h3>
            {n.teaser && <p>{n.teaser}</p>}
            <span className="news-meta">{showSpace ? `${n.spaceTitle} · ` : ''}{n.author ? `${n.author} · ` : ''}{when.format(new Date(n.publishedAt))}</span>
          </span>
        </Link>
      ))}
    </div>
  )
}
