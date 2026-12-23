// A Typst document at its own address, /typst/<file id>: the native apps
// open a .typ file here, in their web view, as they open Office's
// /office/<id> (Files' own address, /files/all/<path>, would draw the
// file over a web Files list the app's Done does not reach). ?edit=1
// starts in the editor, for a document the app has just made. In a
// browser, Close and Details lead to the file's folder in Files.
import { useEffect, useState } from 'react'
import { navigate } from '../../../lib/router'
import type { ScreenProps } from '../../../shell/modules'
import { NoAccess } from '../../../shell/noaccess'
import { Loading } from '../../../ui/ui'
import { filesApi, type Item } from '../fapi'
import { parent, routeOf } from '../paths'
import { TypstFile } from './TypstFile'
import '../files.css'

export default function TypstRoute({ path }: ScreenProps) {
  const id = Number(path.split('/')[2])
  const [item, setItem] = useState<Item | null>(null)
  const [error, setError] = useState<unknown>(null)
  // Read once: the editor stays where the person leaves it.
  const [edit] = useState(() => new URLSearchParams(location.search).get('edit') === '1')

  useEffect(() => {
    let live = true
    setItem(null)
    setError(null)
    filesApi.byId(id).then((it) => { if (live) setItem(it) }, (e) => { if (live) setError(e) })
    return () => { live = false }
  }, [id])
  useEffect(() => {
    if (item) document.title = `${item.name} - Hearth Suite`
  }, [item])

  if (error) return <NoAccess what="file" error={error} />
  if (!item) return <Loading />
  return (
    <TypstFile item={item} items={[item]} edit={edit} onOpen={() => {}}
      onClose={() => navigate(routeOf(parent(item.path)))}
      onDetails={() => navigate(`${routeOf(parent(item.path))}?details=${item.id}&name=${encodeURIComponent(item.name)}`)} />
  )
}
