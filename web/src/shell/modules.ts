// Hearth's modules: each part of the suite (files, calendar, contacts,
// tasks, mail, teams, settings, admin, the dashboard) describes itself in
// one registration, and the shell builds everything shared from the list:
// the header's launcher, routing, the settings and admin pages, Home's
// sections, the search box and the Files app's extension points.
// Adding a module is writing one registration in web/src/modules and
// adding it to modules/index.ts; no other module changes
// (docs/manual/reference/modules.md).
//
// Registrations are small and load nothing heavy: every screen, section
// and tab is a lazy import (a Home section is a name in its layout's
// chunk), so the first page carries only this
// table and each module's code arrives when its route is first opened.
import { reloadOnce } from '../lib/stale'
import { createElement, useEffect, useState, type ComponentType, type FunctionComponent, type JSX, type LazyExoticComponent } from 'react'
import type { Boot, Schemas, User } from '../api/client'
import { offered } from '../lib/boot'
import type { Item } from '../screens/files/fapi'
import { loadIcons, type IconName } from '../ui/icons'
import { arrange, shown, type Arrangement } from './appOrder'
import { Loading } from '../ui/ui'

// A component, normally lazy (lazyScreen below) so its code loads on
// first use; Home's frame is the one eager screen (it is the first page
// after signing in; its layouts are chunks of their own, web/src/home).
type Ahead = { ahead?: () => void }
type Lazy<P> = (LazyExoticComponent<ComponentType<P>> | ComponentType<P>) & Ahead

// What every screen is given by the shell.
export type ScreenProps = { boot: Boot; setBoot: (b: Boot) => void; path: string }

// A settings or admin section: one entry in the Settings or Admin
// navigation, drawn at /settings/<id> or /admin/<id>.
export type Section = {
  id: string
  title: string
  icon: IconName
  // Lower first; core sections use 10, 20, ... so modules can slot in.
  order: number
  component: Lazy<ScreenProps>
  // Who sees it, when not everyone (guests have no external storage).
  visible?: (u: User) => boolean
  // An admin section a group's admin sees too (Invitations); every other
  // admin section is for Hearth's admins only.
  groupAdmins?: boolean
}

// Home (the page at /) is one of three layouts a person chooses in
// Appearance (the admins' default in Theming); each is made of sections
// the modules register.
export type HomeLayout = Schemas['Effective']['homeLayout']
export type HomeData = Schemas['HomeData']
// What a section's component is given: the layout's data (its own part
// is in it, read by the server under the section's id:
// internal/httpapi/home.go) and a way to read it again after the person
// changed something from Home.
export type SectionProps = { boot: Boot; data: HomeData; reload: () => void }
// How a section appears in one layout: the slot it sits in (each layout
// names its own: web/src/home/<layout>/Layout.tsx), its place there
// before the person arranges them (lower first), and the name of its
// component among that layout's chunk's exports
// (web/src/home/<layout>/home-<layout>.ts). The registrations carry the
// name only, so the first page holds no section's code and a layout
// nobody chose costs nothing. web/src/home/views.ts writes these.
export type SectionView = { slot: string; order: number; name: string }
// A section of Home (what a dashboard widget became): a module registers
// it once and says, per layout, where and how it shows; a layout it
// names no view for does not show it. Customize orders and hides
// sections by id, the same for every layout.
export type HomeSection = { id: string; title: string; icon: IconName; views: Partial<Record<HomeLayout, SectionView>> }
// One of a new account's first steps on Home (shown until they are
// done): a line and the app it leads to, or `upload` for Home's own file
// picker. done reads the server's answer (HomeData.started). A step
// leads into an app; making things stays inside each app (AGENTS.md).
export type FirstStep = { id: string; label: string; icon: IconName; order: number; href?: string; upload?: boolean; done: (s: HomeData['started']) => boolean }

// One search result, as the header's search box lists it. snippet: a
// passage with the matched words (marks: [start, end) in its text).
// - in: the kind it is listed under, when that is not its provider's id
//   (the index's hits: a file under files, a task under tasks).
// - key: the thing itself, so that a file found by its name and by its
//   words is one result; its address when absent.
// - date: when it was changed, sent or (an event) is; at: where in a
//   document its passage is ("Page 12", a book's chapter).
export type SearchResult = {
  href: string; title: string; sub?: string; icon: IconName; snippet?: Snippet
  in?: string; key?: string; date?: string; at?: string
}
export type Snippet = { text: string; marks: [number, number][] }

