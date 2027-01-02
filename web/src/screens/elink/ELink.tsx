// An end-to-end link's page (/e/<token>#<fragment>; docs/encryption.md,
// "Public links (end to end)"). The key is in the fragment, which the
// browser never sends: this page derives the link key from it (and the
// password, when the link has one) in the encryption worker, proves it
// once, opens the sealed manifest and shows what the link holds. Every
// byte arrives sealed and is opened here: pictures, PDFs (pdf.js on the
// opened bytes), text, video and audio (streamed through the relay in
// crypt/stream.ts), and downloads when the link allows them. The server's page
// for this address loads nothing from elsewhere and sends no Referer
// (internal/httpapi middleware.go).
import { lazy, Suspense, useEffect, useMemo, useState, type FormEvent } from 'react'
import { ApiError, type Schemas } from '../../api/client'
import { call, faultOf, fromB64 } from '../../crypt/client'
import type { Entry, Entries } from '../../crypt/e2ee'
import type { Manifest } from '../../crypt/links'
import { pictureURL } from '../../crypt/picture'
import { playOnLink } from '../../crypt/stream'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { Button, ErrorText, Loading } from '../../ui/ui'
import { Brand } from '../Brand'
import { size } from '../files/paths'
import { sealedKind, sealedLimit } from '../files/sealedKinds'
import { Btn, Notice, Secret, SignedOutPage } from '../signin'
import '../public/public.css'
import './elink.css'

const PdfView = lazy(() => import('../files/PdfView'))

type Boot = Schemas['ELinkBoot']
type Info = Schemas['LinkInfo']

