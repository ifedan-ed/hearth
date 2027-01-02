// Spaces (phase 4, sharing step S5): the module's screen. /spaces is one's
// spaces and the news from all of them; /spaces/approvals what waits for
// one's approval; /spaces/<slug>/... one space, with its sections on the
// left (home; Files, Pages, Tables, Forms, Members) and its header (its
// hub's links, its own links, search) above the content.
import { offered } from '../../lib/boot'
import { createContext, Suspense, useCallback, useContext, useEffect, useState, type ReactNode } from 'react'
import { api, type User } from '../../api/client'
import { useData } from '../../lib/data'
import { Link, match, navigate, useSearch } from '../../lib/router'
import { see, seen, useSeen } from '../../lib/seen'
import { useTitle } from '../../lib/title'
import { lazyScreen, type ScreenProps } from '../../shell/modules'
import { Icon } from '../../ui/icons'
import { AppFrame, AppNavigation, NavCaption, NavItem, NavToggle } from '../../ui/layout'
import { NoAccess } from '../../shell/noaccess'
import { Loading } from '../../ui/ui'
import { can, libraryHref, listHref, spaceHref, type Contents, type Home, type Space } from './sapi'
import { NotNow, refused, steady } from './steady'
import '../tables/picks.css'
import './spaces.css'

// For Approvals, which has no other use for the frame: taken from here they
// stay in this chunk (a chunk's name is on the first page).
export { NotNow, steady }

// Not React.lazy: its reveal is held back 300 ms (lazyScreen says why), and
// a space's page waited through two.
const SpacesHome = lazyScreen(() => import('./SpacesHome'))
const Approvals = lazyScreen(() => import('./Approvals'))
const SpaceContents = lazyScreen(() => import('./SpaceContents'))
const SpaceSettings = lazyScreen(() => import('./SpaceSettings'))
const SpaceSearch = lazyScreen(() => import('./SpaceSearch'))
const PageScreen = lazyScreen(() => import('./pages/PageScreen'))
const PagesList = lazyScreen(() => import('./pages/PagesList'))
const Wiki = lazyScreen(() => import('./pages/Wiki'))
const LibraryScreen = lazyScreen(() => import('./LibraryScreen'))
const ListScreen = lazyScreen(() => import('./ListScreen'))
const ListForm = lazyScreen(() => import('./ListForm'))
const Members = lazyScreen(() => import('./Members'))
const Overview = lazyScreen(() => import('./Overview'))

// SpaceCtx is what every screen of one space is given: the space (with one's
// level), its hub, its home page, its contents, who is looking, and ways to
// reload after a change.
export type SpaceCtx = {
  space: Space
  hub?: Space
  home: Home
  contents: Contents
  user: User
  reloadSpace: () => Promise<void>
  reloadContents: () => Promise<void>
}

const Ctx = createContext<SpaceCtx | null>(null)

// useSpace is the open space, for components deep in a space's screens.
export function useSpace(): SpaceCtx {
  const c = useContext(Ctx)
  if (!c) throw new Error('useSpace outside a space')
  return c
}

export default function SpacesScreen({ boot, path }: ScreenProps) {
  const user = boot.user!
  if (path === '/spaces' || path === '/spaces/') return <AllSpaces user={user} path={path} />
  if (path === '/spaces/approvals') return <AllSpaces user={user} path={path} />
  const m = /^\/spaces\/([a-z0-9-]+)(\/.*)?$/.exec(path)
  if (!m) return <AllSpaces user={user} path={path} />
  return <OneSpace key={m[1]} slug={m[1]} rest={m[2] ?? ''} user={user} />
}

