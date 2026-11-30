import { useEffect } from 'react'
import type { FileSource } from './access'
import { Preview } from './Preview'
import { useTypstPreview } from './usePreview'
import './typst.css'

// TypstReadOnly is a .typ file's preview alone, for a public share: the
// visitor's browser compiles it, reading the files beside it through the
// share's link (or nothing, for a file shared on its own).
export function TypstReadOnly({ name, text, source }: { name: string; text: string; source: FileSource }) {
  const { previewer, compiled } = useTypstPreview(name, source)
  useEffect(() => previewer.update(text), [previewer, text])
  return (
    <div className="ty-public">
      {compiled.stopped && <p className="ty-stopped" role="status">{compiled.stopped}</p>}
      <Preview previewer={previewer} pages={compiled.pages} version={compiled.version} label="Preview" />
    </div>
  )
}