export default function ELink({ boot }: { boot: Boot }) {
  const fragment = useMemo(() => location.hash.slice(1), [])
  const info = boot.info
  const [manifest, setManifest] = useState<Manifest | null>(null)
  const [gone, setGone] = useState(!!boot.error)
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  useUsable(manifest !== null || gone || !!error || !!info?.hasPassword)
  useEffect(() => {
    document.title = manifest ? `${manifest.name} - Hearth Suite` : 'Hearth Suite'
  }, [manifest])

  const unlock = async (password?: string) => {
    if (!info) return
    setBusy(true)
    setError(null)
    try {
      const json = await call('linkUnlock', { token: boot.token, fragment, password, salt: info.salt ? fromB64(info.salt) : undefined })
      setManifest(JSON.parse(json) as Manifest)
    } catch (e) {
      const f = faultOf(e)
      if (f.code === 'link_not_found') setGone(true)
      else if (f.code === 'wrong_password' && info.hasPassword) setError(new ApiError(403, f.code, 'Wrong password'))
      else if (f.code === 'wrong_password' || f.code === 'link_address') setError(new ApiError(400, 'link_address', 'This link is not complete'))
      else setError(new ApiError(0, f.code, f.message))
    } finally {
      setBusy(false)
    }
  }
  // Another key pasted into the address bar of this page (only the
  // fragment changes, so the browser does not load the page again).
  useEffect(() => {
    const again = () => location.reload()
    window.addEventListener('hashchange', again)
    return () => window.removeEventListener('hashchange', again)
  }, [])
  // A link without a password opens at once.
  useEffect(() => {
    if (info && !info.hasPassword && fragment) void unlock()
    // Once, on arrival.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  if (gone || !info) return <SignedOutPage title="Link not found" />
  if (!fragment) return <SignedOutPage title="This link is not complete" />
  if (!manifest && info.hasPassword) return <Password busy={busy} error={error} onSubmit={(pw) => void unlock(pw)} />
  if (!manifest) {
    return error ? <SignedOutPage title="Link"><Notice error={error} /></SignedOutPage> : <div className="elink-wait"><Loading /></div>
  }
  return (
    <div className="pub">
      <header className="pub-bar">
        <Brand small />
        <span className="pub-owner elink-mark"><Icon name="lock" size={16} /><span>End-to-end encrypted</span></span>
      </header>
      <main className="pub-frame">
        <div className="pub-main">
          {manifest.dir ? <Folder token={boot.token} info={info} manifest={manifest} /> : <File token={boot.token} info={info} manifest={manifest} />}
        </div>
      </main>
    </div>
  )
}

function Password({ busy, error, onSubmit }: { busy: boolean; error: unknown; onSubmit: (pw: string) => void }) {
  const [pw, setPw] = useState('')
  const submit = (e: FormEvent) => {
    e.preventDefault()
    onSubmit(pw)
  }
  useEffect(() => {
    if (error) setPw('')
  }, [error])
  return (
    <SignedOutPage title="Password">
      <form className="sx-form" onSubmit={submit}>
        <Secret label="Password" name="password" autoComplete="off" required autoFocus aria-invalid={error ? true : undefined} value={pw} onChange={(e) => setPw(e.target.value)} />
        <Notice error={error} />
        <Btn kind="primary" type="submit" busy={busy}>Open</Btn>
      </form>
    </SignedOutPage>
  )
}

// pathOf is an entry's path below the link: its parents' server names
// and its own ('' for a file's own link, whose bytes are the link's).
function pathOf(entries: Entries, name: string, dir: boolean): string {
  if (!dir) return ''
  const chain: string[] = []
  for (let n: string | undefined = name; n; n = entries[n]?.parent || undefined) chain.unshift(n)
  return chain.join('/')
}

// save opens a file and hands it to the browser as a download.
async function save(token: string, path: string, e: Entry) {
  const blob = await call('linkFile', { token, path, fileKey: fromB64(e.key!), type: e.mime })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = e.name
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 60_000)
}

function DownloadButton({ token, path, entry, primary }: { token: string; path: string; entry: Entry; primary?: boolean }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  return (
    <>
      <Button kind={primary ? 'primary' : undefined} icon="download" busy={busy} className="pub-download"
        onClick={() => { setBusy(true); setError(null); save(token, path, entry).catch((e) => setError(new ApiError(0, 'elink', faultOf(e).message))).finally(() => setBusy(false)) }}>
        Download
      </Button>
      <ErrorText error={error} />
    </>
  )
}

function File({ token, info, manifest }: { token: string; info: Info; manifest: Manifest }) {
  const [printAt, setPrintAt] = useState<HTMLElement | null>(null)
  const [name, entry] = Object.entries(manifest.entries)[0] ?? []
  if (!entry) return <p className="muted pub-empty">Empty</p>
  return (
    <section className="pub-file">
      <h1 className="pub-title">{entry.name}</h1>
      <p className="muted">{size(entry.size)}</p>
      <div className="pub-stage"><Show token={token} path={pathOf(manifest.entries, name, false)} entry={entry} printAt={printAt} /></div>
      {info.download && <DownloadButton token={token} path="" entry={entry} primary />}
      {info.download && <span ref={setPrintAt} />}
    </section>
  )
}

function Folder({ token, info, manifest }: { token: string; info: Info; manifest: Manifest }) {
  const [error, setError] = useState<unknown>(null)
  const [parent, setParent] = useState('')
  const [open, setOpen] = useState<string | null>(null)
  const [printAt, setPrintAt] = useState<HTMLElement | null>(null)
  const e = manifest.entries
  const rows = Object.entries(e).filter(([, x]) => (x.parent || '') === parent)
    .sort(([, a], [, b]) => (a.dir === b.dir ? a.name.localeCompare(b.name) : a.dir ? -1 : 1))
  const trail: string[] = []
  for (let n: string | undefined = parent; n; n = e[n]?.parent || undefined) trail.unshift(n)
  const shown = open ? e[open] : null
  return (
    <section className="pub-folder">
      <div className="pub-head">
        <nav className="pub-crumbs" aria-label="Folder">
          <button onClick={() => setParent('')}>{manifest.name}</button>
          {trail.map((n) => (
            <span key={n}><span className="muted">/</span><button onClick={() => setParent(n)}>{e[n].name}</button></span>
          ))}
        </nav>
      </div>
      <ErrorText error={error} />
      {rows.length === 0 ? <p className="muted pub-empty">Empty</p> : (
        <ul className="list pub-list">
          {rows.map(([n, x]) => (
            <li key={n}>
              <button className="list-main" onClick={() => (x.dir ? setParent(n) : setOpen(n))}>
                <span className="list-icon"><Icon name={x.dir ? 'folder' : 'file'} /></span>
                <span className="list-text">
                  <span className="list-title">{x.name}</span>
                  <span className="muted">{x.dir ? 'Folder' : size(x.size)}</span>
                </span>
              </button>
              {!x.dir && info.download && (
                <button className="icon-btn" aria-label={`Download ${x.name}`} title="Download" onClick={() => { setError(null); save(token, pathOf(e, n, true), x).catch((err) => setError(new ApiError(0, 'elink', faultOf(err).message))) }}>
                  <Icon name="download" />
                </button>
              )}
            </li>
          ))}
        </ul>
      )}
      {open && shown && (
        <div className="pub-viewer" role="dialog" aria-label={shown.name}>
          <div className="pub-viewer-bar">
            <span className="pub-viewer-name">{shown.name}</span>
            {info.download && <span ref={setPrintAt} />}
            {info.download && <DownloadButton token={token} path={pathOf(e, open, true)} entry={shown} />}
            <button className="icon-btn" aria-label="Close" onClick={() => setOpen(null)}><Icon name="x" /></button>
          </div>
          <div className="pub-viewer-body"><Show token={token} path={pathOf(e, open, true)} entry={shown} printAt={printAt} /></div>
        </div>
      )}
    </section>
  )
}

type Shown = { kind: 'image' | 'video' | 'audio'; url: string; blob: boolean } | { kind: 'pdf'; data: Uint8Array } | { kind: 'text'; text: string } | { kind: 'none' }

// Show opens a file in the browser and draws it when it can. printAt:
// where a PDF's Print button goes (null: the link allows no downloads);
// this page's policy allows no frame to print from.
function Show({ token, path, entry, printAt }: { token: string; path: string; entry: Entry; printAt: HTMLElement | null }) {
  const [shown, setShown] = useState<Shown | null>(null)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    let gone = false
    let made: string | null = null
    const key = fromB64(entry.key!)
    const mime = entry.mime || 'application/octet-stream'
    const k = sealedKind(entry.name, mime)
    const whole = () => call('linkFile', { token, path, fileKey: key, type: mime })
    const media = k === 'video' || k === 'audio' ? k : null
    // Larger than is opened whole: the download only.
    const fits = k !== null && entry.size <= sealedLimit(k)
    void (async () => {
      let s: Shown
      if (media) {
        // Streamed through the relay; opened whole where it is not in
        // control.
        const src = await playOnLink(token, { url: `/api/v1/elink/${encodeURIComponent(token)}/content?path=${encodeURIComponent(path)}`, fileKey: key, mime,
          onFault: (m) => !gone && setError(new ApiError(0, 'elink', m)) })
        if (src) s = { kind: media, url: src, blob: false }
        else if (fits) s = { kind: media, url: (made = URL.createObjectURL(await whole())), blob: true }
        else s = { kind: 'none' }
      } else if (!fits) {
        s = { kind: 'none' }
      } else if (k === 'image' && mime !== 'image/heic') {
        s = { kind: 'image', url: (made = await pictureURL(await whole())), blob: true }
      } else if (k === 'pdf') {
        s = { kind: 'pdf', data: new Uint8Array(await (await whole()).arrayBuffer()) }
      } else if (k === 'text' || k === 'markdown') {
        s = { kind: 'text', text: await (await whole()).text() }
      } else {
        s = { kind: 'none' }
      }
      if (gone) {
        if (made) URL.revokeObjectURL(made)
        return
      }
      setShown(s)
    })().catch((e) => !gone && setError(new ApiError(0, 'elink', faultOf(e).message)))
    return () => {
      gone = true
      if (made) URL.revokeObjectURL(made)
    }
  }, [token, path, entry])
  if (error) return <ErrorText error={error} />
  if (!shown) return <Loading />
  switch (shown.kind) {
    case 'image': return <img className="pub-media" src={shown.url} alt={entry.name} />
    case 'video': return <video className="pub-media" src={shown.url} controls playsInline preload="metadata" aria-label={entry.name} />
    case 'audio': return <audio src={shown.url} controls preload="metadata" aria-label={entry.name} />
    case 'pdf': return <Suspense fallback={<Loading />}><div className="elink-pdf"><PdfView data={shown.data} print={{ into: printAt, frames: false }} /></div></Suspense>
    case 'text': return <pre className="pub-text">{shown.text}</pre>
    default: return <div className="pub-icon"><Icon name="file" size={48} /></div>
  }
}
