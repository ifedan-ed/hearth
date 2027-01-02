// The viewer over Hearth's own photos (Viewer.tsx draws it): what one can
// do with a photo that is a file in Files. Edit opens Files' picture
// editor over it (crop, turn, straighten, light and colour), which saves
// by Replace or as a copy; Archive and Hide are the person's own marks;
// with Immich connected, the picture can be sent there.
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { ApiError } from '../../../api/client'
import { IconButton, ask, toast } from '../../../ui/ui'
import { currentBoot } from '../../../lib/boot'
import { can, download, filesApi, P, urls, type Item } from '../../files/fapi'
import { F, photosApi, type Details, type Library } from '../api'
import { Viewer, type Seen } from './Viewer'

const Editor = lazy(() => import('../../files/image/Editor'))

// Pictures the editor saves in their own format or as a copy (not
// videos, not RAW).
const editable = (mime: string) => /^image\/(jpeg|png|webp|avif|heic|heif|tiff|bmp|x-ms-bmp)$/i.test(mime)

type Mark = 'archive' | 'unarchive' | 'hide' | 'unhide'

export function OwnViewer({ lib, index, onIndex, onClose, onChanged }: {
  lib: Library
  index: number
  onIndex: (i: number) => void
  onClose: () => void
  // The library changed (an action here): the timeline refreshes, and
  // shows the copy made of this photo, if one was.
  onChanged: (copy?: number) => void
}) {
  const [editing, setEditing] = useState<Item | null>(null)
  const pendingEdit = useRef(0)
  useEffect(() => () => { pendingEdit.current++ }, [lib, index])

  const act = async ({ item, again }: Seen<Details>, action: Parameters<typeof photosApi.act>[1], note: string) => {
    const id = item.id as number
    if (action === 'delete' && !(await ask('Move this photo to the trash?', 'Delete'))) return
    try {
      await photosApi.act([id], action)
      toast(note)
      if (action === 'favourite' || action === 'unfavourite') {
        lib.patch(id, action === 'favourite' ? F.favourite : 0, action === 'favourite' ? 0 : F.favourite)
        again()
      }
      onChanged()
      if (action !== 'favourite' && action !== 'unfavourite') onClose()
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'That did not work')
    }
  }

  // mark archives or hides the photo (or undoes it): marks are the
  // person's own and never change the file. The viewer closes on it (the
  // photo leaves this view); Undo puts it back.
  const mark = async (id: number, action: Mark, note: string, undo: Mark) => {
    try {
      await photosApi.act([id], action)
      toast(note, { label: 'Undo', run: () => void photosApi.act([id], undo).then(() => onChanged(), () => toast('That did not work')) })
      onChanged()
      onClose()
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'That did not work')
    }
  }

  const edit = async (details: Details) => {
    // A swipe can open a different photo before the permissions arrive.
    const request = ++pendingEdit.current
    try {
      const file = await filesApi.byId(details.id)
      if (request !== pendingEdit.current) return
      if (file.crypt || file.id !== details.id || !editable(file.mime)) {
        toast('Cannot edit this photo. Reopen it and try again.')
        return
      }
      setEditing(file)
    } catch (e) {
      if (request === pendingEdit.current) toast(e instanceof ApiError ? e.message : 'Cannot open the editor')
    }
  }
  return (
    <Viewer<Details> lib={lib} index={index} onIndex={onIndex} onClose={onClose} busy={!!editing}
      details={(id) => photosApi.details(id as number)}
      file={(d) => urls.content(d.path)} live={(d) => d.livePath && urls.content(d.livePath)}
      link={(d) => ({ href: '/files' + folderOf(d.path) + '?view=list&select=' + d.id, text: folderOf(d.path) })}
      tools={(v) => {
        const { item, d, video, phone } = v
        const fav = (item.flags & F.favourite) !== 0
        const canEdit = !!d && !video && editable(d.mime) && !!currentBoot()?.pictures
        const get = () => { if (d) download(urls.content(d.path, true)) }
        const id = item.id as number
        return {
          first: <>
            <IconButton icon={fav ? 'starFilled' : 'star'} label={fav ? 'Remove from favourites' : 'Add to favourites'}
              onClick={() => act(v, fav ? 'unfavourite' : 'favourite', fav ? 'Removed from favourites' : 'Added to favourites')} />
            {canEdit && <IconButton icon="editImage" label="Edit" onClick={() => void edit(d)} />}
          </>,
          // On a phone the bar holds the date and five buttons; Download
          // goes to More.
          last: <>
            {d && !phone && <IconButton icon="download" label="Download" onClick={get} />}
            {d?.editable && <IconButton icon="trash" label="Delete" onClick={() => act(v, 'delete', 'Moved to the trash')} />}
          </>,
          more: [
            (item.flags & F.archived)
              ? { label: 'Unarchive', icon: 'unarchive', run: () => void mark(id, 'unarchive', 'Unarchived', 'archive') }
              : { label: 'Archive', icon: 'archive', run: () => void mark(id, 'archive', 'Archived', 'unarchive') },
            (item.flags & F.hidden)
              ? { label: 'Unhide', icon: 'eye', run: () => void mark(id, 'unhide', 'No longer hidden', 'hide') }
              : { label: 'Hide', icon: 'hidden', run: () => void mark(id, 'hide', 'Hidden', 'unhide') },
            { label: 'Edit', icon: 'editImage', hidden: !canEdit, run: () => d && void edit(d) },
            { label: 'Download', icon: 'download', hidden: !phone || !d, run: get },
            { label: 'Send to Immich', icon: 'upload', hidden: !currentBoot()?.immichSend, run: () => d && void import('../../immich/send').then((m) => m.sendOne(d.id)) },
          ],
        }
      }}>
      {editing && (
        <Suspense fallback={null}>
          <Editor item={editing} writable={can(editing, P.update)} onClose={() => setEditing(null)}
            onSaved={(it) => { setEditing(null); onChanged(it.id === editing.id ? 0 : it.id) }} />
        </Suspense>
      )}
    </Viewer>
  )
}

function folderOf(p: string) {
  return p.slice(0, p.lastIndexOf('/')) || '/'
}
