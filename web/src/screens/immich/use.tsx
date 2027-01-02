// What a photo of Immich's can be used for in Hearth: saved to Files, sent
// in a chat, attached to a mail; from the viewer and for a selection. The
// two that Talk and Mail take receive the original as a file, as the
// picker (Picker.tsx) hands it over.
import { lazy, Suspense, useState, type ReactNode } from 'react'
import { ApiError } from '../../api/client'
import { currentBoot } from '../../lib/boot'
import { handOver } from '../../lib/handover'
import { navigate } from '../../lib/router'
import { toast } from '../../ui/ui'
import type { IconName } from '../../ui/icons'
import { routeOf } from '../files/paths'
import { original } from './api'
import { photosApi } from './viewerApi'

const PickFolder = lazy(() => import('../files/PickFolder').then((m) => ({ default: m.PickFolder })))
const SendTo = lazy(() => import('../talk/sendto'))

// The most photos one use takes: each is fetched whole.
export const MOST = 200
// Talk and Mail get the bytes through the browser.
const MOST_SENT = 20

const originals = async (ids: string[]) => {
  const out: File[] = []
  for (const id of ids) out.push(await original(id))
  return out
}

/**
 * useOriginals gives the actions for photos (ids brings their ids when one
 * is chosen), the dialog open now, and what is being done ("Saving 3 of
 * 12").
 */
export function useOriginals() {
  const [open, setOpen] = useState<{ kind: 'save' | 'talk'; ids: string[] } | null>(null)
  const [doing, setDoing] = useState('')
  const apps = new Set(currentBoot()?.apps.map((a) => a.id))
  const save = async (ids: string[], folder: string) => {
    let done = 0
    let last: { id: number } | null = null
    let why = ''
    for (const id of ids) {
      setDoing(`Saving ${done + 1} of ${ids.length}`)
      try {
        last = await photosApi.save(id, folder)
        done++
      } catch (e) {
        why = e instanceof ApiError ? e.message : 'Connection lost'
        break
      }
    }
    setDoing('')
    if (why) toast(done ? `${done} of ${ids.length} saved. ${why}` : why)
    else toast(ids.length === 1 ? 'Saved to Files' : `${done} saved to Files`, { label: 'Show', run: () => navigate(`${routeOf(folder)}?view=list${last ? `&select=${last.id}` : ''}`) })
  }
  const mail = async (ids: string[]) => {
    setDoing('Attaching')
    try {
      handOver({ files: await originals(ids) })
      navigate('/mail/compose')
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Immich did not send the photo')
    } finally {
      setDoing('')
    }
  }
  const actions = (count: number, ids: () => Promise<string[]>): { label: string; icon: IconName; hidden: boolean; run: () => void }[] => {
    const with_ = (f: (ids: string[]) => void) => () => void ids().then((v) => { if (v.length) f(v) }, (e) => toast(e instanceof ApiError ? e.message : 'Immich did not answer'))
    return [
      { label: 'Save to Files', icon: 'folderPlus', hidden: count > MOST, run: with_((v) => setOpen({ kind: 'save', ids: v })) },
      { label: 'Send in Talk', icon: 'chat', hidden: !apps.has('talk') || count > MOST_SENT, run: with_((v) => setOpen({ kind: 'talk', ids: v })) },
      { label: 'Attach to a mail', icon: 'mail', hidden: !apps.has('mail') || count > MOST_SENT, run: with_((v) => void mail(v)) },
    ]
  }
  const close = () => setOpen(null)
  const dialog: ReactNode = open && (
    <Suspense fallback={null}>
      {open.kind === 'save'
        ? <PickFolder title="Save to Files" action="Save here" onClose={close} onPick={(folder) => { close(); void save(open.ids, folder) }} />
        : <SendTo files={() => originals(open.ids)} onClose={close} />}
    </Suspense>
  )
  return { actions, dialog, doing }
}
