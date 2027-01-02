// A file's details pane. At the top, what the file is: a preview when it
// has one, its name, size, when it changed, whose it is and where. Below,
// its sections in one scroll: Sharing first, then Activity, Versions,
// Comments and Tags, and whatever other modules register (Encryption,
// Signatures, Picture, PDF; shell/modules.ts, fileActions.details).
//
// Each section is a header that opens and closes in place, as the details
// panes of Dropbox and OneDrive work, instead of a row of six or
// more icon tabs squeezed into the sidebar's width (docs/design.md,
// "Details pane"): every name stays readable at any width, several can be
// open at once, and a closed section costs nothing, because its code and
// its data load when it is first opened. Which ones are open is
// remembered on this device.
import { Suspense, useEffect, useId, useRef, useState, type Ref } from 'react'
import { currentBoot } from '../../lib/boot'
import { when } from '../../lib/format'
import { type DetailSection, type Registry } from '../../shell/modules'
import { useRegistry } from '../../shell/registry'
import { Icon } from '../../ui/icons'
import { AppSidebar } from '../../ui/layout'
import { Button, ErrorText, Loading, toast, useAction } from '../../ui/ui'
import { can, filesApi, P, urls, type Item } from './fapi'
import { FileIcon } from './FileIcon'
import { noTrash } from './itemWork'
import { VirusMark } from './parts'
import { kindOf, parent, size } from './paths'
import './details.css'

// The sections open on this device, by id. Sharing is open the first
// time: it is what the pane is opened for most.
const OPEN_KEY = 'hearth.details.open'
const FIRST_OPEN = ['sharing']

function rememberedOpen(): string[] {
  try {
    const v: unknown = JSON.parse(localStorage.getItem(OPEN_KEY) ?? 'null')
    return Array.isArray(v) && v.every((x) => typeof x === 'string') ? v : FIRST_OPEN
  } catch {
    return FIRST_OPEN
  }
}

function rememberOpen(ids: string[]) {
  try {
    localStorage.setItem(OPEN_KEY, JSON.stringify(ids))
  } catch {
    // A private window or blocked storage: the pane still works, it only
    // forgets.
  }
}

// KEEP_THEIR_OWN are the openers that keep a file's comments inside the
// file (Office: the editor's own, on the text, seen live by every
// co-editor; docs/decisions.md, 2026-12-02, "One place to talk about an
// Office document"). Named here, not as a flag on the registrations, which
// are on the first page (it sits at its ceiling).
const KEEP_THEIR_OWN = new Set(['office'])

// paneSections are the sections the pane shows for an item: those that
// accept it, without Comments when the app that opens it keeps its own.
export function paneSections(registry: Registry, item: Item): DetailSection[] {
  const opener = item.isDir ? undefined : registry.openWith(item)?.id
  const own = !!opener && KEEP_THEIR_OWN.has(opener)
  return registry.detailSections(item).filter((s) => !(own && s.id === 'comments'))
}

type OpenAction = { button: Ref<HTMLButtonElement>; run: () => void }

// Details is the pane. section, when given, is opened and scrolled to
// (a row's Share button opens the pane at Sharing; Notes at Versions).
export function Details({ item, section, opener, onClose, onChanged }: {
  item: Item; section?: string; opener?: OpenAction; onClose: () => void; onChanged: () => void
}) {
  const sections = paneSections(useRegistry(), item)
  const [open, setOpen] = useState<string[]>(() => {
    const ids = rememberedOpen()
    return section && !ids.includes(section) ? [...ids, section] : ids
  })
  // AppSidebar already handles Escape and a phone's back gesture.
  const toggle = (id: string) => {
    const next = open.includes(id) ? open.filter((x) => x !== id) : [...open, id]
    setOpen(next)
    rememberOpen(next)
  }
  return (
    <AppSidebar label="Details" closeLabel="Close details" onClose={onClose}
      figure={<span className={`ficon ${kindOf(item.mime, item.isDir)}`}><FileIcon item={item} size={24} /></span>}
      title={item.name || 'Files'}>
      <div className="details-pane">
        <Summary item={item} opener={opener} onChanged={onChanged} />
        <div className="dp-sections">
          {sections.map((s) => (
            <Section key={s.id} def={s} item={item} open={open.includes(s.id)} focus={s.id === section} onToggle={() => toggle(s.id)} onChanged={onChanged} />
          ))}
        </div>
      </div>
    </AppSidebar>
  )
}

