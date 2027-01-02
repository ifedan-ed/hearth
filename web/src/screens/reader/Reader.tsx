// The reader's screen: /reader/<file id> reads that EPUB or PDF, or plays
// that audiobook (audio/Audiobook.tsx, a screen of its own) (the
// Library, Library.tsx, is a view inside Files): a bar (back, the title and
// how far through, then Contents, Find, Highlights, Text and display, Read
// aloud and More), the book or PDF, a side panel (a sheet from the bottom
// on a phone) with the contents, one's highlights or Find, the selection
// bar by selected text (SelectionBar.tsx), and the read-aloud player. Read aloud starts from the first sentence on
// screen, from a selection (Read from here on the highlight bar), and,
// while it reads, from any sentence clicked or tapped: a tap moves
// reading without taking selecting away (a drag or a long press still
// selects, and a highlight still opens).
import { inApp } from '../../lib/inApp'
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type RefObject } from 'react'
import { useDark } from '../../lib/dark'
import { useMedia } from '../../lib/media'
import { goBack, navigate, useSearch } from '../../lib/router'
import { useTitle } from '../../lib/title'
import { lazyScreen, type ScreenProps } from '../../shell/modules'
import { AppFrame, AppSidebar } from '../../ui/layout'
import { Icon } from '../../ui/icons'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { NoAccess } from '../../shell/noaccess'
import { Button, Dialog, ErrorText, IconButton, Loading, ask, toast, useAction } from '../../ui/ui'
import { urls } from '../files/fapi'
import { parent, routeOf } from '../files/paths'
import { useAloud } from './aloud'
import { COLORS, langOf, readerApi, STYLES, type Bookmark, type Color, type EpubAnchor, type EpubPosition, type Mark, type Opened, type PdfAnchor, type PdfPosition, type ReaderSettings, type Style } from './api'
import { Display } from './Display'
import { Export } from './Export'
import { asZoom, clampZoom, stepZoom, type Zoom } from './layout'
import { SelectionBar, STYLE_LOOK } from './SelectionBar'
import { FindBar } from './FindBar'
import { flashWhenSeen } from './flash'
import { foundNth } from './text'
import type { Entry, Found, From, PdfEntry, Selected, ViewHandle } from './view'
import { ZoomControl } from './Zoom'
import './reader.css'
import '../../ui/shared.css'

const Epub = lazyScreen(() => import('./Epub'))
// An audiobook's screen and player: fetched when one is opened, never
// before (audio/player.ts).
const Audiobook = lazyScreen(() => import('./audio/Audiobook'))
const Pdf = lazyScreen(() => import('./Pdf'))
const Find = lazy(() => import('./Find'))
const Print = lazy(() => import('../pdf/print/Print').then((m) => ({ default: m.Print })))
// The contents as a tree one can fold and filter (ui/outline), fetched
// when Contents first opens.
// (Typed as the module's own component: lazy() drops its type parameter.)
const OutlineTree = lazy(() => import('../../ui/outline/OutlineTree')) as unknown as typeof import('../../ui/outline/OutlineTree').default
// Look up's popover, fetched when its button is first pointed at.
const lookupChunk = () => import('./Lookup')
const Lookup = lazy(lookupChunk)

export default function ReaderRoute({ path }: ScreenProps) {
  const id = Number(path.split('/')[2])
  // /reader itself is the Library's old address: the shell sends it on
  // (modules/reader.ts, moved).
  if (!id) return null
  return <Reading key={id} id={id} />
}

const SPEEDS = [0.75, 1, 1.25, 1.5, 1.75, 2]

// The side panel's names.
const PANELS = { '': '', toc: 'Contents', marks: 'Highlights', find: 'Find' } as const