// AllSpaces is the Spaces home and the approvals list, with the list of
// one's spaces in the navigation.
function AllSpaces({ user, path }: { user: User; path: string }) {
  const spaces = useData(() => steady(() => api<{ spaces: Space[]; approvals: number }>('GET', '/spaces')), [], 'spaces:all')
  const nav = (
    <AppNavigation label="Spaces">
      <NavItem name="Spaces" icon="home" href="/spaces" active={path === '/spaces'} />
      <NavItem name="Approvals" icon="approve" href="/spaces/approvals" active={path === '/spaces/approvals'} count={spaces.data?.approvals} />
      {(spaces.data?.spaces ?? []).length > 0 && <NavCaption title="Your spaces" />}
      {(spaces.data?.spaces ?? []).map((s) => (
        <NavItem key={s.id} name={s.title} icon={s.isHub ? 'hub' : s.kind === 'team' ? 'users' : 'globe'} href={spaceHref(s.slug)} />
      ))}
    </AppNavigation>
  )
  return (
    <AppFrame navigation={nav}>
      <Suspense fallback={<Loading />}>
        {path === '/spaces/approvals'
          ? <Approvals onChanged={() => void spaces.reload()} />
          : <SpacesHome user={user} spaces={spaces.data?.spaces ?? null} error={spaces.error} reload={spaces.reload} />}
      </Suspense>
    </AppFrame>
  )
}

// OneSpace loads a space (with its hub and home page) and its contents, and
// draws its frame around the screen the rest of the path names.
function OneSpace({ slug, rest, user }: { slug: string; rest: string; user: User }) {
  const [home, setHome] = useSeen<Home | null>(`spaces:at:${slug}`, null)
  const [contents, setContents] = useSeen<Contents | null>(`spaces:contents:${slug}`, null)
  const [error, setError] = useState<unknown>(null)
  const reloadSpace = useCallback(async () => {
    try {
      setHome(await steady(() => api<Home>('GET', `/space-at/${slug}`)))
      setError(null)
    } catch (e) {
      if (refused(e)) see(`spaces:at:${slug}`, null)
      setError(e)
    }
  }, [slug, setHome])
  // The list of one's spaces knows the id already: both are asked at once.
  const id = home?.space.id ?? seen<{ spaces: Space[] }>('spaces:all')?.spaces.find((s) => s.slug === slug)?.id
  const reloadContents = useCallback(async () => {
    if (!id) return
    setContents(await steady(() => api<Contents>('GET', `/spaces/${id}/contents`)))
    setError(null)
  }, [id, setContents])
  useEffect(() => {
    void reloadSpace()
  }, [reloadSpace])
  useEffect(() => {
    void reloadContents().catch(setError)
  }, [reloadContents])
  // Only a refusal takes a space away that is on the screen; a restart
  // meanwhile leaves it as it was.
  if (error && !refused(error) && !(home && contents)) return <AppFrame><NotNow retry={async () => { await reloadSpace(); if (home) await reloadContents().catch(setError) }} /></AppFrame>
  if (error && refused(error)) return <AppFrame><NoAccess what="space" space={slug} /></AppFrame>
  if (!home || !contents) return <AppFrame><Loading /></AppFrame>
  const ctx: SpaceCtx = { space: home.space, hub: home.hub, home, contents, user, reloadSpace, reloadContents }
  return (
    <Ctx.Provider value={ctx}>
      <AppFrame navigation={<SpaceNav ctx={ctx} rest={rest} />} className="space-frame">
        <SpaceHeader ctx={ctx} />
        <Suspense fallback={<Loading />}>
          <SpaceRoute ctx={ctx} rest={rest} />
        </Suspense>
      </AppFrame>
    </Ctx.Provider>
  )
}

// SpaceRoute picks the screen for the rest of a space's path.
function SpaceRoute({ ctx, rest }: { ctx: SpaceCtx; rest: string }) {
  const search = useSearch()
  const p = (pattern: string) => match(pattern, rest || '/')
  let m: Record<string, string> | null
  if (rest === '' || rest === '/') return ctx.space.homePageId ? <PageScreen ctx={ctx} pageId={ctx.space.homePageId} /> : <Overview ctx={ctx} />
  if ((m = p('/pages/:id'))) return <PageScreen key={m.id} ctx={ctx} pageId={Number(m.id)} />
  if (p('/pages')) return <PagesList ctx={ctx} kind="page" />
  if (p('/news')) return <PagesList ctx={ctx} kind="news" />
  // The wiki is never keyed by its page: going from page to page keeps its
  // tree (scroll, folds, filter) mounted and changes only the page beside it.
  if ((m = p('/wiki/:id'))) return <Wiki ctx={ctx} pageId={Number(m.id)} />
  if (p('/wiki')) return <Wiki ctx={ctx} pageId={0} />
  if ((m = p('/libraries/:id'))) {
    const q = new URLSearchParams(search)
    return <LibraryScreen key={m.id} ctx={ctx} libraryId={Number(m.id)} path={q.get('path') || '/'} file={q.get('file') ?? undefined} />
  }
  if ((m = p('/lists/:id/form'))) return <ListForm key={m.id} ctx={ctx} listId={Number(m.id)} />
  if ((m = p('/lists/:id'))) {
    const q = new URLSearchParams(search)
    return <ListScreen key={m.id} ctx={ctx} listId={Number(m.id)} item={Number(q.get('item')) || undefined} />
  }
  if (p('/contents')) return <SpaceContents ctx={ctx} />
  if (p('/members')) return <Members ctx={ctx} />
  if (p('/settings')) return <SpaceSettings ctx={ctx} />
  if (p('/search')) return <SpaceSearch ctx={ctx} q={new URLSearchParams(search).get('q') ?? ''} />
  return <NoAccess what="page"><Link href={spaceHref(ctx.space.slug)} className="btn btn-secondary">Home</Link></NoAccess>
}

