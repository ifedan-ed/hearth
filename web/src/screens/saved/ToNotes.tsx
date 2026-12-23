// Words of a saved page into Notes: a page of its own in the section
// chosen, the words as a quotation, with the page's address and the day
// above them (Notes' clipper makes it: internal/notes/clip.go).
import { useState } from 'react'
import { api } from '../../api/client'
import { navigate } from '../../lib/router'
import { Button, Dialog, ErrorText, Field, Loading, toast, useAction } from '../../ui/ui'
import { rememberSection } from '../notes/napi'
import { SectionSelect, useSections } from '../notes/SectionSelect'
import type { OpenPage } from './api'
// With napi, as every other screen that uses it: the two are then one chunk
// (scripts/size.mjs, "notes"), not one more on the first page's list.
import '../notes/notes.css'

export default function ToNotes({ page, html, onClose }: { page: OpenPage; html: string; onClose: () => void }) {
  const [error, setError] = useState<unknown>(null)
  const { books, section, setSection } = useSections(setError)
  const [title, setTitle] = useState(page.title.slice(0, 200))
  const save = useAction(async () => {
    const { id } = await api<{ id: string }>('POST', '/notes/clip', { sectionId: section, url: page.url, title: title.trim(), html: `<blockquote>${html}</blockquote>`, selection: true })
    rememberSection(section)
    getSelection()?.removeAllRanges()
    onClose()
    toast('Saved to Notes', { label: 'Open', run: () => navigate(`/notes/p/${id}`) })
  })
  return (
    <Dialog open title="Save to Notes" onClose={onClose}>
      {!books ? (error ? <ErrorText error={error} /> : <Loading />) : (
        <form className="stack" onSubmit={(e) => { e.preventDefault(); void save.run() }}>
          <Field label="Title" value={title} maxLength={200} onChange={(e) => setTitle(e.target.value)} />
          <SectionSelect books={books} section={section} setSection={setSection} />
          <ErrorText error={error ?? save.error} />
          <div className="actions">
            <Button type="button" onClick={onClose}>Cancel</Button>
            <Button kind="primary" type="submit" busy={save.busy} disabled={!section}>Save</Button>
          </div>
        </form>
      )}
    </Dialog>
  )
}