function Reading({ id }: { id: number }) {
  const [opened, setOpened] = useState<Linked | null>(null)
  const [settings, setSettings] = useState<ReaderSettings | null>(null)
  const [marks, setMarks] = useState<Mark[]>([])
  const [error, setError] = useState<unknown>(null)
  const [panel, setPanel] = useState<'' | 'toc' | 'marks' | 'find'>('')
  // The places a search found and the one open (the find bar's).
  const [hits, setHits] = useState<{ found: Found[]; at: number; more: boolean } | null>(null)
  // The More menu, open at a point under its button.
  const [more, setMore] = useState<{ x: number; y: number } | null>(null)
  // A narrow phone: Find and Read aloud go into More, so the bar keeps
  // its title readable with 44 px targets.
  const narrow = useMedia('(max-width: 479px)')
  // Room in the bar for a PDF's zoom control (else it is in Text and
  // display, and two fingers zoom).
  const wide = useMedia('(min-width: 800px)')
  // Auto reads in Hearth's own light or dark, and follows it as it changes.
  const appDark = useDark()
  const [where, setWhere] = useState<{ percent: number; label: string }>({ percent: 0, label: '' })
  const [selected, setSelected] = useState<Selected | null>(null)
  const [editing, setEditing] = useState<Mark | null>(null)
  // The words being looked up and where they were on screen.
  const [look, setLook] = useState<{ text: string; rect: DOMRect } | null>(null)
  // A PDF's zoom as chosen (kept with one's place), and the factor it
  // comes to on this screen (a fit's depends on the window).
  const [zoom, setZoom] = useState<Zoom>(1)
  const [shown, setShown] = useState(1)
  // A PDF's outline, once pdf.js has read it (a book's comes with it).
  const [outline, setOutline] = useState<PdfEntry[]>([])
  const [bookmarks, setBookmarks] = useState<Bookmark[]>([])
  // The places a link inside the file (or a Contents entry) moved away
  // from, the last on top: Back returns to it, as a book reader's does.
  const [jumps, setJumps] = useState<{ position: unknown; label: string }[]>([])
  // The style new highlights take: the last one chosen, on this device.
  const [style, setStyle] = useState<Style>(() => lastStyle())
  const view = useRef<ViewHandle>(null)
  const [printing, setPrinting] = useState(false)
  // came is the link the book stands by; a link to another place in it
  // begins the view anew there (begun).
  const search = useSearch()
  const came = useRef(search)
  const [begun, setBegun] = useState(0)

  useEffect(() => {
    let live = true
    Promise.all([readerApi.open(id), readerApi.settings()]).then(([o, s]) => {
      if (!live) return
      // Opened by a link to a place (the hub's ?mark=, ?page=, ?chapter=):
      // there rather than where one last was.
      came.current = location.search
      const at = linked(o, new URLSearchParams(came.current))
      setOpened(at)
      // A search opened the book away from where one was reading: Back
      // returns there, as after a link inside the book.
      const was = o.progress.position as EpubPosition | null
      if (at.near && was && o.progress.percent > 0) {
        setJumps([{ position: was, label: `${o.chapters?.[was.chapter]?.title || `Part ${was.chapter + 1}`} · ${Math.round(o.progress.percent)}%` }])
      }
      if (o.kind === 'pdf') setZoom(asZoom((o.progress.position as { zoom?: unknown } | null)?.zoom) ?? 1)
      setMarks(o.marks)
      setBookmarks((o.bookmarks ?? []) as Bookmark[])
      setSettings(s)
      setWhere({ percent: o.progress.percent, label: '' })
    }, (e) => live && setError(e))
    return () => { live = false }
  }, [id])
  useTitle(opened?.title)
  // A highlight opened from Library flashes once when it is on screen.
  const flashing = (opened as Linked | null)?.mark
  useEffect(() => {
    if (flashing) return flashWhenSeen(flashing, () => view.current?.scroller() ?? null)
  }, [flashing])

  // The system's player shows the book (the lock screen, headphones).
  const playing = useMemo(() => (opened ? { title: opened.title, artist: (opened as { author?: string }).author, cover: urls.preview(opened.file.path, 512) + '&v=' + opened.file.etag } : undefined), [opened])
  const aloud = useAloud(settings?.speed ?? 1, () => view.current?.scroller() ?? null, playing)
  // A view drawn anew has lost what the old one was reading aloud.
  const stopRef = useRef(aloud.stop)
  stopRef.current = aloud.stop
  const onAnew = useCallback(() => stopRef.current(), [])
  const onSelect = useCallback((s: Selected | null) => setSelected(s), [])
  // onJump keeps the place before a link moves the view (at most 50).
  const onJump = useCallback(() => {
    const p = view.current?.place()
    if (p) setJumps((j) => [...j.slice(-49), { position: p.position, label: p.label }])
  }, [])
  // A link to a place in the book already open (the Copilot's, a search's).
  useEffect(() => {
    if (!opened || search === came.current) return
    came.current = search
    const here = view.current?.place()
    const o: Linked = { ...opened, marks, link: undefined, words: undefined, near: undefined, mark: undefined, progress: { ...opened.progress, position: here?.position ?? opened.progress.position } }
    const at = linked(o, new URLSearchParams(search))
    if (at === o) return
    onJump()
    onAnew()
    setOpened(at)
    setBegun((n) => n + 1)
  }, [search, opened, marks, onJump, onAnew])
  // Told every frame one scrolls; the bar changes only when what it shows
  // does, so scrolling renders nothing else.
  const onPosition = useCallback((percent: number, label: string) => setWhere((w) => {
    const p = Math.round(percent * 10) / 10
    return w.label === label && w.percent === p ? w : { percent: p, label }
  }), [])
  const onZoom = useCallback((z: Zoom) => setZoom(typeof z === 'number' ? clampZoom(z) : z), [])
  // A PDF's zoom keys, as a browser's own (which they stand in for over
  // the pages): Ctrl or Cmd with + or = in, - out, 0 back to 100 %.
  const shownRef = useRef(shown)
  shownRef.current = shown
  const pdf = opened?.kind === 'pdf'
  useEffect(() => {
    if (!pdf) return
    const key = (e: KeyboardEvent) => {
      if (!(e.ctrlKey || e.metaKey) || e.altKey) return
      const z = e.key === '+' || e.key === '=' ? stepZoom(shownRef.current, 1) : e.key === '-' || e.key === '_' ? stepZoom(shownRef.current, -1) : e.key === '0' ? 1 : null
      if (z === null) return
      e.preventDefault()
      onZoom(z)
    }
    window.addEventListener('keydown', key)
    return () => window.removeEventListener('keydown', key)
  }, [pdf, onZoom])
  // A tap reads from there while reading: one function for the views'
  // whole life (the views are memoised), which asks for what is current.
  const tapRef = useRef<((from: From) => void) | undefined>(undefined)
  const onTap = useCallback((from: From) => tapRef.current?.(from), [])
  // Find's search in the browser, for a PDF the index has not read yet:
  // the view's own (one function for Find's whole life).
  const findLocal = useCallback((words: string, signal: AbortSignal, onFound: (found: Found[], done: boolean) => void) => {
    const run = view.current?.findLocal
    if (run) run(words, signal, onFound)
    else onFound([], true)
  }, [])

  // Only the newest change's answer is taken: an earlier one, come late,
  // would put the later change back.
  const asked = useRef(0)
  const saveSettings = async (patch: Partial<ReaderSettings>) => {
    if (!settings) return
    const n = ++asked.current
    const next = { ...settings, ...patch }
    setSettings(next)
    try {
      const saved = await readerApi.saveSettings(next)
      if (n === asked.current) setSettings(saved)
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Not saved')
    }
  }

  const highlight = useAction(async (color: Color, withNote: boolean) => {
    if (!selected) return
    // A book's highlight carries its chapter's title, for the hub.
    const anchor = 'chapter' in selected.anchor ? { ...selected.anchor, label: opened?.chapters?.[selected.anchor.chapter]?.title || undefined } : selected.anchor
    const m = await readerApi.addMark(id, anchor, selected.quote, color, style)
    setMarks((ms) => [...ms, m])
    getSelection()?.removeAllRanges()
    setSelected(null)
    if (withNote) setEditing(m)
  })

  const chooseStyle = (st: Style) => {
    setStyle(st)
    try { localStorage.setItem('reader-style', st) } catch { /* private window */ }
  }

  // bookmark keeps the place on screen, or takes away the bookmark
  // already there.
  // (where.percent: worked out again as one moves on.)
  const now = where.percent >= 0 ? view.current?.place() : null
  const here = now ? bookmarks.find((b) => samePlace(b, now)) : undefined
  const bookmark = useAction(async () => {
    if (here) {
      await readerApi.deleteBookmark(id, here.id)
      setBookmarks((bs) => bs.filter((b) => b.id !== here.id))
      return
    }
    const p = view.current?.place()
    if (!p) return
    const b = await readerApi.addBookmark(id, p.position, p.percent, p.label)
    setBookmarks((bs) => [...bs, b])
  })

  const back = () => goBack(opened ? routeOf(parent(opened.file.path)) : '/files/library')

  if (error) return <AppFrame className="reader"><div className="reader-content reader-message"><NoAccess what="file" error={error}><Button onClick={() => navigate('/files/library')}>Library</Button></NoAccess></div></AppFrame>
  if (!opened || !settings) return <AppFrame className="reader"><div className="reader-content"><Loading /></div></AppFrame>
  if (opened.kind === 'audiobook') {
    return <Suspense fallback={<AppFrame className="reader"><div className="reader-content"><Loading /></div></AppFrame>}><Audiobook opened={opened} back={back} /></Suspense>
  }

  const epub = opened.kind === 'epub'
  // The colours the column is read in: Auto is light or dark as Hearth is.
  const theme = settings.theme === 'auto' ? (appDark ? 'dark' : 'light') : settings.theme
  const reading = aloud.state !== 'idle'
  // readFrom reads from a place: a tap while reading, or a selection.
  const readFrom = (from: From) => {
    const source = view.current?.readSource(from)
    if (source) void aloud.jump(source)
  }
  tapRef.current = reading ? readFrom : undefined
  const props = { opened, marks, ref: view, onSelect, onMark: setEditing, onPosition, onTap, onJump }
  const toggleAloud = () => {
    const source = reading ? null : view.current?.readSource()
    if (reading) aloud.stop()
    else if (source) aloud.start(source)
  }
  // copySelection copies the selected words, as the system's own Copy
  // would, and lets the selection go.
  const copySelection = () => {
    if (!selected) return
    navigator.clipboard.writeText(selected.quote).then(() => toast('Copied'), () => toast('Not copied'))
    getSelection()?.removeAllRanges()
    setSelected(null)
  }
  // A PDF on screen can be printed (the app's web view prints nothing).
  // The position is told once it is there.
  const printable = pdf && !inApp && where.label !== '' ? view.current?.pdf?.() : null
  // More: the place's bookmark, what a narrow phone keeps out of the bar,
  // and the ways out to all highlights and the file's folder.
  const moreActions: MenuAction[] = [
    { label: 'Bookmark', icon: 'flag', checked: !!here, run: () => void bookmark.run() },
    { label: 'Find', icon: 'search', hidden: !narrow, run: () => setPanel('find') },
    { label: reading ? 'Stop reading' : 'Read aloud', icon: 'speak', hidden: !narrow || !settings.speech, run: toggleAloud },
    { label: 'Print', icon: 'print', hidden: !printable, run: () => setPrinting(true) },
    'sep',
    { label: 'All highlights', icon: 'highlighter', run: () => navigate('/files/library/highlights') },
    { label: 'Show in Files', icon: 'folder', run: () => navigate(routeOf(parent(opened.file.path))) },
  ]
  // lookUp opens Look up on the selection and lets the selection go (a
  // phone's own callout would cover the sheet).
  const lookUp = () => {
    if (!selected) return
    setLook({ text: selected.quote, rect: selected.rect })
    getSelection()?.removeAllRanges()
    setSelected(null)
  }
  const readSelection = () => {
    if (!selected) return
    readFrom(selected.from)
    getSelection()?.removeAllRanges()
    setSelected(null)
  }

  return (
    <AppFrame className={`reader theme-${theme} width-${settings.width} face-${settings.face ?? 'original'} margins-${settings.margins ?? 'normal'}${epub && settings.flow === 'pages' ? ' flow-pages' : ''}`}>
      <div className={`reader-content${reading ? ' aloud' : ''}`} style={{ ['--reader-size' as string]: `${settings.fontSize}px`, ['--reader-leading' as string]: String(settings.lineHeight ?? 1.65) }}>
        <div className="reader-bar">
          {!inApp && <IconButton icon="back" label="Back" onClick={back} />}
          <div className="reader-title">
            <span className="reader-name" title={opened.title}>{opened.title}</span>
            <span className="reader-where">
              {here && <span className="reader-here" title="Bookmarked"><Icon name="flag" size={12} label="Bookmarked" /></span>}
              {where.label ? where.label + ' · ' : ''}{Math.round(where.percent)}%
            </span>
          </div>
          <div className="reader-actions">
            {(epub || outline.length > 0) && <IconButton icon="toc" label="Contents" aria-pressed={panel === 'toc'} onClick={() => setPanel(panel === 'toc' ? '' : 'toc')} />}
            {!narrow && <IconButton icon="search" label="Find" aria-pressed={panel === 'find'} onClick={() => setPanel(panel === 'find' ? '' : 'find')} />}
            <IconButton icon="highlighter" label="Highlights" aria-pressed={panel === 'marks'} onClick={() => setPanel(panel === 'marks' ? '' : 'marks')} />
            {!epub && wide && <ZoomControl zoom={zoom} shown={shown} onZoom={onZoom} />}
            <Display settings={settings} epub={epub} zoom={epub || wide ? undefined : { zoom, shown, onZoom }} onChange={(p) => {
              // Scroll and Pages are drawn by a new view: it starts where one is.
              const here = p.flow ? view.current?.place() : null
              // (Not at the words a search opened it at, once more.)
              if (p.flow) onAnew()
              if (here) setOpened((o) => (o ? { ...o, words: undefined, near: undefined, progress: { ...o.progress, position: here.position } } : o))
              void saveSettings(p)
            }} />
            {settings.speech && !narrow && <IconButton icon="speak" label="Read aloud" aria-pressed={reading} onClick={toggleAloud} />}
            <IconButton icon="more" label="More" aria-haspopup="menu" aria-expanded={!!more}
              onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setMore(more ? null : { x: r.right, y: r.bottom + 4 }) }} />
          </div>
        </div>
        <div className="reader-progress" role="progressbar" aria-label="Read" aria-valuenow={Math.round(where.percent)} aria-valuemin={0} aria-valuemax={100}>
          <span style={{ width: `${where.percent}%` }} />
        </div>
        {printable && (
          <Suspense fallback={null}>
            <Print doc={printable} page={() => (view.current?.place()?.position as PdfPosition | undefined)?.page ?? 1}
              open={printing} onAsk={() => setPrinting(true)} onClose={() => setPrinting(false)} />
          </Suspense>
        )}
        {more && <RowMenu at={more} close={() => setMore(null)} actions={moreActions} />}
        {jumps.length > 0 && (
          <button type="button" className="reader-back" aria-label={`Back to ${jumps[jumps.length - 1].label}`} onClick={() => {
            const to = jumps[jumps.length - 1]
            setJumps((j) => j.slice(0, -1))
            view.current?.goToPlace(to.position as never)
          }}><Icon name="back" size={16} /><span>Back</span></button>
        )}
        {hits && panel !== 'find' && hits.found.length > 1 && (
          <FindBar at={hits.at} of={hits.found.length} more={hits.more}
            onStep={(d) => {
              const at = hits.at + d
              setHits({ ...hits, at })
              view.current?.goToFound(hits.found[at], foundNth(hits.found, at))
            }}
            onClose={() => {
              setHits(null)
              // The found words' marks go with it (text.ts showFound).
              ;(CSS as unknown as { highlights?: Map<string, unknown> }).highlights?.delete('reader-found')
            }} />
        )}
        <Suspense fallback={<Loading />}>
          {epub ? <Epub {...props} key={`${settings.flow} ${begun}`} look={`${settings.fontSize} ${settings.lineHeight} ${settings.face} ${settings.margins}`} flow={settings.flow === 'pages' ? 'pages' : 'scroll'} reading={reading} /> : <Pdf {...props} key={begun} onAnew={onAnew} zoom={zoom} onZoom={onZoom} onShown={setShown} aloud={settings.speech} onContents={setOutline} dark={theme === 'dark'} />}
        </Suspense>
        {selected && !editing && !look && (
          <SelectionBar rect={selected.rect} busy={highlight.busy} style={style} onStyle={chooseStyle} onColor={(c) => void highlight.run(c, false)} onNote={() => void highlight.run('yellow', true)}
            onLookup={lookUp} onLookupNear={() => void lookupChunk()} onCopy={copySelection} onRead={settings.speech ? readSelection : undefined} />
        )}
        {look && (
          <Suspense fallback={null}>
            <Lookup text={look.text} rect={look.rect} from={epub ? langOf(opened.language) : undefined} to={settings.translateTo ?? 'es'}
              onTo={(l) => void saveSettings({ translateTo: l })} onClose={() => setLook(null)} />
          </Suspense>
        )}
        <ErrorText error={highlight.error || bookmark.error || aloud.error} />
        {reading && (
          <div className="reader-player" role="group" aria-label="Read aloud">
            <IconButton icon="skipPrevious" label="Previous sentence" onClick={() => aloud.skip(-1)} />
            {aloud.state === 'paused'
              ? <IconButton icon="play" label="Resume" onClick={aloud.resume} />
              : <IconButton icon="pause" label="Pause" disabled={aloud.state === 'loading'} onClick={aloud.pause} />}
            <IconButton icon="skipNext" label="Next sentence" onClick={() => aloud.skip(1)} />
            <IconButton icon="stop" label="Stop reading" onClick={aloud.stop} />
            <select aria-label="Speed" value={settings.speed} onChange={(e) => void saveSettings({ speed: Number(e.target.value) })}>
              {SPEEDS.map((s) => <option key={s} value={s}>{s}×</option>)}
            </select>
            {aloud.state === 'loading' && <span className="muted reader-player-wait">Loading…</span>}
          </div>
        )}
      </div>
      {panel && (
        <AppSidebar title={PANELS[panel]} label={PANELS[panel]} onClose={() => setPanel('')}>
          {panel === 'find'
            ? <Suspense fallback={<Loading />}><Find id={id} epub={epub} chapters={(opened.chapters ?? []).map((c) => c.title)} local={findLocal}
              onPick={(found, at, more) => { setHits({ found, at, more }); view.current?.goToFound(found[at], foundNth(found, at)); if (matchMedia('(max-width: 1023px)').matches) setPanel('') }} /></Suspense>
            : panel === 'toc'
            ? <Contents entries={epub ? opened.toc ?? [] : outline} epub={epub} view={view} at={now ? placeOf(now.position) : null}
              onPick={(e) => { onJump(); view.current?.goToEntry(e); if (matchMedia('(max-width: 1023px)').matches) setPanel('') }} />
            : <>
              <Bookmarks bookmarks={bookmarks} onPick={(b) => { view.current?.goToPlace(b.position); if (matchMedia('(max-width: 1023px)').matches) setPanel('') }}
                onRemove={(b) => void readerApi.deleteBookmark(id, b.id).then(() => setBookmarks((bs) => bs.filter((x) => x.id !== b.id)), (e) => toast(e instanceof Error ? e.message : 'Not removed'))} />
              <Marks marks={marks} epub={epub} chapters={(opened.chapters ?? []).map((c) => c.title)}
                onPick={(m) => { view.current?.goToMark(m); if (matchMedia('(max-width: 1023px)').matches) setPanel('') }} onEdit={setEditing} />
              {marks.length > 0 && <Export file={id} />}
              {!marks.length && !bookmarks.length && <Empty icon="highlighter" label="No highlights" />}
            </>}
        </AppSidebar>
      )}
      {editing && (
        <MarkDialog mark={editing} onClose={() => setEditing(null)}
          onSaved={(m) => { setMarks((ms) => ms.map((x) => (x.id === m.id ? m : x))); setEditing(null) }}
          onDeleted={(m) => { setMarks((ms) => ms.filter((x) => x.id !== m.id)); setEditing(null) }}
          fileId={id} />
      )}
    </AppFrame>
  )
}

