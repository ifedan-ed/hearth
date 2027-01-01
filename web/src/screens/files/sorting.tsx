// Sorting a list of files: the folder browser's, Favourites' and a tag's.
import { useState } from 'react'

export type SortKey = 'name' | 'size' | 'mtime'
type Sort = { key: SortKey; asc: boolean }

export function stored<T extends string>(key: string, fallback: T): T {
  try {
    return (localStorage.getItem(key) as T) || fallback
  } catch {
    return fallback
  }
}
export function store(key: string, v: string) {
  try {
    localStorage.setItem(key, v)
  } catch {
    /* not kept: fine */
  }
}

const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })

export function sortItems<T extends { name: string; isDir: boolean; size: number; mtime: string }>(items: T[], key: SortKey, asc: boolean): T[] {
  const dir = asc ? 1 : -1
  return [...items].sort((a, b) => {
    if (a.isDir !== b.isDir) return a.isDir ? -1 : 1 // folders first, always
    const c = key === 'name' ? collator.compare(a.name, b.name) : key === 'size' ? a.size - b.size : a.mtime.localeCompare(b.mtime)
    return (c || collator.compare(a.name, b.name)) * dir
  })
}

// useSort is a list's sorting, kept in the browser under the list's name.
export function useSort(list: string) {
  const [sort, setSort] = useState<Sort>(() => ({ key: stored(`${list}-sort`, 'name') as SortKey, asc: stored(`${list}-asc`, '1') === '1' }))
  const by = (key: SortKey) => {
    const s = { key, asc: sort.key === key ? !sort.asc : true }
    setSort(s)
    store(`${list}-sort`, s.key)
    store(`${list}-asc`, s.asc ? '1' : '0')
  }
  return { sort, by }
}

// SortHeads are the column heads: a press sorts, a second one turns it round.
export function SortHeads({ sort, by }: { sort: Sort; by: (key: SortKey) => void }) {
  const mark = (key: SortKey) => sort.key === key && (sort.asc ? ' ↑' : ' ↓')
  return (
    <>
      <button onClick={() => by('name')} aria-label="Sort by name">Name{mark('name')}</button>
      <button className="c-size" onClick={() => by('size')} aria-label="Sort by size">Size{mark('size')}</button>
      <button className="c-date" onClick={() => by('mtime')} aria-label="Sort by date">Modified{mark('mtime')}</button>
    </>
  )
}