// SpaceNav is the space's navigation: its home, then its sections (sharing
// step S5, docs/plans/sharing-and-sites.md section 5): Files (its
// libraries), Pages, Tables, Forms and Members, a team's space with its
// team. A section shows when it holds something, and to managers always
// (they add to it from Contents).
function SpaceNav({ ctx, rest }: { ctx: SpaceCtx; rest: string }) {
  const { space, contents } = ctx
  // A page's address is /pages/<id> whatever its kind, so a news post
  // lights News and a wiki page Wiki, as their lists do (a news post lit
  // Pages).
  const open = /^\/pages\/(\d+)/.exec(rest)
  const kind = open ? contents.pages.find((p) => p.id === Number(open[1]))?.kind : undefined
  const at = (r: string) => rest === r || rest.startsWith(r + '/')
  const inPages = kind ? kind === 'page' : at('/pages')
  const manage = can(space.level, 'full')
  const tables = contents.lists.filter((l) => l.template !== 'form')
  const forms = contents.lists.filter((l) => l.template === 'form')
  const add = (what: string) => manage && <NavItem name={`New ${what}`} icon="plus" href={spaceHref(space.slug, '/contents')} />
  return (
    <AppNavigation label="Space" top={
      <Link href={spaceHref(space.slug)} className="space-nav-title">
        <span className="space-logo" aria-hidden>{space.title.slice(0, 1).toUpperCase()}</span>
        <span>{space.title}</span>
      </Link>
    } footer={
      <>
        <NavItem name="Contents" icon="grid" href={spaceHref(space.slug, '/contents')} active={at('/contents')} />
        {manage && <NavItem name="Settings" icon="settings" href={spaceHref(space.slug, '/settings')} active={at('/settings')} />}
        <NavItem name="All spaces" icon="back" href="/spaces" />
      </>
    }>
      <NavItem name="Home" icon="home" href={spaceHref(space.slug)} active={rest === '' || rest === '/'} />
      {(contents.libraries.length > 0 || manage) && <NavCaption title="Files" />}
      {contents.libraries.map((l) => (
        <NavItem key={l.id} name={l.title} icon="library" href={libraryHref(space.slug, l.id)} active={at(`/libraries/${l.id}`)} />
      ))}
      {contents.libraries.length === 0 && add('library')}
      <NavCaption title="Pages" />
      <NavItem name="Pages" icon="pageEdit" href={spaceHref(space.slug, '/pages')} active={inPages} />
      <NavItem name="News" icon="news" href={spaceHref(space.slug, '/news')} active={at('/news') || kind === 'news'} />
      <NavItem name="Wiki" icon="wiki" href={spaceHref(space.slug, '/wiki')} active={at('/wiki') || kind === 'wiki'} />
      {(tables.length > 0 || manage) && <NavCaption title="Tables" />}
      {tables.map((l) => (
        <NavItem key={l.id} name={l.title} icon="table" href={listHref(space.slug, l.id)} active={at(`/lists/${l.id}`)} />
      ))}
      {tables.length === 0 && add('table')}
      {(forms.length > 0 || manage) && <NavCaption title="Forms" />}
      {forms.map((l) => (
        <NavItem key={l.id} name={l.title} icon="form" href={listHref(space.slug, l.id)} active={at(`/lists/${l.id}`)} />
      ))}
      {forms.length === 0 && add('form')}
      <NavCaption title="Members" />
      <NavItem name="Members" icon="people" href={spaceHref(space.slug, "/members")} active={at('/members')} />
      {space.kind === 'team' && space.teamId && offered('teams') ? <NavItem name="Team" icon="users" href={`/teams/${space.teamId}`} /> : null}
      {ctx.home.chatRoomId && offered('talk') ? <NavItem name="Chat" icon="chat" href={`/talk/r/${ctx.home.chatRoomId}`} /> : null}
      {space.kind === 'team' && space.nav.length > 0 && <NavCaption title="Links" />}
      {space.kind === 'team' && space.nav.map((l, i) => <NavItem key={i} name={l.title} icon="link" href={l.url} />)}
    </AppNavigation>
  )
}

