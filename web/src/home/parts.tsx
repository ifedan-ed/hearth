// What Home's three layouts share (each layout's own file of the build
// imports this; none of it is in the first page): how a file is drawn
// and worded ("Tomás edited · 25 min ago"), a section's heading, the
// storage meter, dates, the Upload action and a new account's first
// steps.
import { mdiArrowRight, mdiCheckCircle, mdiClose, mdiCloudUploadOutline, mdiCircleOutline, mdiFileDocumentOutline, mdiFileExcelOutline, mdiFileImageOutline, mdiFileMusicOutline, mdiFileOutline,
  mdiFilePdfBox, mdiFilePowerpointOutline, mdiFileVideoOutline, mdiFolder, mdiFolderAccount, mdiFolderOutline, mdiLanguageMarkdownOutline, mdiTagOutline, mdiZipBoxOutline } from './glyphs'
import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import { api, type Boot, type Schemas } from '../api/client'
import { captureDrop, pickFolder, type Captured, type DirHandle } from '../screens/files/dropcapture'
import { useFileDrop } from '../lib/filedrop'
import { useMoreIcons } from '../ui/icons'
import { Link } from '../lib/router'
import { FileRow, useFileMenu, type FileMenu, type FileRef } from '../screens/files/filemenu'
import { placeOf } from '../screens/files/paths'
import type { HomeData } from '../shell/modules'
import type { Placed, Step } from './load'

export type FileItem = Schemas['FileItem']
export type RecentFile = Schemas['RecentFile']

// Glyph is one Material Design icon by its path. The layouts name their
// paths themselves (tree-shaken from @mdi/js) rather than through
// ui/icons.tsx: its first-page set does not hold them, and its second
// set arrives with the first app screen, later than Home draws.
export function Glyph({ d, size = 20, className }: { d: string; size?: number; className?: string }) {
  return <svg width={size} height={size} viewBox="0 0 24 24" fill="currentColor" aria-hidden className={className}><path d={d} /></svg>
}

// Slot draws the sections a layout placed in one of its slots, in the
// person's order. A section that has nothing to show draws nothing, and
// its wrapper then takes no room (.hm-slot:empty).
export function Slot({ name, sections, boot, data, reload }: { name: string; sections: Placed[]; boot: Boot; data: HomeData; reload: () => void }) {
  return <>{sections.filter((s) => s.slot === name).map((s) => <div key={s.id} className="hm-slot" data-section={s.id}><s.Component boot={boot} data={data} reload={reload} /></div>)}</>
}

// Head is a section's heading with its one link.
export function Head({ id, title, href, link, children }: { id: string; title: string; href?: string; link?: string; children?: ReactNode }) {
  return <header className="hm-head"><h2 id={id}>{title}</h2>{children}{href && <Link href={href} className="hm-more">{link}</Link>}</header>
}

// None is a section with nothing in it yet. It only says so: the
// section's heading links to its app, where things are made (making
// things lives inside each app, never on Home).
export function None({ text }: { text: string }) {
  return <p className="hm-none">{text}</p>
}

// isGuest: a guest has no files of their own and shares nothing, so Home
// offers them neither an upload nor the first steps (each is a thing
// guests cannot do).
export const isGuest = (boot: Boot) => boot.user?.kind === 'guest'

export const firstName = (boot: Boot) => (boot.user!.displayName || boot.user!.username).split(' ')[0]

export function greeting(now = new Date()) {
  const h = Number(new Intl.DateTimeFormat('en-GB', { hour: 'numeric', hourCycle: 'h23', timeZone: zone }).format(now))
  return h < 5 ? 'Good evening' : h < 12 ? 'Good morning' : h < 18 ? 'Good afternoon' : 'Good evening'
}

// ----------------------------------------------------------------- dates --

// zone is the time zone Home's dates and times are shown in: the
// person's Hearth time zone (Settings, Time zone), as Calendar uses,
// else the device's (undefined). Each layout sets it
// from its data before drawing (setHomeZone).
let zone: string | undefined

// setHomeZone takes Home's data's zone ("" or an unknown name: the
// device's).
export function setHomeZone(z: string | undefined) {
  zone = undefined
  if (!z) return
  try {
    new Intl.DateTimeFormat([], { timeZone: z })
    zone = z
  } catch { /* an old name the browser does not know: the device's */ }
}

