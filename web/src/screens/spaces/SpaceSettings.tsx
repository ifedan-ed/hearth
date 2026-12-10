// A space's settings (full control): the name and description, whether
// members may share its files, page approval, who may comment under its
// pages and whether comments are moderated, hubs, the navigation's
// links, its access (Manage access), its pages published to the web,
// and deleting a space that is no team's.
import { useEffect, useState, type FormEvent } from 'react'
import { api } from '../../api/client'
import { navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { ask, Button, ErrorText, Field, IconButton, toast, useAction } from '../../ui/ui'
import { SpacePermissionsDialog } from './perms'
import { SpaceLinks } from './publish'
import type { Link as SpaceLink, Space } from './sapi'
import { SpacePage, type SpaceCtx } from './SpacesScreen'

// SetUp makes the space ready for a use (internal/spaces uses.go): its
// lists, wiki pages and a home page of what is new, coming up and to do.
function SetUp({ ctx }: { ctx: SpaceCtx }) {
  const [use, setUse] = useState('club')
  const run = useAction(async () => {
    if (!(await ask('This adds lists and wiki pages and replaces the home page.', 'Set up', false))) return
    await api('POST', `/spaces/${ctx.space.id}/set-up`, { use })
    await ctx.reloadSpace()
    await ctx.reloadContents()
    toast('Set up')
    navigate(`/spaces/${ctx.space.slug}`)
  })
  return (
    <section className="stack">
      <h3>Set up for</h3>
      <div className="field-row">
        <div className="field grow">
          <label htmlFor="space-use">Use</label>
          <select id="space-use" value={use} onChange={(e) => setUse(e.target.value)}>
            <option value="club">Club</option>
            <option value="family">Family</option>
            <option value="project">Project</option>
            <option value="class">Class</option>
          </select>
        </div>
      </div>
      <ErrorText error={run.error} />
      <div className="actions pub-start"><Button type="button" busy={run.busy} onClick={() => void run.run()}>Set up</Button></div>
    </section>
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
              <input aria-label={`Link ${i + 1} title`} placeholder="Title" value={l.title} onChange={(e) => setNav((n) => n.map((x, j) => j === i ? { ...x, title: e.target.value } : x))} />
              <input aria-label={`Link ${i + 1} address`} className="grow" placeholder="https:// or /files" value={l.url} onChange={(e) => setNav((n) => n.map((x, j) => j === i ? { ...x, url: e.target.value } : x))} />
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
      <div className="space-settings"><SetUp ctx={ctx} /></div>
      {/* Outside the form: its dialog has a form of its own. */}
      <div className="space-settings"><SpaceLinks space={space} /></div>
      <SpacePermissionsDialog open={perms} onClose={() => setPerms(false)} space={space.id} object={{ kind: 'space', id: space.id }} title={space.title} />
    </SpacePage>
  )
}