// Contents is the book's contents or the PDF's outline as a tree to fold
// and filter, the entry one is in marked (a book's by its chapter, a
// PDF's by the page each entry goes to, which the view looks up).
function Contents({ entries, epub, view, at, onPick }: { entries: Entry[]; epub: boolean; view: RefObject<ViewHandle | null>; at: number | null; onPick: (e: Entry) => void }) {
  const placesOf = useCallback((items: readonly Entry[], signal: AbortSignal): Promise<(number | null)[]> => {
    // A book's chapter is one place however many entries point into it:
    // its first entry stands for it.
    if (epub) {
      const seen = new Set<number>()
      return Promise.resolve(items.map((e) => ('chapter' in e && !seen.has(e.chapter) ? (seen.add(e.chapter), e.chapter) : null)))
    }
    const look = view.current?.pagesOf
    return look ? look(items.map((e) => ('dest' in e ? e.dest : null)), signal) : Promise.resolve(items.map(() => null))
  }, [epub, view])
  if (!entries.length) return <Empty icon="toc" label="No contents" />
  return (
    <Suspense fallback={<Loading />}>
      <OutlineTree items={entries} label="Contents" placesOf={placesOf} at={at} showPlace={!epub} onPick={onPick} />
    </Suspense>
  )
}

// placeOf is a place as Contents counts it: a PDF's page or a book's
// chapter.
function placeOf(p: unknown): number | null {
  const x = p as { page?: number; chapter?: number }
  return x.page ?? x.chapter ?? null
}