// ymd is a moment's date in Home's zone, "2026-12-08".
const ymd = (d: Date) => d.toLocaleDateString('sv', { timeZone: zone })
const dayStart = (d: Date) => Date.parse(ymd(d))
export const daysOff = (t: Date, now = new Date()) => Math.round((dayStart(t) - dayStart(now)) / 86_400_000)
export const clock = (t: Date) => t.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit', timeZone: zone })
export const longDate = (t: Date) => t.toLocaleDateString([], { weekday: 'long', day: 'numeric', month: 'long', timeZone: zone })
export const shortDate = (t: Date) => t.toLocaleDateString([], { day: 'numeric', month: 'short', timeZone: zone })

export function dayName(t: Date, now = new Date()): string {
  const n = daysOff(t, now)
  return n === 0 ? 'Today' : n === 1 ? 'Tomorrow' : n === -1 ? 'Yesterday' : n > 1 && n < 7 ? t.toLocaleDateString([], { weekday: 'long', timeZone: zone }) : shortDate(t)
}

// since words an age briefly, for a line that also names who did what:
// "25 min ago", "2 h ago", "yesterday", "3 days ago", then the date.
export function since(iso: string, now = new Date()): string {
  const t = new Date(iso)
  const min = Math.round((now.getTime() - t.getTime()) / 60_000)
  if (min < 1) return 'just now'
  if (min < 60) return `${min} min ago`
  const d = -daysOff(t, now)
  if (d <= 0) return `${Math.round(min / 60)} h ago`
  if (d === 1) return 'yesterday'
  return d < 7 ? `${d} days ago` : shortDate(t)
}

// until words how far off a start is: "in 32 min", "in 1 h 18 min",
// "Now" while it runs, then the day. An all-day event has only its day.
export function until(e: Schemas['View'], now = new Date()): string {
  const start = startOf(e)
  const end = new Date(e.end)
  if (e.allDay) return daysOff(start, now) <= 0 ? 'Now' : dayName(start, now)
  if (start <= now && end > now) return 'Now'
  const min = Math.round((start.getTime() - now.getTime()) / 60_000)
  if (min < 60) return `in ${min} min`
  if (daysOff(start, now) === 0) return min % 60 ? `in ${Math.floor(min / 60)} h ${min % 60} min` : `in ${min / 60} h`
  return dayName(start, now)
}

// onDay is a moment of a written day ("2026-11-30") in Home's zone: noon
// in UTC, or 06:00 where that is the next day already (UTC+12 and on).
const onDay = (day: string) => {
  const noon = new Date(day + 'T12:00:00Z')
  return ymd(noon) === day ? noon : new Date(day + 'T06:00:00Z')
}
export const dueDate = (due?: string) => (due ? due.length === 10 ? onDay(due) : new Date(due) : null)
// startOf is when an event starts; an all-day one is its day as written,
// whatever the calendar's zone.
export const startOf = (e: Pick<Schemas['View'], 'start' | 'day'>) => (e.day ? onDay(e.day) : new Date(e.start))
// dueClass marks a due date that is late or today.
export const dueClass = (d: Date, now = new Date()) => (daysOff(d, now) < 0 ? ' late' : daysOff(d, now) === 0 ? ' today' : '')

// byDay groups events under their day's name, in order.
export function byDay<T extends { start: string; day?: string }>(list: T[], now = new Date()): { day: string; items: T[] }[] {
  const out: { day: string; items: T[] }[] = []
  for (const e of list) {
    const day = dayName(startOf(e), now)
    const last = out[out.length - 1]
    if (last?.day === day) last.items.push(e)
    else out.push({ day, items: [e] })
  }
  return out
}

export const eventHref = (e: Schemas['View']) => `/calendar/day/${e.day ?? ymd(new Date(e.start))}`
export const eventKey = (e: Schemas['View']) => `${e.calendarId}:${e.uri}:${e.recurrenceId ?? ''}`
export const taskHref = (t: Schemas['Task']) => `/tasks/t/${t.list}/${encodeURIComponent(t.uri)}`

// ----------------------------------------------------------------- files --