// One page of a provider's results; next asks for the page after it
// (absent on the last). The token is the server's, handed back as it was.
// note: a state of the provider worth knowing beside its results ("Search
// in contents is off"); the search page shows it with the group, also
// when the group is empty.
export type SearchPage = { items: SearchResult[]; next?: string; note?: string }
// What a page asks of a provider: how many, from where (the next of the
// page before), and paged: asked by the search's group view, which pages
// on (a provider whose order is fused from several lists, Mail and the
// contents, then ranks the same deeper lists for every page).
// kind: only this kind of the index's things; since: only what is dated
// after this moment (the index narrows by it, the rest are sifted by
// their dates, screens/search/found.ts).
export type PageAsk = { limit: number; cursor?: string; paged?: boolean; kind?: string; since?: string }

// A search provider: `local` answers at once while typing (no request);
// `remote` is asked after a pause, a page at a time. Results are listed by
// provider order; the header and the search's All view show `few` of
// each (default 8), its group view (/search?group=<id>) pages through all.
export type SearchProvider = {
  id: string
  // The heading its results are grouped under.
  name: string
  order: number
  few?: number
  local?: (term: string, ctx: SearchContext) => SearchResult[]
  remote?: (term: string, ctx: SearchContext, ask: PageAsk) => Promise<SearchPage>
  // Also asked by the launcher's find field (shell/Launcher.tsx), which
  // looks for places to go: apps and, through the providers that set
  // this, the things inside them (Files' provider does).
  launcher?: boolean
}
// apps: the ids of the person's apps (Boot.apps).
export type SearchContext = { user: User; apps: string[]; registry: Registry }

// A provider's remote from a module loaded on the first search: the
// function `name` there, asked with the term, the page and the context
// (most use the first two). One line per provider, so the modules on the
// first page stay small.
type Remote = (term: string, ask: PageAsk, ctx: SearchContext) => Promise<SearchPage>
export const lazyRemote = <K extends string, M extends Record<K, Remote>>(load: () => Promise<M>, name: K): NonNullable<SearchProvider['remote']> =>
  async (term, ctx, ask) => (await load())[name](term, ask, ctx)

// The Files app's extension points.
// - newFile: entries in Files' New menu, given the folder and Files' own
//   actions (so an entry can make a file, then reload the list).
// - openWith: what opens a file on click; the first entry that accepts a
//   file wins, by order. Its component is drawn over the folder. prepare,
//   when given, runs when a mouse or pen button goes down on the file's
//   row, ahead of the click ("press": Office starts its open request
//   then), and again as the file opens ("open", by click or key).
// - listed: work a module starts when a listing shows files it accepts,
//   given those files, once per listing after it is shown (Office prepares
//   the editor in the background). Keep it cheap: load its code lazily.
// - details: sections of a file's details pane (Sharing, Activity,
//   Versions, Comments, Tags; PDF, Picture and the rest from their
//   modules), drawn in order under the pane's preview and facts. A
//   section's code loads when it is first opened; count, when given, is
//   shown on its header from what the listing already knows (no request).
// - selection: actions on the files selected in a folder (the selection
//   bar), each a dialog given the selected items; accepts says when it
//   applies (Pictures' batch actions take only pictures). From order 70
//   on, it stands after the bar's own Move and Copy (a phone's More).
//   An entry either runs at once (run) or opens its own dialog (dialog,
//   given the folder; onDone with the item it made). ?new=<id> on a Files
//   address opens that entry's dialog (a link straight to it). visible: only when it says so (from the person's Boot).
export type NewFileContext = { folder: string; mkdir: () => void; uploadFiles: () => void; uploadFolder: () => void; reload: () => void }
export type NewFileDialogProps = { folder: string; onDone: (it: Item) => void; onClose: () => void }
export type NewFileEntry = {
  id: string; label: string; icon: IconName; order: number
  run?: (ctx: NewFileContext) => void
  dialog?: Lazy<NewFileDialogProps>
  visible?: (b: Boot) => boolean
}
// An opener that leaves for an address of its own (Office) comes back by
// the history (lib/router.tsx, goBack); one drawn over the page just calls
// onClose.
// replace: the address is the file's own (a link to it, a row of Recent
// or Favourites): an opener that goes to an address of its own takes that
// entry's place, so Back returns to where the file was chosen, not to an
// address that opens it again.
export type OpenWithProps = { item: Item; items: Item[]; onOpen: (it: Item) => void; onClose: () => void; onDetails: (it: Item) => void; replace?: boolean }
export type OpenWith = { id: string; order: number; accepts: (it: Item) => boolean; component: Lazy<OpenWithProps>; prepare?: (it: Item, when: 'press' | 'open') => void }
export type FileListed = { id: string; accepts: (it: Item) => boolean; run: (items: Item[]) => void }
export type DetailSectionProps = { item: Item; onChanged: () => void }
export type DetailSection = { id: string; label: string; order: number; accepts?: (it: Item) => boolean; count?: (it: Item) => number; component: Lazy<DetailSectionProps> }
export type SelectionDialogProps = { items: Item[]; onDone: () => void; onClose: () => void }
export type SelectionAction = { id: string; label: string; icon: IconName; order: number; accepts: (items: Item[]) => boolean; dialog: Lazy<SelectionDialogProps> }
export type FileActions = { newFile?: NewFileEntry[]; openWith?: OpenWith[]; details?: DetailSection[]; selection?: SelectionAction[]; badges?: FileBadge[]; listed?: FileListed[] }

