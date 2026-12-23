// Send to Immich from Photos' timeline and its viewer: the transfers one
// after another and what is said of them. Its own chunk, fetched when it
// is chosen, so Photos carries none of it for someone without an Immich.
import { ApiError } from '../../api/client'
import { toast } from '../../ui/ui'
import { immichApi } from './api'

/** Send the viewer's photo (a file's id). */
export async function sendOne(id: number) {
  try {
    const r = await immichApi.send(id)
    toast(r.already ? 'Already in Immich' : 'Sent to Immich')
  } catch (e) {
    toast(e instanceof ApiError ? e.message : 'Not sent to Immich')
  }
}

/** Send a selection of wanted photos; files finds them. New ones, duplicates and failures are counted apart. */
export async function sendSelected(files: () => Promise<{ id: number }[]>, wanted: number) {
  let sent = 0, already = 0
  try {
    const ds = await files()
    if (ds.length !== wanted || !wanted) return toast('The selection changed. Select the photos again.')
    for (const d of ds) {
      try {
        if ((await immichApi.send(d.id)).already) already++
        else sent++
      } catch {
        /* counted below */
      }
    }
  } catch (e) {
    toast(e instanceof ApiError ? e.message : 'Could not load the selected photos')
    return
  }
  const failed = wanted - sent - already
  toast([sent && `${sent} sent to Immich`, already && `${already} already in Immich`, failed && `${failed} could not be sent`].filter(Boolean).join(', '))
}
