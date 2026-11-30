// Overview: a space's front page when it has no home page of its own (a
// team folder's space starts so): what was changed lately in its pages
// and tables, and its libraries, each a link. No request of its own: the
// space's contents are already loaded.
import { Link } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { Empty } from '../../ui/ui'
import { libraryHref, listHref, pageHref, spaceHref } from './sapi'
import { SpacePage, type SpaceCtx } from './SpacesScreen'

const when = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' })

export default function Overview({ ctx }: { ctx: SpaceCtx }) {
  const { space, contents } = ctx
  useUsable(true)
  const pages = [...contents.pages].sort((a, b) => b.modifiedAt.localeCompare(a.modifiedAt)).slice(0, 8)
  const empty = !contents.libraries.length && !contents.lists.length && !pages.length
  return (
    <SpacePage title={space.title}>
      {space.description && <p className="muted">{space.description}</p>}
      {empty && <Empty icon="spaces" text="Nothing here yet" />}
      {contents.libraries.length > 0 && <Section title="Files">
        {contents.libraries.map((l) => (
          <li key={l.id}><Link href={libraryHref(space.slug, l.id)} className="row"><Icon name="library" />{l.title}</Link></li>
        ))}
      </Section>}
      {pages.length > 0 && <Section title="Pages">
        {pages.map((p) => (
          <li key={p.id}>
            <Link href={p.kind === 'wiki' ? spaceHref(space.slug, `/wiki/${p.id}`) : pageHref(space.slug, p.id)} className="row">
              <Icon name={p.kind === 'news' ? 'news' : p.kind === 'wiki' ? 'wiki' : 'pageEdit'} />{p.title}
            </Link>
            <span className="muted">{when.format(new Date(p.modifiedAt))}</span>
          </li>
        ))}
      </Section>}
      {contents.lists.length > 0 && <Section title="Tables">
        {contents.lists.map((l) => (
          <li key={l.id}><Link href={listHref(space.slug, l.id)} className="row"><Icon name={l.template === 'form' ? 'form' : 'table'} />{l.title}</Link></li>
        ))}
      </Section>}
    </SpacePage>
  )
}

function Section({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <section className="space-overview" aria-label={title}>
      <h3>{title}</h3>
      <ul>{children}</ul>
    </section>
  )
}
