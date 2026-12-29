// A page's version history in the frame's sidebar, as SharePoint's:
// every saved version (minor) and published one (major), who and when;
// one can be opened read-only and restored as the newest draft.
import { useState } from 'react'
import { api } from '../../../api/client'
import { useData } from '../../../lib/data'
import { AppSidebar } from '../../../ui/layout'
import { Badge, Button, Dialog, ErrorText, useAction } from '../../../ui/ui'
import { Waiting } from '../../../ui/waiting'
import type { Page, PageVersion } from '../sapi'
import type { SpaceCtx } from '../SpacesScreen'
import { BlockView } from './blocks'

const when = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

export function VersionsPanel({ ctx, page, onClose, onRestored }: { ctx: SpaceCtx; page: Page; onClose: () => void; onRestored: (p: Page) => void }) {
  const base = `/spaces/${ctx.space.id}/pages/${page.id}`
  const { data, error, reload } = useData(() => api<{ versions: PageVersion[] }>('GET', `${base}/versions`), [page.id, page.version])
  const [open, setOpen] = useState<PageVersion | null>(null)
  const restore = useAction(async (v: string) => {
    onRestored(await api<Page>('POST', `${base}/versions/${v}/restore`))
    setOpen(null)
  })
  const show = useAction(async (v: string) => setOpen(await api<PageVersion>('GET', `${base}/versions/${v}`)))
  return (
    <AppSidebar title="Version history" subtitle={page.title} label="Version history" onClose={onClose}>
      {!data ? <Waiting error={error} retry={reload} /> : (
        <ul className="pg-versions">
          {data.versions.map((v) => (
            <li key={v.version}>
              <button type="button" onClick={() => void show.run(v.version)} aria-label={`Version ${v.version}`}>
                <span className="pg-version-no">{v.version}</span>
                <span className="pg-version-text">
                  <span>{v.author || 'Someone'} · {when.format(new Date(v.createdAt))}</span>
                  {v.comment && <span className="muted">{v.comment}</span>}
                </span>
                {v.published && <Badge tone="ok">Published</Badge>}
              </button>
            </li>
          ))}
        </ul>
      )}
      <ErrorText error={show.error} />
      <Dialog open={!!open} title={open ? `${open.title} (version ${open.version})` : ''} onClose={() => setOpen(null)} wide>
        {open && (
          <div className="stack">
            <div className="pg-grid pg-preview">
              {(open.content?.blocks ?? []).map((b) => <div key={b.id} className={`pg-blk span-${b.span || 3}`}><BlockView block={b} ctx={ctx} /></div>)}
            </div>
            <ErrorText error={restore.error} />
            <div className="actions">
              {open.version !== page.version && <Button kind="primary" icon="restore" busy={restore.busy} onClick={() => void restore.run(open.version)}>Restore this version</Button>}
            </div>
          </div>
        )}
      </Dialog>
    </AppSidebar>
  )
}
