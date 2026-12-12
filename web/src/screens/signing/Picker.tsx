// Picking a PDF from one's files, for the signing screens reached without
// one (the navigation): folders to open, PDFs
// to choose, as a short list. The search field above finds PDFs by name in
// every folder (files/PickSearch); clearing it brings the folder back.
import { useState } from 'react'
import { useData } from '../../lib/data'
import { Icon } from '../../ui/icons'
import { ErrorText, Loading } from '../../ui/ui'
import { filesApi, type Item } from '../files/fapi'
import { parent } from '../files/paths'
import { PickSearchField, useNameSearch } from '../files/PickSearch'
import '../../ui/shared.css'

const isPdf = (it: Item) => it.name.toLowerCase().endsWith('.pdf')

export function PdfPicker({ onPick, title }: { onPick: (it: Item) => void; title: string }) {
  const [dir, setDir] = useState('/')
  const [q, setQ] = useState('')
  const found = useNameSearch(q, isPdf)
  const { data, error } = useData(() => filesApi.list(dir), [dir])
  const shown = (data?.children ?? []).filter((c) => c.isDir || isPdf(c))
  return (
    <div className="stack sign-picker">
      <p>{title}</p>
      <PickSearchField q={q} setQ={setQ} onEnter={() => { found.now().then((hits) => { if (hits[0]) onPick(hits[0]) }, () => {}) }} />
      {found.searching ? (
        <>
          <ErrorText error={found.error} />
          {!found.hits && !found.error && <Loading />}
          <ul className="sign-list" aria-label="Found">
            {found.hits?.map((c) => (
              <li key={c.id}>
                <button className="sign-row" onClick={() => onPick(c)}>
                  <Icon name="file" />
                  <span className="sign-row-main"><span>{c.name}</span><span className="small muted">{parent(c.path)}</span></span>
                </button>
              </li>
            ))}
            {found.hits?.length === 0 && <li className="muted">No matches</li>}
          </ul>
        </>
      ) : (
        <>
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
        </>
      )}
    </div>
  )
}
