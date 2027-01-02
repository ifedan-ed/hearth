// The end-to-end links of one item (a file or folder inside an end-to-end
// folder, or the folder itself): make one (password, end, view only or
// download), copy one again, change it, revoke it. Laid out as the
// Sharing section's links (screens/files/sharing.css), in a dialog of its
// own because it needs one's keys unlocked. Its own chunk: loaded when
// opened.
import { useEffect, useState } from 'react'
import { ApiError } from '../api/client'
import { currentBoot } from '../lib/boot'
import { endDate, endDay as day } from '../lib/format'
import { EndDate } from '../ui/enddate'
import { Icon } from '../ui/icons'
import { Copy, copyText } from '../ui/copy'
import { ask, Button, Dialog, ErrorText, Field, IconButton, toast } from '../ui/ui'
import { addressAgain, linksOf, makeLink, revoke, setOptions, type Link } from './links'
import '../screens/files/sharing.css'

// The item: its server name (null for the end-to-end folder itself), its
// path and id in one's tree, and the name people see.
export type LinkItem = { name: string | null; path: string; id: number; label: string }

// lastOf is the last moment a link made then may have under the
// organisation's limit of days (a minute less, for the way there).
const lastOf = (made: number, days?: number) => (days ? new Date(made + days * 864e5 - 60_000).toISOString() : '')
// endOf is the end of a picked day as it is kept (endDay the reverse): the
// day's own, or on the last day allowed its last moment.
export const endOf = (d: string, made: number, days?: number) => {
  const last = lastOf(made, days)
  return d ? (d === day(last) ? last : `${d}T23:59:59Z`) : undefined
}

export default function LinksDialog({ root, item, onClose }: { root: string; item: LinkItem; onClose: () => void }) {
  const [links, setLinks] = useState<Link[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [made, setMade] = useState<{ id: number; address: string } | null>(null)
  const policy = currentBoot()?.sharing
  const load = () => linksOf(root).then((all) => setLinks(all.filter((l) => l.entry === item.id)), setError)
  useEffect(() => {
    void load()
    // One item per opening.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [root, item.id])

  const change = async (fn: () => Promise<unknown>) => {
    setError(null)
    try {
      await fn()
      await load()
    } catch (e) {
      setError(e)
    }
  }

  return (
    <Dialog open title={`Links: ${item.label}`} onClose={onClose} page="close">
      <div className="sharing">
        <ErrorText error={error} />
        {policy?.noLinks ? <p className="muted">Links are off</p> : <NewLink item={item} root={root} needPassword={!!policy?.linkPassword} maxDays={policy?.linkDays ?? 0}
          onMade={(l, address) => { setMade({ id: l.id, address }); void load() }} />}
        {links?.map((l) => (
          <LinkCard key={l.id} link={l} root={root} address={made?.id === l.id ? made.address : null}
            onChange={(download, expires) => change(() => setOptions(l, download, expires))}
            onRevoke={() => change(async () => {
              if (await ask('Revoke this link? It stops working at once.', 'Revoke')) await revoke(l)
            })} />
        ))}
      </div>
    </Dialog>
  )
}

// NewLink makes a link: a password (needed when the organisation asks
// one), an end (at most the organisation's days), and download on or off.
function NewLink({ root, item, needPassword, maxDays, onMade }: {
  root: string; item: LinkItem; needPassword: boolean; maxDays: number; onMade: (l: Link, address: string) => void
}) {
  const [password, setPassword] = useState('')
  const [end, setEnd] = useState('')
  const [download, setDownload] = useState(true)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const max = day(lastOf(Date.now(), maxDays)) || undefined
  const submit = async () => {
    setBusy(true)
    setError(null)
    try {
      const { link, address } = await makeLink(root, item.name, item.path, { password: password || undefined, download, expires: end ? new Date(endOf(end, Date.now(), maxDays)!) : undefined })
      setPassword('')
      onMade(link, address)
      toast('Link made')
    } catch (e) {
      setError(e instanceof ApiError ? e : new ApiError(0, 'elink', e instanceof Error ? e.message : 'The link was not made'))
    } finally {
      setBusy(false)
    }
  }
  return (
    <form className="stack" aria-label="New link" onSubmit={(e) => { e.preventDefault(); void submit() }}>
      <Field label="Password" type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)}
        required={needPassword} maxLength={200} />
      <Field label="Ends" type="date" value={end} min={day(new Date(Date.now() + 864e5).toISOString())} max={max} onChange={(e) => setEnd(e.target.value)} />
      <label className="share-toggle">
        <input type="checkbox" checked={download} onChange={(e) => setDownload(e.target.checked)} />
        <span>Allow download</span>
      </label>
      <ErrorText error={error} />
      <div className="actions"><Button type="submit" kind="primary" icon="link" busy={busy}>Create link</Button></div>
    </form>
  )
}

// LinkCard is one link: its address (the new one at once; an older one
// opened from the folder's keep on Copy), its facts, download and end,
// and Revoke.
function LinkCard({ link: l, root, address, onChange, onRevoke }: {
  link: Link; root: string; address: string | null; onChange: (download: boolean, expires?: string) => Promise<void>; onRevoke: () => Promise<void>
}) {
  const [shown, setShown] = useState<string | null>(address)
  useEffect(() => setShown(address), [address])
  const copyAgain = async () => {
    try {
      const a = await addressAgain(root, l)
      setShown(a)
      if (await copyText(a)) toast('Copied')
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Not copied')
    }
  }
  const facts = [l.hasPassword ? 'Password' : '', l.download ? '' : 'View only', l.expiresAt ? `Ends ${endDate(l.expiresAt)}` : ''].filter(Boolean).join(' · ')
  return (
    <article className="share-link" aria-label="Link">
      <div className="share-link-top">
        <span className="share-link-icon"><Icon name="link" size={18} /></span>
        <span className="share-item-text">
          <span className="share-item-name">Link</span>
          {facts && <span className="muted small">{facts}</span>}
        </span>
        {!shown && <Button icon="copy" onClick={() => void copyAgain()}>Copy</Button>}
        <IconButton icon="trash" label="Revoke link" onClick={() => void onRevoke()} />
      </div>
      {shown && <Copy value={shown} label="Link address" />}
      <div className="share-link-options">
        <div className="share-option-row">
          <span>Allow download</span>
          <label className="share-toggle">
            <input type="checkbox" aria-label="Allow download" checked={l.download} onChange={(e) => void onChange(e.target.checked, l.expiresAt)} />
          </label>
        </div>
        <div className="share-option-row">
          <span>Ends</span>
          <span className="share-inline">
            <EndDate label="End date" value={day(l.expiresAt)} min={day(new Date(Date.now() + 864e5).toISOString())}
              onSave={(d) => void onChange(l.download, endOf(d, Date.parse(l.createdAt), currentBoot()?.sharing?.linkDays))} />
            {l.expiresAt && <IconButton icon="x" label="No end" onClick={() => void onChange(l.download, undefined)} />}
          </span>
        </div>
      </div>
    </article>
  )
}