export const fileHref = (path: string) => '/files/all' + path.split('/').map(encodeURIComponent).join('/')
export const previewSrc = (it: FileItem, px: number) => `/api/v1/files/preview?path=${encodeURIComponent(it.path)}&w=${px}&h=${px}&v=${it.etag}`

// kind is the family a file's icon and tint come from. A share's row
// names its item only, so the kind may come from the name's ending.
export type Kind = 'folder' | 'shared' | 'image' | 'video' | 'audio' | 'pdf' | 'sheet' | 'slides' | 'doc' | 'note' | 'archive' | 'file'
const byEnding: Record<string, Kind> = { pdf: 'pdf', docx: 'doc', doc: 'doc', odt: 'doc', rtf: 'doc', txt: 'doc', xlsx: 'sheet', xls: 'sheet', ods: 'sheet', csv: 'sheet', pptx: 'slides', odp: 'slides',
  jpg: 'image', jpeg: 'image', png: 'image', heic: 'image', webp: 'image', gif: 'image', mp4: 'video', mov: 'video', mkv: 'video', mp3: 'audio', flac: 'audio', md: 'note', zip: 'archive' }
export function kindOf(it: { mime?: string; isDir: boolean; name: string; mount?: string }): Kind {
  if (it.isDir) return it.mount === 'share' ? 'shared' : 'folder'
  const m = it.mime ?? ''
  if (m.startsWith('image/')) return 'image'
  if (m.startsWith('video/')) return 'video'
  if (m.startsWith('audio/')) return 'audio'
  if (m === 'application/pdf') return 'pdf'
  if (/spreadsheet|ms-excel|csv/.test(m)) return 'sheet'
  if (/presentation|powerpoint/.test(m)) return 'slides'
  if (/markdown/.test(m)) return 'note'
  if (/zip|tar|compress/.test(m)) return 'archive'
  if (/word|document|rtf|^text\//.test(m)) return 'doc'
  return byEnding[it.name.slice(it.name.lastIndexOf('.') + 1).toLowerCase()] ?? 'file'
}
const kindGlyph: Record<Kind, string> = {
  folder: mdiFolder, shared: mdiFolderAccount, image: mdiFileImageOutline, video: mdiFileVideoOutline, audio: mdiFileMusicOutline, pdf: mdiFilePdfBox,
  sheet: mdiFileExcelOutline, slides: mdiFilePowerpointOutline, doc: mdiFileDocumentOutline, note: mdiLanguageMarkdownOutline, archive: mdiZipBoxOutline, file: mdiFileOutline,
}

// Files' own menu on the files Home lists (screens/files/filemenu.tsx): one
// for the page, which each layout stands around its sections with
// FileMenus. A section draws a file's row, tile or cell as a MenuRow, and
// takes its files through useFiles, so that a row is right at once after an
// action; Home's data is read again behind it.
const Menu = createContext<FileMenu | null>(null)
export function FileMenus({ reload, children }: { reload: () => void; children: ReactNode }) {
  const menu = useFileMenu(reload)
  return <Menu value={menu}>{children}{menu.element}</Menu>
}
export const useFiles = () => useContext(Menu)!.fix
export function MenuRow({ it, as, className, children }: { it: FileRef; as?: 'td'; className?: string; children: ReactNode }) {
  return <FileRow menu={useContext(Menu)!} file={it} as={as} className={className}>{children}</FileRow>
}

// TagLine is a file's tags after its name, in one quiet line cut short
// where there is little room.
export function TagLine({ it }: { it: FileItem }) {
  if (!it.tags.length) return null
  const names = it.tags.map((t) => t.name).join(', ')
  return <span className="hm-tags" title={names}><Glyph d={mdiTagOutline} size={14} /><span className="hm-sub">{names}</span></span>
}

// useShown says whether a preview at src may still be drawn: false once it
// failed to load (a picture that does not decode, a preview the server
// could not make), so the kind's icon stands in its place as in Files,
// never the browser's broken-picture mark. Keyed by src, so a row reused
// for another file tries that file's preview afresh.
function useShown(src: string): [boolean, () => void] {
  const [failed, setFailed] = useState<string | null>(null)
  return [failed !== src, () => setFailed(src)]
}

// FileMark is a file's small picture in a list: its thumbnail when it is
// a picture, otherwise (or when the thumbnail fails) its kind's icon in
// that kind's colour.
export function FileMark({ it, size = 36 }: { it: { mime?: string; isDir: boolean; name: string; mount?: string; preview?: boolean; path?: string; etag?: string }; size?: number }) {
  const k = kindOf(it)
  const src = it.preview && k === 'image' ? previewSrc(it as FileItem, 64) : ''
  const [shown, failed] = useShown(src)
  if (src && shown) return <span className="hm-mark" style={{ width: size, height: size }}><img src={src} alt="" loading="lazy" onError={failed} /></span>
  return <span className={`hm-mark hm-k-${k}`} style={{ width: size, height: size }}><Glyph d={kindGlyph[k]} size={Math.round(size * 0.58)} /></span>
}

// FileCover is a file's large picture: its preview (a document's first
// page from the top), or its kind's icon (also when the preview fails).
export function FileCover({ it }: { it: FileItem }) {
  const k = kindOf(it)
  const src = it.preview ? previewSrc(it, 512) : ''
  const [shown, failed] = useShown(src)
  const pic = src !== '' && shown
  return (
    <span className={`hm-cover hm-k-${k}${pic && k !== 'image' ? ' page' : ''}`}>
      {pic ? <img src={src} alt="" loading="lazy" onError={failed} /> : <Glyph d={kindGlyph[k]} size={44} />}
    </span>
  )
}

const verbs: Record<string, string> = { created: 'added', changed: 'edited', restored: 'restored', restored_version: 'restored', commented: 'commented', shared: 'shared', moved: 'moved', renamed: 'renamed' }
const actor = (who: { actor: string; actorName: string }, me: string) => (who.actor === me ? 'You' : (who.actorName || who.actor).split(' ')[0])

// touchLine is a recent file's one line of activity: who did what and
// when, as OneDrive and Google Drive say it but short enough for a
// phone; the owner for something shared that nobody has touched since;
// otherwise only when it changed. Hearth records changes, not views, so
// it never says "opened".
export function touchLine(it: RecentFile, me: string, now = new Date()): string {
  const t = it.touch
  if (t && verbs[t.action]) return `${actor(t, me)} ${verbs[t.action]} · ${since(t.at, now)}`
  if (it.owner && it.owner !== me) return `Shared by ${it.owner} · ${since(it.mtime, now)}`
  return `Changed ${since(it.mtime, now)}`
}

// activityLine words one entry of the feed on its own ("Tomás edited
// Budget.xlsx").
export function activityLine(a: Schemas['Activity'], me: string): ReactNode {
  return <><b>{actor(a, me)}</b> {a.action === 'commented' ? 'commented on' : verbs[a.action] ?? a.action} <span className="hm-strong">{a.name}</span></>
}

// distinct keeps the newest entry of each run of one person's work on one
// file (a save a minute after the upload is not a second event).
export function distinct<A extends { fileId?: number; actor: string }>(feed: A[]): A[] {
  return feed.filter((a, i) => i === 0 || !(a.fileId === feed[i - 1].fileId && a.actor === feed[i - 1].actor))
}

// whereOf names a file's place: whose it is when shared, else its folder.
export function whereOf(it: FileItem, me: string): string {
  if (it.owner && it.owner !== me) return `Shared by ${it.owner}`
  return folderOf(it.path)
}

// folderOf is the folder a path is in, as the person's tree names it
// ("Documents › Taxes"; "My files" at the top; a share placed among
// one's files by its place there; "Shared with you" for one not added).
// Empty for no path. Home shows it as a file's tooltip on a computer
// (data-tip, ui/tip.css) and in its second line on a touch screen.
export function folderOf(path: string | undefined): string {
  return path ? placeOf(path) : ''
}

// WhereLine is a file's folder as a second line on touch screens only
// (.hm-where-touch), where the tooltip cannot show.
export function WhereLine({ path }: { path: string | undefined }) {
  const f = folderOf(path)
  return f ? <span className="hm-sub hm-where-touch">{f}</span> : null
}

// --------------------------------------------------------------- storage --

export function bytes(n: number): string {
  if (n < 1024) return `${n} B`
  const units = ['KB', 'MB', 'GB', 'TB']
  let v = n / 1024, i = 0
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++ }
  return `${v >= 100 || i === 0 ? Math.round(v) : v.toFixed(1)} ${units[i]}`
}

