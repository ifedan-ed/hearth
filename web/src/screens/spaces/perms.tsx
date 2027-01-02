// Permissions of a space, library, list, page or list item: the shared
// permissions dialog (ui/perms.tsx) over Spaces' permission routes.
import { api } from '../../api/client'
import { PermissionsDialog, type Perms } from '../../ui/perms'
import type { Permissions, SpaceObject } from './sapi'

export function SpacePermissionsDialog({ open, onClose, space, object, title }: { open: boolean; onClose: () => void; space: number; object: SpaceObject; title: string }) {
  const q = `kind=${object.kind}&object=${object.id}${object.listId ? `&list=${object.listId}` : ''}`
  const load = (): Promise<Perms> => api<Permissions>('GET', `/spaces/${space}/permissions?${q}`)
  const save = (inherits: boolean, grants: Perms['grants'], before: Perms['grants']): Promise<Perms> => api<Permissions>('PUT', `/spaces/${space}/permissions`, { object, inherits, grants, before })
  const inherit = object.kind === 'space' ? undefined : { thing: object.kind, from: object.kind === 'item' ? 'its list' : 'the space' }
  return <PermissionsDialog open={open} onClose={onClose} title={title} load={load} save={save} inherit={inherit} />
}
