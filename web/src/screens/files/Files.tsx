// Files: the app's frame (its navigation, the trash and the quota at its
// foot) around the browser and the other views. Loaded on first visit,
// with its own styles.
import { offered } from '../../lib/boot'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { ScreenProps } from '../../shell/modules'
import { HostedNav } from '../../shell/HostedNav'
import { useRegistry } from '../../shell/registry'
import { Icon } from '../../ui/icons'
import { AppFrame, AppNavigation, NavItem, NavSettings } from '../../ui/layout'
import { navigate, useSearch } from '../../lib/router'
import { NoAccess } from '../../shell/noaccess'
import { Copy } from '../../ui/copy'
import { Dialog, Loading } from '../../ui/ui'
import { Browser } from './Browser'
import { useFileDrop } from '../../lib/filedrop'
import { DropOverlay } from '../../ui/dropzone'
import { captureDrop } from './dropcapture'
import { fromDrop, useUploader } from './uploads'
import { useArchiveJobs } from './archives/jobs'
import { filesApi, type Quota } from './fapi'
import { Activity, Favourites, Recent, Tags, Trash } from './Lists'
import { SharedView, tabOf } from './SharedView'
import { SpacesView } from './SpacesView'
import { parent, pathOf, routeOf, size } from './paths'
import './files.css'

export default function Files(props: ScreenProps) {
  const { boot, path } = props
  const [quota, setQuota] = useState<Quota | null>(boot.quota ?? null)
  // Files settings: the address for WebDAV clients.
  const [settings, setSettings] = useState(false)
  const registry = useRegistry()
  const nav = registry.modules.find((m) => m.id === 'files')?.nav?.filter((n) => n.id !== 'spaces' || offered('spaces')) ?? []
  // A view another module shows inside Files (the Library).
  const hosted = registry.hostedFor('files', path, boot)
  const seg = path.split('/')[2] ?? ''
  // A guest has no files of their own: their Files is Shared, With you,
  // and the folders shared with them open from there.
  const guest = boot.user?.kind === 'guest'
  // A file shared directly with a guest sits in their read-only root.
  // Let that visit through even after Browser consumes the query.
  const guestHome = useMemo(() => {
    if (!guest || path !== '/files/all') return guest && path === '/files'
    const q = new URLSearchParams(location.search)
    return !q.has('open') && !q.has('details') && !q.has('select')
  }, [guest, path])
  // The timeline of everything is Photos: its address while it was a view
  // of Files (?view=timeline at the top) goes there, a photo or an Immich
  // album with it.
  const search = useSearch()
  const photos = boot.timeline && (path === '/files' || path === '/files/all') && new URLSearchParams(search).get('view') === 'timeline'
  useEffect(() => {
    if (!photos) return
    const rest = new URLSearchParams(search)
    rest.delete('view')
    const query = rest.toString()
    navigate('/photos' + (query && '?' + query), true)
  }, [photos, search])
  const section = guestHome ? 'shared' : path === '/files' || seg === 'all' ? 'all' : seg
  // The uploader is the frame's, not the folder view's: what goes up keeps
  // going (and stays in the panel) while one moves to Recent or another
  // folder, and a place in the navigation can take a drop. The folder on
  // screen hands over its reload (and its items, for the clash question).
  const reloadView = useRef<() => void>(() => {})
  const uploader = useUploader(useCallback(() => reloadView.current(), []))
  // Archives compressed or extracted in the background, in the same panel:
  // the folder on screen is read again when one ends, so what it made is there.
  const archives = useArchiveJobs(useCallback(() => reloadView.current(), []))
  // Files dropped on "All files" in the navigation go to the top of one's files.
  const places = useFileDrop((dt) => void uploader.send(fromDrop(captureDrop(dt)), '/'), !guest)
  const browse = (p: string) => <Browser path={p} setQuota={setQuota} uploader={uploader} onReloadable={(f) => { reloadView.current = f }} />
  if (photos) return <Loading />
  let view
  if (hosted) view = <hosted.view {...props} />
  else switch (section) {
    case 'all': view = browse(pathOf(path)); break
    case 'recent': view = <Recent />; break
    case 'favourites': view = <Favourites />; break
    case 'shared': view = <SharedView tab={guest ? 'with-you' : tabOf(path.split('/')[3])} guest={guest} />; break
    case 'spaces': view = <SpacesView canCreate={!guest} setBoot={props.setBoot} />; break
    case 'tags': view = <Tags id={Number(path.split('/')[3]) || undefined} />; break
    case 'trash': view = <Trash />; break
    case 'activity': view = <Activity />; break
    case 'id': view = <ByID id={Number(path.split('/')[3])} />; break
    default: view = browse('/')
  }
  // The navigation: the module's views, then (at the foot)
  // the trash and the space used.
  const navigation = (
    <AppNavigation label="Files" footer={<>
      {!guest && <NavItem name="Trash" icon="trash" href="/files/trash" active={section === 'trash'} />}
      {quota && !guest && <QuotaBar q={quota} />}
      <NavSettings name="Files settings" onClick={() => setSettings(true)} />
    </>}>
      {nav.filter((s) => !guest || s.id === 'shared').map((s) => s.id === 'all'
        ? <div key={s.id} className={`nav-drop${places.over === '/' ? ' drop-here' : ''}`} {...places.target('/')}><NavItem name={s.title} icon={s.icon} href={s.href} active={!hosted && section === s.id} /></div>
        : <NavItem key={s.id} name={s.title} icon={s.icon} href={s.href} active={!hosted && section === s.id} />)}
      <HostedNav host="files" path={path} boot={boot} />
    </AppNavigation>
  )
  return (
    <AppFrame navigation={navigation} className="files">
      {view}
      {uploader.dialog}
      {uploader.panel(archives)}
      {places.over !== null && <DropOverlay text="Upload to Files" fixed />}
      <Dialog open={settings} title="Files settings" onClose={() => setSettings(false)}>
        <div className="stack">
          <div className="field">
            <label>WebDAV</label>
            <Copy value={`${location.origin}/remote.php/dav/files/${encodeURIComponent(boot.user!.username)}/`} label="WebDAV address" />
          </div>
        </div>
      </Dialog>
    </AppFrame>
  )
}

function QuotaBar({ q }: { q: Quota }) {
  const pct = q.limit > 0 ? Math.min(100, Math.round((q.used / q.limit) * 100)) : 0
  return (
    <div className="quota" aria-label="Storage used">
      <span className="quota-text"><Icon name="quota" size={20} />{q.limit >= 0 ? `${size(q.used)} of ${size(q.limit)}` : `${size(q.used)} used`}</span>
      {q.limit > 0 && <span className="quota-bar" role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100}><span style={{ width: `${pct}%` }} /></span>}
    </div>
  )
}

// ByID follows an internal link (/files/id/<id>: a file's details, a
// Copilot source's Show): it finds where the item is in this person's
// tree (their files, a team folder, a share placed among them) and shows
// a file in its folder, selected and marked (?select=), a folder opened
// with its details. Someone it is not shared with sees the same page as
// for an item that does not exist.
function ByID({ id }: { id: number }) {
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    let live = true
    filesApi.byId(id).then((it) => {
      if (live) navigate(it.isDir ? `${routeOf(it.path)}?details=${it.id}` : `${routeOf(parent(it.path))}?select=${it.id}`, true)
    }, (e) => live && setError(e))
    return () => { live = false }
  }, [id])
  return error ? <NoAccess what="file" error={error} /> : <Loading />
}
