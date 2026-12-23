// Save a web page: an address, and the section it goes to. Hearth fetches
// the page and keeps its main text and pictures (internal/notes/clip.go,
// SaveWebPage). It works where there is no bookmarks bar: on a phone.
import { useState, type FormEvent } from 'react'
import { api } from '../../api/client'
import { navigate } from '../../lib/router'
import { Button, Dialog, ErrorText, Field, Loading } from '../../ui/ui'
import { rememberSection } from './napi'
import { SectionSelect, useSections } from './SectionSelect'

export default function SavePage({ onClose, onSaved }: { onClose: () => void; onSaved: (section: number) => void }) {
  const [url, setURL] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const { books, section, setSection } = useSections(setError)
  const save = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      const { id } = await api<{ id: string }>('POST', '/notes/web-page', { sectionId: section, url })
      rememberSection(section)
      onClose()
      navigate(`/notes/p/${id}`)
      onSaved(section)
    } catch (err) {
      setError(err)
      setBusy(false)
    }
  }
  return (
    <Dialog open title="Save a web page" onClose={onClose}>
      <form className="stack" onSubmit={save}>
        <Field label="Address" type="text" inputMode="url" autoCapitalize="none" autoCorrect="off" spellCheck={false} placeholder="https://" required maxLength={4096} value={url} onChange={(e) => setURL(e.target.value)} autoFocus />
        {books ? <SectionSelect books={books} section={section} setSection={setSection} /> : !error && <Loading />}
        <ErrorText error={error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" busy={busy} disabled={!section || !url.trim()}>Save</Button>
        </div>
      </form>
    </Dialog>
  )
}