// StylePicker chooses how a highlight is drawn.
function StylePicker({ style, onStyle }: { style: Style; onStyle: (s: Style) => void }) {
  return (
    <div className="reader-styles" role="radiogroup" aria-label="Style">
      {STYLES.map((st) => (
        <IconButton key={st} icon={STYLE_LOOK[st].icon} label={STYLE_LOOK[st].label} role="radio" aria-checked={style === st} onClick={() => onStyle(st)} />
      ))}
    </div>
  )
}

// lastStyle is the style chosen last on this device (highlight at first).
function lastStyle(): Style {
  try {
    const v = localStorage.getItem('reader-style')
    return STYLES.includes(v as Style) ? (v as Style) : 'highlight'
  } catch {
    return 'highlight'
  }
}

// Opened is a file as opened, with where a link asked for (link), the
// words it asked to show (words) and the highlight it opened at (mark),
// which flashes once on screen.
type Linked = Opened & { link?: boolean; words?: string; near?: string; mark?: number }

// linked is a file opened by a link to a place in it: at one of one's
// highlights (?mark=<id>), a PDF's page (?page=N), or a book's chapter
// (?chapter=N, with &fragment=<id> as its contents name a place in it),
// with words to show there (?q=) and, from a search, the passage they are
// in (?near=). The views start at the place given, as
// they would at one's last place, and save nothing until one moves on
// (progress.ts), so a link never moves where one was reading.
function linked(o: Opened, q: URLSearchParams): Linked {
  const words = q.get('q')?.trim() || undefined
  let position: Record<string, unknown> | null = null
  const m = Number(q.get('mark')) ? o.marks.find((x) => x.id === Number(q.get('mark'))) : undefined
  if (m) {
    const a = m.anchor as EpubAnchor | PdfAnchor
    position = 'page' in a ? { page: a.page, at: Math.max(0, (a.rects[0]?.[1] ?? 0) - 0.1) } : { chapter: a.chapter, at: 0, offset: a.start }
  } else if (o.kind === 'pdf' && Number(q.get('page')) >= 1) {
    position = { page: Math.floor(Number(q.get('page'))), at: 0 }
  } else if (o.kind === 'epub' && q.get('chapter') !== null && Number(q.get('chapter')) >= 0) {
    position = { chapter: Math.floor(Number(q.get('chapter'))), at: 0, ...(q.get('fragment') ? { fragment: q.get('fragment') } : {}) }
  }
  if (!position && !words) return o
  return { ...o, ...(position ? { progress: { ...o.progress, position }, link: true } : {}), words, near: q.get('near') ?? undefined, mark: m?.id }
}

