// Picking a PDF from one's files, for the signing screens reached without
// one (the navigation): folders to open, PDFs
// to choose, as a short list.
import { useState } from 'react'
import { useData } from '../../lib/data'
import { Icon } from '../../ui/icons'
import { ErrorText, Loading } from '../../ui/ui'
import { filesApi, type Item } from '../files/fapi'
import { parent } from '../files/paths'
import '../../ui/shared.css'

export function PdfPicker({ onPick, title }: { onPick: (it: Item) => void; title: string }) {
  const [dir, setDir] = useState('/')
  const { data, error } = useData(() => filesApi.list(dir), [dir])
  const shown = (data?.children ?? []).filter((c) => c.isDir || c.name.toLowerCase().endsWith('.pdf'))
  return (
    <div className="stack sign-picker">
      <p>{title}</p>
      <div className="sign-picker-path"><Icon name="folder" /> {dir}</div>
      <ErrorText error={error} />
      {!data && !error && <Loading />}
      <ul className="sign-list">
        {dir !== '/' && (
          <li><button className="sign-row" onClick={() => setDir(parent(dir))}><Icon name="folderUp" /><span className="sign-row-main">Up</span></button></li>
        )}
        {shown.map((c) => (
          <li key={c.id}>
            <button className="sign-row" onClick={() => (c.isDir ? setDir(c.path) : onPick(c))}>
              <Icon name={c.isDir ? 'folder' : 'file'} />
              <span className="sign-row-main">{c.name}</span>
            </button>
          </li>
        ))}
        {data && shown.length === 0 && <li className="muted">No PDFs here.</li>}
      </ul>
    </div>
  )
}