// A small mark another module puts on rows of Files' list (PDF: "Sign"
// on PDFs that need a signature). load gets the listed items it accepts
// and answers in one request for all of them, never one per row; its code
// is loaded only when a listing has such items.
export type Badge = { label: string; icon: IconName; title: string }
export type FileBadge = { id: string; order: number; accepts: (it: Item) => boolean; load: (items: Item[]) => Promise<Map<number, Badge>> }

// A side panel opened from a button in the header, beside whatever app is
// open (the Copilot). It stays open as the person moves between apps.
// visible: only when it says so (from the person's Boot).
// minimise hides the panel and keeps it as it is (Shell.tsx), for
// opening something under it where it covers the app.
export type PanelProps = { boot: Boot; path: string; onClose: () => void; minimise: () => void }
export type HeaderPanel = { id: string; label: string; icon: IconName; order: number; component: Lazy<PanelProps>; visible?: (b: Boot) => boolean }

// A fixed entry of a module's left navigation.
// also: a second address whose pages belong to this entry (a request's
// own page under Requests). visible leaves an entry out for people whose
// account cannot use it (a guest sends no signing requests); HostedNav
// asks it.
export type NavEntry = { id: string; title: string; icon: IconName; href: string; also?: string; visible?: (b: Boot) => boolean }

// The groups the apps are listed under, in the launcher's "All apps".
// Every app but the dashboard names one; the dashboard's default order
// follows the same groups (docs/decisions.md, "How the apps
// are organised").
// Media holds the places people look at and listen to things: Photos
// now (Maintainer, 2026-11-24: a group of its own), music and video later.
export type AppGroup = 'communicate' | 'organise' | 'work' | 'media' | 'tools'
export const appGroups: { id: AppGroup; caption: string }[] = [
  { id: 'communicate', caption: 'Communicate' },
  { id: 'organise', caption: 'Organise' },
  { id: 'work', caption: 'Work' },
  { id: 'media', caption: 'Media' },
  { id: 'tools', caption: 'Tools' },
]

// What a module shows inside another module instead of being an app of
// its own (the Library in Files, Signing in PDF): the host lists the
// entries in its navigation, under the caption when there is one, and
// draws the view in its own frame while an address under `path` is open.
// The host asks the registry (hosted, hostedFor); it never names its
// guests.
export type Hosted = {
  // The host module's id.
  host: string
  caption?: string
  // The addresses it owns, under the host's route ('/pdf/signing').
  path: string
  nav: NavEntry[]
  view: Lazy<ScreenProps>
}

// An address a module had before it moved: `from` and everything under
// it opens the same place under `to` (only `from` itself when `exact`),
// with its query kept, so links in old notifications, bookmarks and mail
// keep working. The shell follows these before it looks for a screen.
export type Moved = { from: string; to: string; exact?: boolean }

// One group of the launcher's "All apps": its caption and its apps.
// (Nothing that can be made is listed with the apps: making things is
// Files' own New menu, fileActions.newFile; Maintainer, 2026-11-25.)
export type MenuGroup = { id: AppGroup; caption: string; apps: HearthModule[] }