export const kindNames: Record<string, string> = { pictures: 'Pictures', video: 'Video', audio: 'Audio', documents: 'Documents', other: 'Other' }
export const storageText = (s: Schemas['StorageUse']) => (s.limit > 0 ? `${bytes(s.used)} of ${bytes(s.limit)}` : `${bytes(s.used)} used`)

// StorageBar is the meter: one segment per kind over the limit (or over
// what is used when there is no limit), a gap between them so a sliver
// still shows as its own.
export function StorageBar({ s, tall }: { s: Schemas['StorageUse']; tall?: boolean }) {
  const total = s.limit > 0 ? s.limit : Math.max(s.used, 1)
  return (
    <div className={`hm-bar${tall ? ' tall' : ''}`} role="img" aria-label={storageText(s)}>
      {s.kinds.filter((k) => k.bytes > 0).map((k) => <span key={k.kind} className={`hm-seg-${k.kind}`} style={{ width: `${Math.max((k.bytes / total) * 100, 0.8)}%` }} />)}
    </div>
  )
}

// ---------------------------------------------------------------- upload --

type Folder = Schemas['UploadFolder']

// The person's upload folder (Settings, Files), kept for the page: it
// comes with Home's data for the layouts with Upload (shown beside the
// button), else it is asked for on the first upload; Customize and the
// folder beside Upload set it anew.
let folderAsked: Promise<Folder> | null = null
// Who shows it (the folder beside Upload) hears when it is set anew.
const folderShown = new Set<(f: Folder) => void>()
export const uploadFolder = () => (folderAsked ??= api<Folder>('GET', '/me/upload-folder').catch((e) => { folderAsked = null; throw e }))
export const setUploadFolder = (f: Folder) => {
  folderAsked = Promise.resolve(f)
  folderShown.forEach((show) => show(f))
}

