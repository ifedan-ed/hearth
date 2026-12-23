// A space's settings (full control): the name and description, whether
// members may share its files, page approval, who may comment under its
// pages and whether comments are moderated, hubs, the navigation's
// links, its access (Manage access), a template's lists and pages, its pages published to the web,
// and deleting a space that is no team's.
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { ask, Button, ErrorText, Field, IconButton, toast, useAction } from '../../ui/ui'
import { SpacePermissionsDialog } from './perms'
import { SpaceLinks } from './publish'
import type { Link as SpaceLink, Space } from './sapi'
import { SpacePage, type SpaceCtx } from './SpacesScreen'

type Plan = Schemas['SetUpPlan']
type Use = Plan['uses'][number]
type Part = Use['present'][number]

const useName: Record<Use['use'], string> = { club: 'Club', family: 'Family', project: 'Project', class: 'Class' }

// Template fills the space from a template (internal/spaces uses.go): its
// lists and wiki pages, only those not there yet, and a home page when the
// person ticks it. What it would add stands here before anything is
// pressed; a space that has all of it says so and offers nothing again.
function Template({ ctx }: { ctx: SpaceCtx }) {
  const { space } = ctx
  const { data: plan, error, reload } = useData(() => api<Plan>('GET', `/spaces/${space.id}/set-up`), [space.id])
  // What the person chose, else what the space was set up as.
  const [chosen, choose] = useState<Use['use'] | ''>('')
  const use = plan && (plan.uses.find((u) => u.use === chosen) ?? plan.uses.find((u) => u.setUp) ?? plan.uses[0])
  // The home page: ticked for a space that keeps the one it was made
  // with, never by itself over one a person wrote.
  const [homeTick, setHomeTick] = useState<boolean | null>(null)
  const home = homeTick ?? (!!plan && !plan.homeEdited && !!use && !use.setUp)
  const run = useAction(async () => {
    await api('POST', `/spaces/${space.id}/set-up`, { use: use!.use, replaceHome: home })
    setHomeTick(null)
    await ctx.reloadSpace()
    await ctx.reloadContents()
    await reload()
    toast('Added to the space')
    if (home) navigate(`/spaces/${space.slug}`)
  })
  const done = use?.setUp && use.missing.length === 0
  return (
    <section className="stack" aria-label="Start from a template">
      <h3>Start from a template</h3>
      <ErrorText error={error ?? run.error} />
      {use && (
        <>
          <div className="field">
            <label htmlFor="space-use">Template</label>
            <select id="space-use" value={use.use} onChange={(e) => { choose(e.target.value as Use['use']); setHomeTick(null) }}>
              {plan.uses.map((u) => <option key={u.use} value={u.use}>{useName[u.use]}{u.setUp ? ' (in use)' : ''}</option>)}
            </select>
          </div>
          {done && <p role="status">This space is set up as: {useName[use.use]}</p>}
          <Parts title="Will be added" parts={use.missing} />
          <Parts title="Already here, left as it is" parts={use.present} />
          {!done && (
            <>
              <label className="check-row"><input type="checkbox" checked={home} onChange={(e) => setHomeTick(e.target.checked)} />{space.homePageId ? 'Replace the home page' : 'Add a home page'}</label>
              {!!space.homePageId && home && <p className="muted">The home page as it is now stays in its version history{plan.homeEdited && ', with the changes made to it'}.</p>}
              <div className="actions pub-start"><Button type="button" busy={run.busy} onClick={() => void run.run()}>{use.setUp ? 'Add what is missing' : 'Add to this space'}</Button></div>
            </>
          )}
        </>
      )}
    </section>
  )
}

// Parts names a template's lists and wiki pages.
function Parts({ title, parts }: { title: string; parts: Part[] }) {
  if (parts.length === 0) return null
  return (
    <div>
      <h4 className="muted">{title}</h4>
      <ul className="space-parts" aria-label={title}>
        {parts.map((p) => <li key={p.kind + p.title}><Icon name={p.kind === 'list' ? 'table' : 'wiki'} size={18} /><span>{p.title}</span><span className="muted">{p.kind === 'list' ? 'List' : 'Wiki page'}</span></li>)}
      </ul>
    </div>
  )
}

