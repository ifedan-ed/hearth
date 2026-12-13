// New folder inside the folder pickers (PickFolder.tsx, which Mail's
// Save to Files, uploads, link uploads and the PDF tools use, and
// parts.tsx's move and copy picker). The button turns into a name field
// in place: Enter (or Create) makes the folder in the folder shown,
// through the Files API, which checks the name and the right to add
// there; the picker then opens the new folder, so the dialog's action
// ("Save here", "Choose", "Move") points at it. Escape (or Cancel) puts
// the button back without closing the dialog. A refusal, a name already
// taken or no permission, shows under the field and the name stays to fix.
import { useEffect, useRef, useState, type FormEvent, type KeyboardEvent } from 'react'
import { Button, ErrorText, IconButton } from '../../ui/ui'
import { filesApi } from './fapi'
import { join, uniqueName, validName } from './paths'
import '../../ui/shared.css'

/**
 * dir is the folder shown; taken its folders' names, for the suggested
 * name (null while loading: the server still refuses a taken one);
 * onMade gets the new folder's path.
 */
export function NewFolder({ dir, taken, onMade }: { dir: string; taken: string[] | null; onMade: (path: string) => void }) {
  // null: the button; a string: the field, with what is typed.
  const [name, setName] = useState<string | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  const button = useRef<HTMLButtonElement>(null)
  // Going to another folder closes the field: the name was for this one.
  useEffect(() => { setName(null); setError(null) }, [dir])
  // The field opens with its suggested name selected, to type over.
  const naming = name !== null
  useEffect(() => { if (naming) input.current?.select() }, [naming])
  const close = () => {
    setName(null)
    setError(null)
    requestAnimationFrame(() => button.current?.focus())
  }
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (name === null || busy || !validName(name)) return
    setBusy(true)
    setError(null)
    try {
      const made = await filesApi.mkdir(join(dir, name.trim()))
      onMade(made.path)
      close()
    } catch (err) {
      setError(err)
      input.current?.focus()
    } finally {
      setBusy(false)
    }
  }
  // Escape is kept from the dialog, which would close on it.
  const keys = (e: KeyboardEvent) => {
    if (e.key !== 'Escape') return
    e.preventDefault()
    e.stopPropagation()
    close()
  }
  if (name === null) {
    return <Button ref={button} type="button" icon="folderPlus" className="newfolder-btn"
      onClick={() => setName(uniqueName('New folder', taken ?? []))}>New folder</Button>
  }
  const bad = name !== '' && !validName(name)
  return (
    <form className="newfolder" onSubmit={submit} onKeyDown={keys}>
      <div className="newfolder-row">
        <input ref={input} aria-label="New folder name" maxLength={250} value={name} autoComplete="off" enterKeyHint="done"
          aria-invalid={bad || !!error || undefined} onChange={(e) => { setName(e.target.value); setError(null) }} />
        <Button kind="primary" type="submit" busy={busy} disabled={!validName(name)}>Create</Button>
        <IconButton type="button" icon="x" label="Cancel new folder" onClick={close} />
      </div>
      {bad ? <div className="error-text" role="alert">Not a valid name</div> : <ErrorText error={error} />}
    </form>
  )
}
