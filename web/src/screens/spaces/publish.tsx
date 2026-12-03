// Publishing to the web (internal/spaces publish.go): a space, its wiki or
// one page with the wiki pages under it, as a read-only public link with
// an optional password and end date. The dialog lists the thing's links
// (copy, take down) and makes new ones; Settings lists every link of the
// space. The server decides who may publish and what a link shows; the
// organisation's policy can turn publishing off (boot's sharing).
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { currentBoot } from '../../lib/boot'
import { Badge, Button, Copy, Dialog, ErrorText, Field, IconButton, PasswordField, ask, toast, useAction } from '../../ui/ui'
import type { Space } from './sapi'
import './publish.css'

export type PublicLink = Schemas['PublicLink']

// publishAllowed: the organisation lets this person publish to the web.
export function publishAllowed() {
  const s = currentBoot()?.sharing
  return !s?.noLinks && !s?.noPublish
}

// mayPublish mirrors the server's rule for the space itself: managers,
// and editors where members may share.
export function mayPublish(space: Space, level = space.level) {
  return publishAllowed() && (level === 'full' || (level === 'edit' && space.membersShare))
}

const date = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' })
export const linkURL = (l: PublicLink) => `${location.origin}${l.path}`
const kindName: Record<string, string> = { space: 'Whole space', wiki: 'Wiki', page: 'Page' }

// LinkRow is one link: its address to copy, what it shows, its password
// and end, and Take down.
export function LinkRow({ space, link, onGone, what }: { space: number; link: PublicLink; onGone: () => void; what?: boolean }) {
  const down = useAction(async () => {
    if (!(await ask('Anyone using this link loses access.', 'Take down'))) return
    await api('DELETE', `/spaces/${space}/public-links/${link.id}`)
    toast('Link taken down')
    onGone()
  })
  return (
    <li className="pub-link">
      <div className="pub-link-head">
        {what && <span className="pub-link-what">{link.kind === 'page' ? link.title : kindName[link.kind]}</span>}
        {link.hasPassword && <Badge>Password</Badge>}
        {link.expiresAt && <Badge>Ends {date.format(new Date(link.expiresAt))}</Badge>}
        <span className="muted pub-link-by">{link.createdBy}</span>
        <IconButton icon="trash" label="Take down" onClick={() => void down.run()} />
      </div>
      <Copy value={linkURL(link)} label="Link" />
      <ErrorText error={down.error} />
    </li>
  )
}

// PublishDialog shows and makes the links of one thing: the space, its
// wiki, or a page (and its subpages).
export function PublishDialog({ space, kind, pageId, title, open, onClose }: {
  space: Space; kind: 'space' | 'wiki' | 'page'; pageId?: number; title: string; open: boolean; onClose: () => void
}) {
  const [links, setLinks] = useState<PublicLink[] | null>(null)
  const [password, setPassword] = useState('')
  const [ends, setEnds] = useState('')
  const policy = currentBoot()?.sharing
  const load = () => api<{ links: PublicLink[] }>('GET', `/spaces/${space.id}/public-links${kind === 'page' ? `?page=${pageId}` : ''}`)
    .then((r) => setLinks(r.links.filter((l) => l.kind === kind && (kind !== 'page' || l.targetId === pageId))), () => setLinks([]))
  useEffect(() => {
    if (open) void load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, kind, pageId])
  const make = useAction(async () => {
    // The end is the end of the chosen day, in the person's own zone.
    const expiresAt = ends ? new Date(`${ends}T23:59:59`).toISOString() : undefined
    await api<PublicLink>('POST', `/spaces/${space.id}/public-links`, { kind, pageId, password: password || undefined, expiresAt })
    setPassword('')
    setEnds('')
    toast('Published')
    await load()
  })
  const tomorrow = new Date(Date.now() + 864e5).toISOString().slice(0, 10)
  const last = policy?.linkDays ? new Date(Date.now() + policy.linkDays * 864e5).toISOString().slice(0, 10) : undefined
  return (
    <Dialog open={open} title={`Publish ${title}`} onClose={onClose}>
      <div className="stack">
        {links && links.length > 0 && (
          <ul className="pub-links" aria-label="Public links">
            {links.map((l) => <LinkRow key={l.id} space={space.id} link={l} onGone={() => void load()} />)}
          </ul>
        )}
        <form className="stack" onSubmit={(e: FormEvent) => { e.preventDefault(); void make.run() }}>
          <div className="field-row pub-new">
            <PasswordField label={policy?.linkPassword ? 'Password' : 'Password (optional)'} required={policy?.linkPassword} maxLength={200}
              autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} className="grow" />
            <Field label={last ? 'Ends' : 'Ends (optional)'} type="date" min={tomorrow} max={last} required={!!last} value={ends}
              onChange={(e) => setEnds(e.target.value)} className="grow" />
          </div>
          <ErrorText error={make.error} />
          <div className="actions"><Button kind="primary" icon="globe" type="submit" busy={make.busy}>Create link</Button></div>
        </form>
      </div>
    </Dialog>
  )
}

// SpaceLinks is Settings' list of every public link of the space, with
// Publish for the space and its wiki.
export function SpaceLinks({ space }: { space: Space }) {
  const [links, setLinks] = useState<PublicLink[] | null>(null)
  const [open, setOpen] = useState<'space' | 'wiki' | null>(null)
  const load = () => api<{ links: PublicLink[] }>('GET', `/spaces/${space.id}/public-links`).then((r) => setLinks(r.links), () => setLinks([]))
  useEffect(() => {
    void load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [space.id])
  if (!publishAllowed()) return null
  return (
    <section className="stack">
      <h3>Published to the web</h3>
      {links && links.length > 0 && (
        <ul className="pub-links" aria-label="Public links">
          {links.map((l) => <LinkRow key={l.id} space={space.id} link={l} what onGone={() => void load()} />)}
        </ul>
      )}
      <div className="actions pub-start">
        <Button type="button" icon="globe" onClick={() => setOpen('space')}>Publish space</Button>
        <Button type="button" icon="wiki" onClick={() => setOpen('wiki')}>Publish wiki</Button>
      </div>
      <PublishDialog space={space} kind={open ?? 'space'} title={open === 'wiki' ? 'wiki' : space.title} open={open !== null}
        onClose={() => { setOpen(null); void load() }} />
    </section>
  )
}