// placeName is a folder's path as Home words it: "Files" for the top,
// else its folders ("Documents › Taxes").
export const placeName = (path: string) => (path === '/' ? 'Files' : path.split('/').filter(Boolean).join(' › '))

// The menu and its dialogs (home/upload.tsx), fetched on the first press;
// the uploader (home/uploader.tsx: Files' queue and panel), on the first
// upload or drop.
const menuChunk = () => import('./upload')
const uploaderChunk = () => import('./uploader')
// The drop overlay and its stylesheet, fetched when files are first
// dragged over Home: drawing Home needs only the hook (lib/filedrop.ts).
const overlayChunk = () => import('../ui/dropzone')
type Send = import('./uploader').Send
type What = { files: File[] } | { drop: Captured[] } | { handle: DirHandle }

// useUpload is Home's Upload: files or a whole folder from the system's
// picker, or dropped (folders too), into the upload folder (or the folder
// chosen for this once), through Files' uploader: chunked and resumable,
// a folder as one row with its progress, Cancel and Retry, a name already
// there asked about once. left counts files still going, for the button;
// failed says when the upload folder is gone. known is the upload folder
// as Home's data gave it (none on Today, which has no Upload): shown
// beside the button and changed there (changeFolder: the folder picker,
// saved to the same setting as Settings, Files and Customize).
export function useUpload(onDone: () => void, droppable = true, known?: Folder) {
  const input = useRef<HTMLInputElement>(null)
  const dirInput = useRef<HTMLInputElement>(null)
  const [left, setLeft] = useState(0)
  const [failed, setFailed] = useState('')
  // once: a folder chosen for the next upload only (the menu's Choose folder).
  const [once, setOnce] = useState<string | null>(null)
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const [Menu, setMenuChunk] = useState<typeof import('./upload')['UploadMenu'] | null>(null)
  const [Uploader, setUploader] = useState<typeof import('./uploader')['HomeUploader'] | null>(null)
  // The upload folder shown beside Upload: Home's data's, then what the
  // person chose here. Home's data is the page's freshest word on it.
  const [folder, setFolder] = useState<Folder | null>(known ?? null)
  useEffect(() => {
    folderShown.add(setFolder)
    return () => { folderShown.delete(setFolder) }
  }, [])
  useEffect(() => { if (known) setUploadFolder(known) }, [known])
  const [choosing, setChoosing] = useState(false)
  const [Chooser, setChooser] = useState<typeof import('./upload')['UploadFolderPicker'] | null>(null)
  // The uploader's send, once it is mounted; what came before it waits.
  const sender = useRef<Send | null>(null)
  const waiting = useRef<{ what: What; dir: string }[]>([])
  const register = useCallback((s: Send) => {
    sender.current = s
    for (const w of waiting.current.splice(0)) void go(s, w.what, w.dir)
  }, [])
  const target = async (): Promise<string | null> => {
    if (once) {
      setOnce(null)
      return once
    }
    const f = await uploadFolder()
    return f.gone ? null : f.path
  }
  // put sends what was picked or dropped (read already: an input is
  // emptied and a drop's items gone once this waits).
  const put = async (what: What) => {
    setFailed('')
    const dir = await target().catch(() => null)
    if (dir === null) {
      setFailed('Upload folder not found')
      return
    }
    if (sender.current) return go(sender.current, what, dir)
    waiting.current.push({ what, dir })
    if (!Uploader) void uploaderChunk().then((m) => setUploader(() => m.HomeUploader), () => {
      waiting.current = []
      setFailed('Not uploaded. Try again')
    })
  }
  const send = (list: FileList | null) => put({ files: Array.from(list ?? []) })
  const drop = (dt: DataTransfer) => put({ drop: captureDrop(dt) })
  const field = (
    <>
      <input ref={input} type="file" multiple hidden onChange={(e) => { void send(e.target.files); e.target.value = '' }} />
      <input ref={dirInput} type="file" multiple hidden {...{ webkitdirectory: '' }} onChange={(e) => { void send(e.target.files); e.target.value = '' }} />
      {Uploader && <Uploader register={register} onDone={onDone} onCount={setLeft} />}
    </>
  )
  // Files and folders dropped anywhere on Home, into the upload folder
  // (or the one chosen for once), which the overlay names.
  const zone = useFileDrop((dt) => void drop(dt), droppable)
  useEffect(() => {
    if (zone.over !== null && !folder) void uploadFolder().then(setFolder, () => {})
  }, [zone.over, folder])
  const [Overlay, setOverlay] = useState<typeof import('../ui/dropzone')['DropOverlay'] | null>(null)
  useEffect(() => {
    if (zone.over !== null && !Overlay) void overlayChunk().then((m) => setOverlay(() => m.DropOverlay))
  }, [zone.over, Overlay])
  useMoreIcons(zone.over !== null)
  const dest = once ?? (folder && !folder.gone ? folder.path : null)
  // Until its chunk is here (a moment after the drag starts; the drop
  // itself never waits for it) the overlay is not drawn.
  const overlay = zone.over !== null && Overlay ? <Overlay fixed text={dest === null ? 'Upload' : `Upload to ${placeName(dest)}`} /> : null
  const pick = () => input.current?.click()
  // open shows the menu under the button, fetching it the first time.
  const open = (el: HTMLElement) => {
    const r = el.getBoundingClientRect()
    setMenu({ x: r.left, y: r.bottom + 4 })
    if (!Menu) void menuChunk().then((m) => setMenuChunk(() => m.UploadMenu))
  }
  const menuNode = menu && Menu
    ? <Menu at={menu} close={() => setMenu(null)} once={once} setOnce={setOnce} pickFiles={pick} pickFolder={() => pickFolder(dirInput.current, (h) => void put({ handle: h }))} />
    : null
  // changeFolder opens the folder picker (in the menu's chunk, fetched
  // on the first press); the folder picked is saved as the setting.
  const changeFolder = () => {
    setChoosing(true)
    if (!Chooser) void menuChunk().then((m) => setChooser(() => m.UploadFolderPicker))
  }
  const chosen = (f: Folder) => {
    setFailed('')
    setUploadFolder(f)
  }
  const chooser = choosing && Chooser
    ? <Chooser start={folder && !folder.gone ? folder.path : '/'} onClose={() => setChoosing(false)} onSaved={chosen} onFailed={setFailed} />
    : null
  return { field, left, failed, pick, send, drop, open, menu: menuNode, once, clearOnce: () => setOnce(null), area: zone.area, over: zone.over !== null, overlay,
    folder, changeFolder, chooser }
}

