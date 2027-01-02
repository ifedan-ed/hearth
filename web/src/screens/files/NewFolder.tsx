// New folder inside the folder pickers (PickFolder.tsx, which Mail's
// Save to Files, uploads, link uploads and the PDF tools use, and
// parts.tsx's move and copy picker). The button turns into a name field
// in place: Enter (or Create) makes the folder in the folder shown,
// through the Files API, which checks the name and the right to add
// there; the picker then opens the new folder, so the dialog's action
// ("Save here", "Choose", "Move") points at it. Escape (or Cancel) puts
// the button back without closing the dialog. A refusal, a name already
// taken or no permission, shows under the field and the name stays to fix.
import { useLayoutEffect, useRef, useState, type FormEvent, type KeyboardEvent } from 'react'
import { Button, ErrorText, IconButton } from '../../ui/ui'
import { filesApi } from './fapi'
import { join } from './paths'
import { uniqueName, validName } from './names'
import '../../ui/shared.css'

/**
 * Key by dir so navigation closes the field and drops any late answer.
 * onNaming pauses the picker's action until the destination is known.
 */
export function NewFolder({ dir, taken, onMade, onNaming }: {
  dir: string; taken: string[]; onMade: (path: string) => void; onNaming: (active: boolean) => void
}) {
  // null: the button; a string: the field, with what is typed.
  const [name, setName] = useState<string | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  const button = useRef<HTMLButtonElement>(null)
  // The field opens with its suggested name selected, to type over.
  const naming = name !== null
  useLayoutEffect(() => {
    if (!naming) return
    onNaming(true)
    input.current?.select()
    return () => onNaming(false)
  }, [naming, onNaming])
  const close = () => {
    setName(null)
    setError(null)
    setBusy(false)
    requestAnimationFrame(() => button.current?.focus())
  }
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const field = input.current
    if (!field || name === null || busy || !validName(name)) return
    setBusy(true)
    setError(null)
    try {
      const made = await filesApi.mkdir(join(dir, name.trim()))
      // Escape or navigating away while the request was in flight must
      // not switch the destination of a later move, copy or save.
      if (input.current !== field) return
      onMade(made.path)
      close()
    } catch (err) {
      if (input.current !== field) return
      setError(err)
      setBusy(false)
      field.focus()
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
      onClick={() => setName(uniqueName('New folder', taken))}>New folder</Button>
  }
  const bad = name !== '' && !validName(name)
  return (
    <form className="newfolder" onSubmit={submit} onKeyDown={keys}>
      <div className="newfolder-row">
        <input ref={input} aria-label="New folder name" maxLength={250} value={name} readOnly={busy} autoComplete="off" enterKeyHint="done"
          aria-invalid={bad || !!error || undefined} onChange={(e) => { setName(e.target.value); setError(null) }} />
        <Button kind="primary" type="submit" busy={busy} disabled={!validName(name)}>Create</Button>
        <IconButton type="button" icon="x" label="Cancel new folder" onClick={close} />
      </div>
      {bad ? <div className="error-text" role="alert">Not a valid name</div> : <ErrorText error={error} />}
    </form>
  )
}