// A module's registration.
export type HearthModule = {
  id: string
  name: string
  // The name the header shows on a phone when the whole one does not fit
  // beside its buttons even at body size (Administration on an iPhone
  // SE), before it falls back to the app's icon (shell/CurrentApp.tsx).
  short?: string
  icon: IconName
  // The route it owns: the path and everything under it ('part' modules
  // have none).
  route?: string
  // Its place among the apps, lower first: the launcher shows the first
  // apps in this order, and its "All apps" keeps it inside each group.
  // The everyday apps come first whatever their group, so the launcher's
  // short view holds them.
  order: number
  // The launcher's group in "All apps": every app but the dashboard has
  // one; a 'part' has none.
  group?: AppGroup
  // What it shows inside another module (see Hosted).
  hosted?: Hosted
  // The addresses it used to have (see Moved).
  moved?: Moved[]
  // 'app': listed in the launcher when the server lists it for
  // the person (Boot.apps). The server's list is per person, so a module
  // shown to some people only (guests have no mail; Spaces will show only
  // to people in a team with a space) needs nothing here: the server
  // leaves it out of the others' lists. 'page':
  // reached from the account card (settings, admin), never in the launcher.
  // 'part': no screen of its own, only settings sections, Home's sections, search or file
  // actions in other screens (theming).
  kind: 'app' | 'page' | 'part'
  // Addresses of an app that open without the app being the person's: what
  // begins with this is asked of the app's screen, and so of the server (a
  // space everyone may read, whose link reached someone in no space).
  reach?: string
  // Who may open a page module at all (admin).
  visible?: (u: User) => boolean
  // Whether a 'part' with a screen of its own is there for the person at
  // all (the Copilot: set up, on, and not a guest). An app needs none:
  // the server's list says it. A part it says no for is not in its host's
  // navigation either (hosted); its settings stay.
  available?: (b: Boot) => boolean
  screen?: Lazy<ScreenProps>
  // The fixed entries of its left navigation (views such as Recent or
  // Trash); collections that come from data (calendars, address books)
  // are drawn by the screen itself below these.
  nav?: NavEntry[]
  settings?: Section[]
  admin?: Section[]
  sections?: HomeSection[]
  firstSteps?: FirstStep[]
  search?: SearchProvider[]
  fileActions?: FileActions
  panels?: HeaderPanel[]
  // describe says in words what a path of this module shows ("Files,
  // folder /Projects"), for a panel that works on "this" (the Copilot).
  describe?: (path: string) => string
  // opened is the file a path of this module has open, for the Copilot's
  // book tools ("in this book"): the reader's /reader/<id>, the PDF
  // workspace's /pdf/<id>.
  opened?: (path: string) => OpenedFile | undefined
}

/** OpenedFile is a file open in an app, by its id. */
export type OpenedFile = { file: number; in: 'reader' | 'pdf' }

// byOrder sorts anything with an order, stable for equal orders.
const byOrder = <T extends { order: number }>(xs: T[]) => [...xs].sort((a, b) => a.order - b.order)

// Registry answers the shell's questions over a fixed list of modules.
// It is a plain object built once (modules/index.ts), not a global that
// modules write into, so the list is explicit and tests can build their
// own.
export class Registry {
  // Every module, those of apps switched off on this server too:
  // Administration's sections stay, and an address says its app is off.
  readonly all: HearthModule[]
  // Hearth's own order of the apps: every app's id, as registered. It is
  // what the admins' "Reset" puts back (and what the migration wrote).
  readonly defaultOrder: string[]
  constructor(modules: HearthModule[]) {
    const ids = new Set<string>()
    for (const m of modules) {
      if (ids.has(m.id)) throw new Error(`module ${m.id} registered twice`)
      ids.add(m.id)
    }
    this.all = byOrder(modules)
    this.defaultOrder = this.all.filter((m) => m.kind === 'app' && m.route).map((m) => m.id)
  }

  // modules are the ones this server offers (Boot.off: Administration,
  // Apps). Everything below asks here, so an app that is off is gone from
  // every list at once.
  get modules(): HearthModule[] {
    return this.all.filter((m) => offered(m.id))
  }

  // allApps are the apps the person has, hidden ones too: the server's
  // list (Boot.apps) decides which, the registrations how they look, and
  // the order is the person's own (Boot.theming.apps; the registrations'
  // for an app it does not name). `order` is given by a caller that must
  // follow a change at once (the header, after Appearance saved one).
  allApps(boot: Boot, order: Arrangement | undefined = boot.theming?.apps): HearthModule[] {
    const listed = new Map(boot.apps.map((a) => [a.id, a]))
    return arrange(this.modules.filter((m) => m.kind === 'app' && m.route && listed.has(m.id)).map((m) => ({ ...m, name: listed.get(m.id)!.name })), order)
  }