function go(s: Send, what: What, dir: string) {
  return 'files' in what ? s.files(what.files, dir) : 'drop' in what ? s.drop(what.drop, dir) : s.folder(what.handle, dir)
}

export type Upload = ReturnType<typeof useUpload>

// UploadButton is Home's Upload: the button that opens the menu (Upload
// files, Upload a folder, From a link, Choose folder), what is still
// going, what failed, and where the next upload goes: the folder chosen
// for this once (with its ✕), else the upload folder, which a press
// changes.
export function UploadButton({ upload }: { upload: Upload }) {
  return (
    <>
      <button type="button" className="hm-act primary" aria-haspopup="menu" aria-busy={upload.left > 0} onClick={(e) => upload.open(e.currentTarget)}>
        <Glyph d={mdiCloudUploadOutline} /><span>{upload.left > 0 ? `Uploading ${upload.left}` : 'Upload'}</span>
      </button>
      {upload.once ? (
        <span className="hm-once">
          <span className="hm-once-name" title={upload.once}>{placeName(upload.once)}</span>
          <button type="button" className="hm-once-x" aria-label="Upload to the usual folder" onClick={upload.clearOnce}><Glyph d={mdiClose} size={16} /></button>
        </span>
      ) : upload.folder && (
        <button type="button" className={`hm-dest${upload.folder.gone ? ' gone' : ''}`} aria-label={`Upload folder: ${upload.folder.gone ? 'Folder not found' : placeName(upload.folder.path)}`}
          title={upload.folder.gone ? undefined : upload.folder.path} onClick={upload.changeFolder}>
          <Glyph d={mdiFolderOutline} size={16} />
          <span className="hm-dest-name">{upload.folder.gone ? 'Folder not found' : placeName(upload.folder.path)}</span>
        </button>
      )}
      {upload.failed && <span className="hm-failed" role="alert">{upload.failed}</span>}
      {upload.menu}
      {upload.chooser}
    </>
  )
}

