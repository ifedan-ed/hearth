// The viewer (screens/photos/viewer/Viewer.tsx) over a person's Immich:
// what one can do with a photo there. Favourite and Delete (to Immich's
// trash) show only when the key allows them and the photo is the
// person's own; a live photo shows its still.
import { ApiError } from '../../api/client'
import { IconButton, ask, toast } from '../../ui/ui'
import { download } from '../files/fapi'
import { Row } from '../photos/viewer/Info'
import { Viewer } from '../photos/viewer/Viewer'
import { immichApi, type Status } from './api'
import { FLAG, type Pic, type Pictures } from './library'
import { useOriginals } from './use'
import { originalURL, photosApi, videoURL, type Details } from './viewerApi'

/** Ask before photos go to Immich's trash, in the picker's words. */
export const askTrash = (n: number) =>
  ask(`Move ${n === 1 ? 'this photo' : `${n} photos`} to Immich's trash? Your Immich settings determine whether you can restore deleted photos.`, 'Delete')

export function ImmichViewer({ lib, can, index, onIndex, onClose, onFavourite, onGone }: {
  lib: Pictures
  can: Status | null
  index: number
  onIndex: (i: number) => void
  onClose: () => void
  onFavourite: (ids: Set<string>, on: boolean) => void
  onGone: (ids: Set<string>) => void
}) {
  const use = useOriginals()
  const favourite = async (p: Pic, on: boolean, again: () => void) => {
    try {
      await immichApi.favourite(p.id, on)
      toast(on ? 'Added to favourites' : 'Removed from favourites')
      onFavourite(new Set([p.id]), on)
      again()
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'That did not work')
    }
  }
  const remove = async (p: Pic) => {
    if (!(await askTrash(1))) return
    try {
      await immichApi.trash([p.id])
      toast("Moved to Immich's trash")
      onClose()
      onGone(new Set([p.id]))
    } catch (e) {
      toast(e instanceof ApiError ? e.message : 'That did not work')
    }
  }
  return (
    <Viewer<Details> lib={lib} index={index} onIndex={onIndex} onClose={onClose} busy={!!use.dialog}
      details={(id) => photosApi.details(id as string)}
      file={(d) => (d.mime.startsWith('video/') ? videoURL(d.id) : originalURL(d.id))}
      rows={(d) => <>
        {d.place && <Row icon="place" label={d.place} />}
        {d.description && <Row icon="text" label={d.description} />}
        {d.stack > 1 && <Row icon="group" label={`First of ${d.stack} stacked in Immich`} />}
      </>}
      tools={({ item, d, phone, again }) => {
        const p = item as Pic
        const fav = (p.flags & FLAG.favourite) !== 0
        const get = () => download(originalURL(p.id, true))
        return {
          first: can?.favourite && p.mine && <IconButton icon={fav ? 'starFilled' : 'star'} label={fav ? 'Remove from favourites' : 'Add to favourites'}
            onClick={() => void favourite(p, !fav, again)} />,
          last: <>
            {d && !phone && <IconButton icon="download" label="Download" onClick={get} />}
            {d && can?.trash && p.mine && <IconButton icon="trash" label="Delete" onClick={() => void remove(p)} />}
          </>,
          more: [
            { label: 'Download', icon: 'download', hidden: !phone, run: get },
            ...use.actions(1, () => Promise.resolve([p.id])),
          ],
        }
      }}>
      {use.doing && <p className="ip-doing" role="status">{use.doing}</p>}
      {use.dialog}
    </Viewer>
  )
}
