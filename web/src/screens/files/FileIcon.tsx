// A file as a picture: its thumbnail (a PDF's or document's first page), or
// its type's icon when it has none. In a file of its own, so that the
// pickers and the PDF app have it without the rest of Files' pieces.
import { useState, type ReactNode } from 'react'
import { Icon } from '../../ui/icons'
import { urls, type Item } from './fapi'
import { iconOf, kindOf, type Kind } from './paths'
import '../../ui/kinds.css'
import './tile.css'

const pageKinds = new Set<Kind>(['pdf', 'doc', 'sheet', 'slides'])

// FileIcon is a thumbnail when there is one, else the type's icon. Images
// load lazily, so a long folder asks only for what is on screen.
export function FileIcon({ item, size = 20, thumb = 64 }: { item: Item; size?: number; thumb?: number }) {
  const [failed, setFailed] = useState(false)
  if (item.preview && !failed) {
    const img = <img src={urls.preview(item.path, thumb) + '&v=' + item.etag} alt="" loading="lazy" decoding="async" onError={() => setFailed(true)} />
    // A page (PDF, document) at row size is mostly white: its type's icon
    // sits on the corner so the row still says what the file is.
    if (!pageKinds.has(kindOf(item.mime))) return img
    return <>{img}<span className="kbadge"><Icon name={iconOf(item.mime)} size={14} /></span></>
  }
  return <Icon name={item.isDir && item.mount ? (item.mount === 'share' ? 'share' : item.mount === 'team' ? 'users' : 'folder') : iconOf(item.mime, item.isDir)} size={size} />
}

/** FileTile is what a card of a file shows: its whole first page (or
 *  picture), its name and a line under it. The card itself, a link, a
 *  button or an option, is the list's (tile.css, .tile). */
export function FileTile({ item, sub }: { item: Item; sub?: ReactNode }) {
  return (
    <>
      <span className={`thumb ${kindOf(item.mime, item.isDir)}`}><FileIcon item={item} size={32} thumb={devicePixelRatio > 1 ? 512 : 256} /></span>
      <span className="tile-text">
        <span className="tile-name" dir="auto">{item.name}</span>
        {sub && <span className="tile-sub">{sub}</span>}
      </span>
    </>
  )
}