// ------------------------------------------------------------------ mail --

// useUnread asks for the unread and starred mail, apart from the page's
// own data (it waits on mail servers), and only when the page already
// knows there is unread mail: a person with none asks nothing.
export function useUnread(boot: Boot, limit: number) {
  const [list, setList] = useState<NonNullable<Schemas['MailSearchOutputBody']['results']> | null>(null)
  const any = boot.mailUnread > 0
  useEffect(() => {
    if (any) api<Schemas['MailSearchOutputBody']>('GET', `/mail/important?limit=${limit}`).then((r) => setList(r.results ?? []), () => setList([]))
  }, [any, limit])
  return any ? list : []
}

// ----------------------------------------------------------- first steps --

// fresh: a new account's first steps show until two of them are done
// (a first file and a first event make an account lived in), each
// ticked as it is done. Never to a guest.
export const fresh = (boot: Boot, steps: Step[], d: HomeData) => !isGuest(boot) && steps.length > 0 && steps.filter((s) => s.done(d.started)).length < 2

// FirstSteps is what a new account sees in place of empty sections: what
// to do first, each one line and one click, ticked as it is done.
export function FirstSteps({ steps, data, title, pick }: { steps: Step[]; data: HomeData; title: string; pick: () => void }) {
  const done = steps.filter((s) => s.done(data.started)).length
  return (
    <section className="hm-steps" data-surface="card" aria-labelledby="hm-steps-h">
      <header><h2 id="hm-steps-h">{title}</h2><span className="hm-sub">{done} of {steps.length}</span></header>
      <ol>
        {steps.map((s) => {
          const ok = s.done(data.started)
          const inner = <><Glyph d={ok ? mdiCheckCircle : mdiCircleOutline} className={ok ? 'hm-ok' : 'hm-faint'} /><span className="hm-step-icon">{s.glyph}</span><span className="hm-step-label">{s.label}</span>{!ok && <Glyph d={mdiArrowRight} size={18} className="hm-faint" />}</>
          return <li key={s.id} className={ok ? 'done' : ''}>{s.upload ? <button type="button" onClick={pick}>{inner}</button> : <Link href={s.href!}>{inner}</Link>}</li>
        })}
      </ol>
    </section>
  )
}
