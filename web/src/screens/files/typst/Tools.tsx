// The editor's tools beside the co-editing bar (docs/typst-v2.md, step 6):
// the outline (the document's headings, each a jump to its line), the
// fonts a document can use (the bundled set; a pick inserts its name),
// and adding a picture or any file into the document's folder (a picture
// is inserted as #image). Its own chunk, loaded after the editor.
import { useRef, useState } from 'react'
import { IconButton, toast } from '../../../ui/ui'
import { RowMenu, type MenuAction } from '../../../ui/rowmenu'
import { filesApi } from '../fapi'
import fontsURL from './fonts.json?url'
import type { EditorHandle } from './Editor'

type Menu = { at: { x: number; y: number }; actions: MenuAction[] }

const picture = /\.(png|jpe?g|gif|svg|webp)$/i

export default function Tools({ handle, folder, onAdded }: {
  handle: React.RefObject<EditorHandle | null>; folder: string
  // onAdded: a file is in the folder now, for the preview to read it.
  onAdded: (name: string) => void
}) {
  const [menu, setMenu] = useState<Menu | null>(null)
  const input = useRef<HTMLInputElement>(null)
  const at = (e: React.MouseEvent) => {
    const r = (e.currentTarget as HTMLElement).getBoundingClientRect()
    return { x: r.left, y: r.bottom + 4 }
  }
  const outline = (e: React.MouseEvent) => {
    const lines = (handle.current?.text() ?? '').split('\n')
    const heads = lines.map((l, i) => ({ m: /^(=+)\s+(.*)$/.exec(l), i })).filter((h) => h.m)
    if (!heads.length) {
      toast('No headings')
      return
    }
    setMenu({
      at: at(e),
      actions: heads.slice(0, 200).map((h) => ({ label: '\u2003'.repeat(h.m![1].length - 1) + h.m![2], icon: 'list' as const, run: () => handle.current?.goto(h.i + 1, 1) })),
    })
  }
  const fonts = async (e: React.MouseEvent) => {
    const where = at(e)
    const list = (await (await fetch(fontsURL)).json()) as { font: { info: { family: string }[] } }[]
    const families = [...new Set(list.flatMap((f) => f.font.info.map((i) => i.family)))].sort()
    setMenu({ at: where, actions: families.map((f) => ({ label: f, icon: 'text' as const, run: () => handle.current?.insert(JSON.stringify(f)) })) })
  }
  const add = async (files: FileList | null) => {
    for (const f of Array.from(files ?? [])) {
      try {
        const saved = await filesApi.create(`${folder.replace(/\/$/, '')}/${f.name}`, f)
        handle.current?.insert(picture.test(saved.name) ? `#image(${JSON.stringify(saved.name)})\n` : JSON.stringify(saved.name))
        onAdded(saved.name)
      } catch (err) {
        toast(err instanceof Error ? err.message : `${f.name} could not be added`)
      }
    }
  }
  return (
    <span className="ty-tools">
      <IconButton icon="list" label="Outline" onClick={outline} />
      <IconButton icon="text" label="Fonts" onClick={(e) => void fonts(e)} />
      <IconButton icon="upload" label="Add a file" onClick={() => input.current?.click()} />
      <input ref={input} type="file" multiple hidden onChange={(e) => { void add(e.target.files); e.target.value = '' }} />
      {menu && <RowMenu at={menu.at} close={() => setMenu(null)} actions={menu.actions} />}
    </span>
  )
}