// samePlace says whether a bookmark is the place on screen: the same
// page of a PDF, or within half a percent of the book.
function samePlace(b: Bookmark, p: { position: unknown; percent: number }): boolean {
  const x = b.position as { page?: number }
  const y = p.position as { page?: number }
  return x.page !== undefined ? x.page === y.page : Math.abs(b.percent - p.percent) < 0.5
}

// Bookmarks lists the places kept in this file.
function Bookmarks({ bookmarks, onPick, onRemove }: { bookmarks: Bookmark[]; onPick: (b: Bookmark) => void; onRemove: (b: Bookmark) => void }) {
  if (!bookmarks.length) return null
  return (
    <section className="reader-bookmarks" aria-label="Bookmarks">
      <h3 className="reader-panel-head">Bookmarks</h3>
      <ul className="reader-marks">
        {bookmarks.map((b) => (
          <li key={b.id}>
            <button className="reader-mark-quote" onClick={() => onPick(b)}>
              <span>{b.label || `${Math.round(b.percent)}%`}</span>
              <span className="reader-mark-where">{Math.round(b.percent)}%</span>
            </button>
            <IconButton icon="x" label="Remove bookmark" onClick={() => onRemove(b)} />
          </li>
        ))}
      </ul>
    </section>
  )
}

function Marks({ marks, epub, chapters, onPick, onEdit }: { marks: Mark[]; epub: boolean; chapters: string[]; onPick: (m: Mark) => void; onEdit: (m: Mark) => void }) {
  if (!marks.length) return null
  const where = (m: Mark) => {
    const a = m.anchor as { chapter?: number; page?: number }
    return epub ? chapters[a.chapter ?? 0] || `Part ${(a.chapter ?? 0) + 1}` : `Page ${a.page}`
  }
  const order = [...marks].sort((a, b) => {
    const x = a.anchor as { chapter?: number; page?: number; start?: number; rects?: number[][] }
    const y = b.anchor as typeof x
    return epub ? (x.chapter! - y.chapter!) || (x.start! - y.start!) : (x.page! - y.page!) || ((x.rects?.[0]?.[1] ?? 0) - (y.rects?.[0]?.[1] ?? 0))
  })
  return (
    <ul className="reader-marks">
      {order.map((m) => (
        <li key={m.id} className={`c-${m.color} s-${m.style}`}>
          <button className="reader-mark-quote" onClick={() => onPick(m)}>
            <span className="reader-mark-where">{where(m)}</span>
            <q>{m.quote}</q>
            {m.note && <span className="reader-mark-note">{m.note}</span>}
          </button>
          <IconButton icon="pencil" label="Edit highlight" onClick={() => onEdit(m)} />
        </li>
      ))}
    </ul>
  )
}