// Summary is the top of the pane: the preview (pictures, PDFs, videos
// and documents the server draws one for) and the facts.
function Summary({ item, opener, onChanged }: { item: Item; opener?: OpenAction; onChanged: () => void }) {
  const me = currentBoot()?.user
  // A space's, a team's and external storage's files are nobody's own.
  const owner = item.owner || (!item.foreign && (me?.displayName || me?.username))
  return (
    <div className="dp-summary">
      {item.preview && !item.isDir && <Preview item={item} />}
      {opener && <div className="row"><Button icon="eye" ref={opener.button} onClick={opener.run}>Open</Button></div>}
      <dl className="dp-facts">
        {!item.isDir && <><dt>Size</dt><dd>{size(item.size)}</dd></>}
        <dt>Modified</dt><dd><time dateTime={item.mtime}>{when(item.mtime)}</time></dd>
        {owner && <><dt>Owner</dt><dd>{owner}</dd></>}
        {item.path !== '/' && <><dt>Folder</dt><dd className="dp-where">{parent(item.path)}</dd></>}
        {item.virus && <><dt>Virus scan</dt><dd><VirusFound item={item} onChanged={onChanged} /></dd></>}
      </dl>
    </div>
  )
}

// Preview is the file's thumbnail at the pane's width. Its box has a
// fixed shape, so nothing below moves when the picture arrives; a
// preview the server cannot draw after all leaves no empty box.
function Preview({ item }: { item: Item }) {
  const [failed, setFailed] = useState(false)
  if (failed) return null
  return (
    <div className="dp-preview">
      <img src={urls.preview(item.path, 512) + '&v=' + item.etag} alt="" decoding="async" onError={() => setFailed(true)} />
    </div>
  )
}

// Section is one header and, once opened, its body. A body stays mounted
// after it is closed, so a comment half written or a version being named
// is still there when it opens again.
function Section({ def, item, open, focus, onToggle, onChanged }: {
  def: DetailSection; item: Item; open: boolean; focus: boolean; onToggle: () => void; onChanged: () => void
}) {
  const id = useId()
  const head = useRef<HTMLButtonElement>(null)
  const [seen, setSeen] = useState(open)
  useEffect(() => {
    if (open) setSeen(true)
  }, [open])
  // Opened at this section: bring it into view and give it the focus.
  useEffect(() => {
    if (!focus) return
    // The panel alone scrolls, never the page beside it; and once more when
    // what loads under this section has made room.
    const show = () => {
      const pane = head.current?.closest('.app-sidebar-slot')
      if (pane) pane.scrollTop += head.current!.getBoundingClientRect().top - pane.getBoundingClientRect().top - 48
      else head.current?.scrollIntoView({ block: 'start' })
    }
    show()
    head.current?.focus({ preventScroll: true })
    const again = setTimeout(show, 600)
    return () => clearTimeout(again)
  }, [focus])
  const count = def.count?.(item) ?? 0
  const Body = def.component
  return (
    <section className="dp-section" data-section={def.id}>
      <h3 className="dp-head">
        <button ref={head} type="button" id={`${id}h`} aria-expanded={open} aria-controls={`${id}b`} onClick={onToggle}>
          <span className="dp-label">{def.label}</span>
          {count > 0 && <>{' '}<span className="dp-count">{count}</span></>}
          <Icon name="chevronDown" size={20} />
        </button>
      </h3>
      <div className="dp-body" id={`${id}b`} role="region" aria-labelledby={`${id}h`} hidden={!open}>
        {seen && <Suspense fallback={<Loading />}><Body item={item} onChanged={onChanged} /></Suspense>}
      </div>
    </section>
  )
}

// VirusFound is a file's finding in its details: what was found, and,
// for whoever may delete the file there, Delete (to the trash, as any
// delete). Admins also ignore findings in Administration, Virus scan.
function VirusFound({ item, onChanged }: { item: Item; onChanged: () => void }) {
  const del = useAction(async () => {
    await filesApi.deleteFinding(item.path, item.virus!.findingId)
    toast(`${item.name} ${noTrash(item) ? 'deleted' : 'moved to the trash'}`)
    onChanged()
  })
  return (
    <span className="stack" style={{ gap: 6, alignItems: 'flex-start' }}>
      <VirusMark item={item} />
      <span className="muted small">{item.virus!.signature}</span>
      {can(item, P.delete) && <Button kind="danger" busy={del.busy} onClick={() => void del.run()}>Delete</Button>}
      <ErrorText error={del.error} />
    </span>
  )
}