  // apps are the ones the launcher shows: allApps
  // without those the person (or, by default, the admins) hid. A hidden
  // app still opens by its address and from search.
  apps(boot: Boot, order: Arrangement | undefined = boot.theming?.apps): HearthModule[] {
    return shown(this.allApps(boot, order), order)
  }

  // moduleFor is the module that owns a path (the longest matching
  // route), if the person may open it.
  moduleFor(path: string, boot: Boot): HearthModule | undefined {
    let best: HearthModule | undefined
    for (const m of this.modules) {
      if (!m.route || !m.screen) continue
      const hit = m.route === '/' ? path === '/' : path === m.route || path.startsWith(m.route + '/')
      if (!hit || (best?.route && best.route.length >= m.route.length)) continue
      if (m.kind === 'app' && !boot.apps.some((a) => a.id === m.id) && !(m.reach && path.startsWith(m.reach))) continue
      if (m.visible && !(boot.user && m.visible(boot.user))) continue
      if (m.available && !m.available(boot)) continue
      best = m
    }
    return best
  }

  // menu is the launcher's "All apps" below the dashboard: the groups in
  // their order, each with its apps in the apps' order. An empty group is
  // left out.
  menu(boot: Boot, order: Arrangement | undefined = boot.theming?.apps): MenuGroup[] {
    const apps = this.apps(boot, order)
    return appGroups.map((g) => ({ ...g, apps: apps.filter((m) => m.group === g.id) })).filter((g) => g.apps.length > 0)
  }

  // movedTo is where a path that has moved now is, if it has.
  movedTo(path: string): string | undefined {
    for (const m of this.modules) {
      for (const v of m.moved ?? []) {
        if (path === v.from) return v.to
        if (!v.exact && path.startsWith(v.from + '/')) return v.to + path.slice(v.from.length)
      }
    }
    return undefined
  }

  // hosted is what other modules show inside a host for this person, in
  // the modules' order; hostedFor the one that owns a path, if any.
  hosted(host: string, boot: Boot): Hosted[] {
    return this.modules.flatMap((m) => (m.hosted?.host === host && (m.available?.(boot) ?? true) ? [m.hosted] : []))
  }
  hostedFor(host: string, path: string, boot: Boot): Hosted | undefined {
    return this.hosted(host, boot).find((h) => path === h.path || path.startsWith(h.path + '/'))
  }

  // Settings and admin sections over every module, in order. A person's
  // settings leave out the sections of apps they do not have (apps: the
  // ids of Boot.apps): Talk's when Talk is off, for one.
  settings(u: User, apps: string[]): Section[] {
    return byOrder(this.modules.flatMap((m) => (m.kind === 'app' && !apps.includes(m.id) ? [] : m.settings ?? []))).filter((s) => !s.visible || s.visible(u))
  }
  // own: Administration's own sections (screens/admin/sections.ts), which
  // its lazy screen passes in so they stay off the first page.
  admin(u: User, own: Section[] = []): Section[] {
    return byOrder([...own, ...this.all.flatMap((m) => m.admin ?? [])]).filter((s) => (u.isAdmin || s.groupAdmins) && (!s.visible || s.visible(u)))
  }

  // contributing are the modules that add to Home for this person: the
  // apps they have and have not hidden (Appearance, Apps), and the parts.
  private contributing(boot: Boot): HearthModule[] {
    const hidden = boot.theming?.apps.hidden
    return this.mine(boot).filter((m) => m.kind !== 'app' || !hidden?.includes(m.id))
  }

  // mine are the apps the person has, and the parts.
  private mine(boot: Boot): HearthModule[] {
    return this.modules.filter((m) => m.kind !== 'app' || boot.apps.some((a) => a.id === m.id))
  }

  // homeSections are Home's sections for one layout, in the modules' order.
  homeSections(boot: Boot, layout: HomeLayout): HomeSection[] {
    return this.contributing(boot).flatMap((m) => m.sections ?? []).filter((s) => s.views[layout])
      .sort((a, b) => a.views[layout]!.order - b.views[layout]!.order)
  }