// MarkDialog edits a highlight's note and colour, or removes it.
function MarkDialog({ fileId, mark, onClose, onSaved, onDeleted }: { fileId: number; mark: Mark; onClose: () => void; onSaved: (m: Mark) => void; onDeleted: (m: Mark) => void }) {
  const [note, setNote] = useState(mark.note)
  const [color, setColor] = useState(mark.color as Color)
  const [style, setStyle] = useState((mark.style || 'highlight') as Style)
  const save = useAction(async () => onSaved(await readerApi.changeMark(fileId, mark.id, note, color, style)))
  const remove = useAction(async () => {
    if (!(await ask('Remove this highlight and its note?', 'Remove'))) return
    await readerApi.deleteMark(fileId, mark.id)
    onDeleted(mark)
  })
  return (
    <Dialog open title="Highlight" onClose={onClose}>
      <div className="stack reader-mark-dialog">
        <q className="reader-mark-q">{mark.quote}</q>
        <div className="reader-colors" role="radiogroup" aria-label="Colour">
          {COLORS.map((c) => <button key={c} role="radio" aria-checked={color === c} className={`reader-dot c-${c}${color === c ? ' on' : ''}`} aria-label={c} onClick={() => setColor(c)} />)}
        </div>
        <StylePicker style={style} onStyle={setStyle} />
        <div className="field">
          <label htmlFor="reader-note">Note</label>
          <textarea id="reader-note" rows={4} value={note} maxLength={10000} onChange={(e) => setNote(e.target.value)} autoFocus />
        </div>
        <ErrorText error={save.error || remove.error} />
        <div className="actions reader-mark-actions">
          <Button kind="danger" icon="trash" busy={remove.busy} onClick={() => void remove.run()}>Remove</Button>
          <span className="reader-spacer" />
          <Button onClick={onClose}>Cancel</Button>
          <Button kind="primary" busy={save.busy} onClick={() => void save.run()}>Save</Button>
        </div>
      </div>
    </Dialog>
  )
}

// Empty is a panel with nothing in it: an icon, and its words for screen
// readers only (UI text minimal: selecting text is how highlights start,
// and the selection bar says so by itself).
function Empty({ icon, label }: { icon: 'toc' | 'highlighter'; label: string }) {
  return <div className="reader-empty"><Icon name={icon} size={48} label={label} /></div>
}
