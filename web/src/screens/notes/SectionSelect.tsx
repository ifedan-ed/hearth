// SectionSelect is the section something new goes to: the one last used,
// else one's own default folder (made when missing, as for a new page),
// never someone else's notebook that happens to come first.
import { useEffect, useState } from 'react'
import { lastSection, napi, type Notebook } from './napi'

export function useSections(onError: (e: unknown) => void) {
  const [books, setBooks] = useState<Notebook[] | null>(null)
  const [section, setSection] = useState(0)
  useEffect(() => {
    napi.notebooks().then((b) => {
      setBooks(b)
      const all = b.filter((x) => x.canEdit).flatMap((x) => x.sections)
      const pick = all.find((s) => s.id === lastSection())?.id ?? all.find((s) => s.default)?.id
      if (pick) setSection(pick)
      else napi.defaultFolder().then((d) => napi.notebooks().then((list) => { setBooks(list); setSection(d.sectionId) }), onError)
    }, onError)
    // Once, when it opens.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  return { books, section, setSection }
}

export function SectionSelect({ books, section, setSection }: { books: Notebook[]; section: number; setSection: (id: number) => void }) {
  return (
    <label className="field">
      <span>Section</span>
      <select value={section} onChange={(e) => setSection(Number(e.target.value))} aria-label="Section">
        {books.filter((b) => b.canEdit).map((b) => (
          <optgroup key={b.id} label={b.name}>
            {b.sections.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
          </optgroup>
        ))}
      </select>
    </label>
  )
}
