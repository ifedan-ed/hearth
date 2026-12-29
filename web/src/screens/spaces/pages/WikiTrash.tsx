// A space's trash (internal/spaces wiki.go): deleted pages, each with the
// pages that went with it, kept for 30 days. Editors restore; managers
// delete for good.
import { api } from '../../../api/client'
import { useData } from '../../../lib/data'
import { ask, Button, Dialog, ErrorText, toast, useAction } from '../../../ui/ui'
import { Waiting } from '../../../ui/waiting'
import { can } from '../sapi'
import type { SpaceCtx } from '../SpacesScreen'
import type { Schemas } from '../../../api/client'

type Trashed = Schemas['TrashedPage']

const date = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' })

export function WikiTrash({ ctx, onClose, onRestored }: { ctx: SpaceCtx; onClose: () => void; onRestored: () => void }) {
  const { space } = ctx
  const trash = useData(() => api<{ pages: Trashed[] }>('GET', `/spaces/${space.id}/trash`))
  const restore = useAction(async (p: Trashed) => {
    await api('POST', `/spaces/${space.id}/trash/${p.id}/restore`)
    toast(`Restored ${p.title}`)
    await trash.reload()
    await ctx.reloadContents()
    onRestored()
  })
  const purge = useAction(async (p: Trashed) => {
    if (!(await ask(`Delete ${p.title}${p.pages > 1 ? ` and ${p.pages - 1} more` : ''} for good?`, 'Delete'))) return
    await api('DELETE', `/spaces/${space.id}/trash/${p.id}`)
    await trash.reload()
  })
  const pages = trash.data?.pages ?? []
  return (
    <Dialog open title="Trash" onClose={onClose}>
      {!trash.data ? <Waiting error={trash.error} retry={trash.reload} /> : pages.length === 0 ? <p className="muted">The trash is empty</p> : (
        <ul className="wiki-trash" aria-label="Deleted pages">
          {pages.map((p) => (
            <li key={p.id}>
              <span className="wiki-trash-text">
                <span className="wiki-trash-title">{p.icon && `${p.icon} `}{p.title}{p.pages > 1 && <span className="muted"> +{p.pages - 1}</span>}</span>
                <span className="muted">{p.deletedBy && `${p.deletedBy} · `}{date.format(new Date(p.deletedAt))}</span>
              </span>
              <Button onClick={() => void restore.run(p)}>Restore</Button>
              {can(space.level, 'full') && <Button kind="danger" onClick={() => void purge.run(p)}>Delete</Button>}
            </li>
          ))}
        </ul>
      )}
      <ErrorText error={restore.error ?? purge.error} />
    </Dialog>
  )
}
