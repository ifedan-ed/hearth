// Files' New menu: a new plain text file (.txt) or Markdown file (.md).
// A name, then the file is made in the open folder and opens in Files'
// own editors (the text editor of the viewer; Markdown formatted, with
// its editor), as every other New entry does (Maintainer, 2026-11-25).
import { useState, type FormEvent } from 'react'
import type { NewFileDialogProps } from '../../shell/modules'
import { Button, Dialog, ErrorText, Field } from '../../ui/ui'
import { filesApi } from './fapi'
import { join } from './paths'

// One kind of text file: what the dialog is called, the extension, the
// name it suggests and what a new file starts with.
type Kind = { title: string; ext: string; name: string; start: (name: string) => string; mime: string }

const text: Kind = { title: 'New text file', ext: 'txt', name: 'Text', start: () => '', mime: 'text/plain' }
// A Markdown file starts with its name as the heading, so it opens as a
// page rather than as an empty box.
const markdown: Kind = { title: 'New Markdown file', ext: 'md', name: 'Notes', start: (n) => `# ${n}\n\n`, mime: 'text/markdown' }

function NewText({ kind, folder, onDone, onClose }: NewFileDialogProps & { kind: Kind }) {
  const [name, setName] = useState(kind.name)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  // The name as typed, without the extension if it was typed too.
  const base = (name.trim() || kind.name).replace(new RegExp(`\\.${kind.ext}$`, 'i'), '')
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      onDone(await filesApi.create(join(folder, `${base}.${kind.ext}`), new Blob([kind.start(base)], { type: kind.mime })))
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog open title={kind.title} onClose={onClose}>
      <form className="stack" onSubmit={submit}>
        <Field label="Name" value={name} required maxLength={240} autoFocus onChange={(e) => setName(e.target.value)} onFocus={(e) => e.target.select()} />
        <p className="muted">{base}.{kind.ext}</p>
        <ErrorText error={error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={busy}>Create</Button>
        </div>
      </form>
    </Dialog>
  )
}

export const NewTextFile = (p: NewFileDialogProps) => <NewText kind={text} {...p} />
export const NewMarkdownFile = (p: NewFileDialogProps) => <NewText kind={markdown} {...p} />
