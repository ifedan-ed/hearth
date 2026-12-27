// Opening a notebook shared with one from its notice in the bell
// (/notes/shared/<share>): loaded at that address only.
import { api, type Schemas } from '../../api/client'
import { navigate } from '../../lib/router'
import { ask } from '../../ui/ui'
import { napi, type Notebook } from './napi'

// openShare opens the notebook at the section wanted (none, or not there: its
// first), placing the share in one's files first when it has no place and
// the person says so. False when the share is not theirs any more.
export async function openShare(share: number, books: Notebook[], setBooks: (books: Notebook[]) => void): Promise<boolean> {
  // ?section=<id>: a section's link opened by someone the notebook is shared
  // with (the link's page sends them here) opens at that section.
  const wanted = Number(new URLSearchParams(location.search).get('section'))
  const openIn = (list: Notebook[], file: number) => {
    const secs = list.find((b) => b.id === file)?.sections ?? []
    const to = secs.find((x) => x.id === wanted) ?? secs[0]
    navigate(to ? `/notes/s/${to.id}` : '/notes', true)
  }
  const { shares } = await api<{ shares: Schemas['Incoming'][] }>('GET', '/shares/with-me')
  const s = shares.find((x) => x.shareId === share || x.also?.includes(share))
  if (!s) return false
  // Not among those drawn from memory: placed since they were read.
  if (s.path) openIn(books.some((b) => b.id === s.fileId) ? books : await napi.notebooks(), s.fileId)
  else if (await ask(`${s.name} · ${s.ownerName || s.owner}`, 'Add to my notes', false)) {
    await api('POST', `/shares/${share}/place`)
    const list = await napi.notebooks()
    setBooks(list)
    openIn(list, s.fileId)
  } else navigate('/notes', true)
  return true
}