export default function SpaceSettings({ ctx }: { ctx: SpaceCtx }) {
  const { space } = ctx
  const [title, setTitle] = useState(space.title)
  const [description, setDescription] = useState(space.description)
  const [pageApproval, setPageApproval] = useState(space.pageApproval)
  const [membersShare, setMembersShare] = useState(space.membersShare)
  const [comments, setComments] = useState(space.comments)
  const [moderation, setModeration] = useState(space.moderation)
  const [isHub, setIsHub] = useState(space.isHub)
  const [hubId, setHubId] = useState(space.hubId ?? 0)
  const [nav, setNav] = useState<SpaceLink[]>(space.nav)
  const [hubs, setHubs] = useState<Space[]>([])
  const [perms, setPerms] = useState(false)
  useUsable(true)
  useEffect(() => {
    api<{ spaces: Space[] }>('GET', '/spaces/hubs').then((r) => setHubs(r.spaces.filter((h) => h.id !== space.id)), () => setHubs([]))
  }, [space.id])
  const save = useAction(async () => {
    await api<Space>('PUT', `/spaces/${space.id}`, { title, description, nav: nav.filter((l) => l.title || l.url), pageApproval, membersShare, comments, moderation, isHub, hubId: isHub ? 0 : hubId })
    await ctx.reloadSpace()
    toast('Saved')
  })
  const del = useAction(async () => {
    if (!(await ask(`Delete ${space.title} with its pages, libraries and lists?`, 'Delete space'))) return
    await api('DELETE', `/spaces/${space.id}`)
    navigate('/spaces')
  })
  const move = (i: number, by: number) => setNav((n) => {
    const out = [...n]
    const [x] = out.splice(i, 1)
    out.splice(i + by, 0, x)
    return out
  })
  return (
    <SpacePage title="Settings" actions={<Button icon="shield" onClick={() => setPerms(true)}>Manage access</Button>}>
      <form className="space-settings" onSubmit={(e: FormEvent) => { e.preventDefault(); void save.run() }}>
        <section className="stack">
          <h3>Title and description</h3>
          <Field label="Name" required maxLength={100} value={title} onChange={(e) => setTitle(e.target.value)} />
          <Field label="Description" maxLength={1000} value={description} onChange={(e) => setDescription(e.target.value)} />
        </section>
        <section className="stack">
          <h3>Sharing</h3>
          <label className="check-row"><input type="checkbox" checked={membersShare} onChange={(e) => setMembersShare(e.target.checked)} />Members who can edit may share</label>
        </section>
        <section className="stack">
          <h3>Pages</h3>
          <label className="check-row"><input type="checkbox" checked={pageApproval} onChange={(e) => setPageApproval(e.target.checked)} />Pages and news need an owner's approval before they are published</label>
        </section>
        <section className="stack">
          <h3>Comments</h3>
          <div className="field">
            <label htmlFor="space-comments">Who may comment</label>
            <select id="space-comments" value={comments} onChange={(e) => setComments(e.target.value as Space['comments'])}>
              <option value="readers">Everyone who can view</option>
              <option value="members">Members</option>
              <option value="off">Off</option>
            </select>
          </div>
          {comments !== 'off' && (
            <div className="field">
              <label htmlFor="space-moderation">Moderation</label>
              <select id="space-moderation" value={moderation} onChange={(e) => setModeration(e.target.value as Space['moderation'])}>
                <option value="default">Organisation setting</option>
                <option value="on">On</option>
                <option value="off">Off</option>
              </select>
            </div>
          )}
        </section>
        <section className="stack">
          <h3>Hub</h3>
          <label className="check-row"><input type="checkbox" checked={isHub} onChange={(e) => setIsHub(e.target.checked)} />This space is a hub</label>
          {!isHub && (
            <div className="field">
              <label htmlFor="space-hub">Joined hub</label>
              <select id="space-hub" value={hubId} onChange={(e) => setHubId(Number(e.target.value))}>
                <option value={0}>None</option>
                {hubs.map((h) => <option key={h.id} value={h.id}>{h.title}</option>)}
              </select>
            </div>
          )}
        </section>
        <section className="stack space-links-edit">
          <h3>Navigation</h3>
          {nav.map((l, i) => (
            <div className="field-row" key={i}>
              <div className="field"><input aria-label={`Link ${i + 1} title`} placeholder="Title" value={l.title} onChange={(e) => setNav((n) => n.map((x, j) => j === i ? { ...x, title: e.target.value } : x))} /></div>
              <div className="field grow"><input aria-label={`Link ${i + 1} address`} placeholder="https:// or /files" value={l.url} onChange={(e) => setNav((n) => n.map((x, j) => j === i ? { ...x, url: e.target.value } : x))} /></div>
              <IconButton icon="arrowUp" label="Move up" type="button" disabled={i === 0} onClick={() => move(i, -1)} />
              <IconButton icon="arrowDown" label="Move down" type="button" disabled={i === nav.length - 1} onClick={() => move(i, 1)} />
              <IconButton icon="x" label={`Remove link ${i + 1}`} type="button" onClick={() => setNav((n) => n.filter((_, j) => j !== i))} />
            </div>
          ))}
          <div><Button type="button" kind="ghost" icon="plus" onClick={() => setNav((n) => [...n, { title: '', url: '' }])}>Add link</Button></div>
        </section>
        <ErrorText error={save.error ?? del.error} />
        <div className="actions">
          {space.kind === 'communication' && <Button type="button" kind="danger" onClick={() => void del.run()} busy={del.busy}>Delete space</Button>}
          <Button kind="primary" type="submit" busy={save.busy}>Save</Button>
        </div>
      </form>
      <div className="space-settings"><Template ctx={ctx} /></div>
      {/* Outside the form: its dialog has a form of its own. */}
      <div className="space-settings"><SpaceLinks space={space} /></div>
      <SpacePermissionsDialog open={perms} onClose={() => setPerms(false)} space={space.id} object={{ kind: 'space', id: space.id }} title={space.title} />
    </SpacePage>
  )
}