  firstSteps(boot: Boot): FirstStep[] {
    return byOrder(this.contributing(boot).flatMap((m) => m.firstSteps ?? []))
  }

  search(boot: Boot): SearchProvider[] {
    return byOrder(this.mine(boot).flatMap((m) => m.search ?? []))
  }

  // panels are the header's panel buttons, from the apps the person has
  // and the parts.
  panels(boot: Boot): HeaderPanel[] {
    return byOrder(this.mine(boot).flatMap((m) => m.panels ?? [])).filter((p) => !p.visible || p.visible(boot))
  }

  // describe is what the person has open, in words: the owning module's
  // own description, or its name.
  describe(path: string, boot: Boot): string {
    const m = this.moduleFor(path, boot)
    if (!m) return ''
    return m.describe?.(path) ?? m.name
  }

  // opened is the file the person has open at a path, if its module
  // says so.
  opened(path: string, boot: Boot): OpenedFile | undefined {
    return this.moduleFor(path, boot)?.opened?.(path)
  }

  newFile(boot: Boot | null): NewFileEntry[] {
    return byOrder(this.modules.flatMap((m) => m.fileActions?.newFile ?? [])).filter((n) => !n.visible || (boot !== null && n.visible(boot)))
  }
  openWith(it: Item): OpenWith | undefined {
    return byOrder(this.modules.flatMap((m) => m.fileActions?.openWith ?? [])).find((o) => o.accepts(it))
  }
  fileListed(): FileListed[] {
    return this.modules.flatMap((m) => m.fileActions?.listed ?? [])
  }
  fileBadges(): FileBadge[] {
    return byOrder(this.modules.flatMap((m) => m.fileActions?.badges ?? []))
  }
  detailSections(it: Item): DetailSection[] {
    return byOrder(this.modules.flatMap((m) => m.fileActions?.details ?? [])).filter((t) => !t.accepts || t.accepts(it))
  }
  selectionActions(items: Item[]): SelectionAction[] {
    return items.length ? byOrder(this.modules.flatMap((m) => m.fileActions?.selection ?? [])).filter((a) => a.accepts(items)) : []
  }
}

// lazyScreen loads a component on first use, with the app icons
// (ui/icons.tsx) it will draw. Registrations use it, or lazyNamed, for
// every lazy component.
//
// It does not suspend: until the code is there it draws the spinner
// itself and then the component, with no Suspense boundary in between.
// React holds back content that replaces a Suspense fallback until 300 ms
// after the fallback appeared (it batches reveals), so a screen behind
// React.lazy appeared about 300 ms after its code and data had arrived
// (measured: a folder's list was asked for at 440 ms, its code there at
// 145 ms). Once loaded, the component draws at once on every later use.
//
// ahead fetches the code before its use (the launcher, as the pointer rests
// on an app); what fails then is asked for again when it is opened.
export function lazyScreen<P>(load: () => Promise<{ default: ComponentType<P> }>): FunctionComponent<P> & Ahead {
  let loaded: ComponentType<P> | null = null
  let loading: Promise<unknown> | null = null
  const start = () => (loading ??= Promise.all([load(), loadIcons()]).then(([m]) => { loaded = m.default }))
  function LazyScreen(props: P) {
    const [, setReady] = useState(false)
    const [error, setError] = useState<unknown>(null)
    useEffect(() => {
      if (loaded) return
      let live = true
      // A failed load (a deploy replaced the chunk): the page is loaded
      // again at this address, once (lib/stale.ts); the next try starts
      // the fetch anew.
      start().then(() => live && setReady(true), (e) => { loading = null; if (live && !reloadOnce()) setError(e) })
      return () => { live = false }
    }, [])
    // What a load of the page did not mend goes to the shell's Guard,
    // which draws it as a message.
    if (error) throw error
    return loaded ? createElement(loaded as ComponentType<P & JSX.IntrinsicAttributes>, props as P & JSX.IntrinsicAttributes) : createElement(Loading)
  }
  return Object.assign(LazyScreen, { ahead: () => { start().catch(() => { loading = null }) } })
}

// lazyNamed is lazyScreen for one named export of a module, for
// registrations whose component is not the file's default export.
export function lazyNamed<P, M extends Record<string, unknown>>(load: () => Promise<M>, name: keyof M): FunctionComponent<P> {
  return lazyScreen(() => load().then((m) => ({ default: m[name] as ComponentType<P> })))
}