// SpaceHeader heads every screen of a space: the hub's bar when it joined
// one, the space's name, a communication space's links along the top, and
// search within the space. On a phone it is one row (the name on one
// line, search as a button that opens the search screen with its field):
// the field and the sub line under the name took a third of the screen
// before any content.
function SpaceHeader({ ctx }: { ctx: SpaceCtx }) {
  const { space, hub } = ctx
  const [q, setQ] = useState('')
  // "Team space of Garden Club" says the name twice when the space is
  // named after its team, as a team's own space is.
  const team = space.teamName && space.teamName !== space.title ? ` of ${space.teamName}` : ''
  return (
    <header className="space-header">
      {hub && (
        <nav className="space-hub" aria-label={`Hub ${hub.title}`}>
          <Link href={spaceHref(hub.slug)} className="space-hub-name"><Icon name="hub" size={16} />{hub.title}</Link>
          {hub.nav.map((l, i) => <Link key={i} href={l.url}>{l.title}</Link>)}
        </nav>
      )}
      <div className="space-head-row">
        <NavToggle />
        <span className="space-logo big" aria-hidden>{space.title.slice(0, 1).toUpperCase()}</span>
        <div className="space-head-text">
          <h1 className="space-title"><Link href={spaceHref(space.slug)}>{space.title}</Link></h1>
          <span className="muted space-sub">
            {space.kind === 'team' ? `Team space${team}` : 'Space'}
            {space.isHub && ' · Hub'}
            {space.hubTitle && !hub && ` · ${space.hubTitle}`}
          </span>
        </div>
        <form className="space-search" role="search" onSubmit={(e) => { e.preventDefault(); if (q.trim().length > 1) navigate(spaceHref(space.slug, `/search?q=${encodeURIComponent(q.trim())}`)) }}>
          <Icon name="search" size={18} />
          <input aria-label={`Search ${space.title}`} placeholder="Search this space" value={q} onChange={(e) => setQ(e.target.value)} />
        </form>
        <Link href={spaceHref(space.slug, '/search')} className="icon-btn space-search-btn" aria-label="Search this space" title="Search this space">
          <Icon name="search" />
        </Link>
      </div>
      {space.kind === 'communication' && space.nav.length > 0 && (
        <nav className="space-topnav" aria-label="Space links">
          {space.nav.map((l, i) => <Link key={i} href={l.url}>{l.title}</Link>)}
        </nav>
      )}
    </header>
  )
}

// SpacePage is a space screen's body: a title row with actions, then the
// content. Screens of a space use it in place of ui's Page (the space
// header already holds the navigation toggle). quiet keeps the title for
// screen readers only (the space's published home page, whose name the
// space header already says), leaving the row to the actions, or nothing.
export function SpacePage({ title, actions, children, wide, quiet }: { title: ReactNode; actions?: ReactNode; children: ReactNode; wide?: boolean; quiet?: boolean }) {
  const { space } = useSpace()
  useTitle(`${typeof title === 'string' ? title + ' - ' : ''}${space.title}`)
  return (
    <div className={`space-page${wide ? ' wide' : ''}`}>
      <div className={`space-page-head${quiet ? ' quiet' : ''}${quiet && !actions ? ' bare' : ''}`}>
        <h2 className={quiet ? 'sr-only' : undefined}>{title}</h2>
        {actions && <div className="space-page-actions">{actions}</div>}
      </div>
      {children}
    </div>
  )
}
