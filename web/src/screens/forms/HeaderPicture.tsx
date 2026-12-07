// A form's header picture in the editor: the picture as the form shows
// it, with Upload picture, From Files and Remove (the server's
// SetHeader, internal/forms header.go: the picture is kept in the form's
// folder in the owner's Files and shown on the form's own page). In the
// parts' chunk (parts.ts), beside the editor.
import { useRef, useState } from 'react'
import { PickFiles } from '../files/pick'
import { Button, ErrorText, useAction } from '../../ui/ui'
import { fapi, type Form } from './fapi'

export default function HeaderPicture({ form, onSaved, editable }: { form: Form; onSaved: (f: Form) => void; editable: boolean }) {
  const input = useRef<HTMLInputElement>(null)
  const [picking, setPicking] = useState(false)
  const upload = useAction(async (file: File) => onSaved(await fapi.header(form.id, file)))
  const fromFiles = useAction(async (path: string) => onSaved(await fapi.headerFromFiles(form.id, path)))
  const remove = useAction(async () => onSaved(await fapi.removeHeader(form.id)))
  const busy = upload.busy || fromFiles.busy || remove.busy
  if (!editable && !form.header) return null
  return (
    <section className={`forms-header-pic${form.header ? ' has-pic' : ''}`} aria-label="Header picture">
      {form.header && <img src={form.header} srcSet={`${form.header} 1024w, ${form.header}&w=2048 2048w`} sizes="(max-width: 832px) 100vw, 800px" alt="" />}
      {editable && (
        <div className="forms-header-actions">
          <input ref={input} type="file" accept="image/jpeg,image/png,image/gif,image/webp" hidden
            onChange={(e) => { const f = e.target.files?.[0]; e.target.value = ''; if (f) void upload.run(f) }} />
          <Button kind="ghost" icon="picture" busy={upload.busy} disabled={busy} onClick={() => input.current?.click()}>{form.header ? 'Change picture' : 'Add a header picture'}</Button>
          <Button kind="ghost" icon="folder" disabled={busy} onClick={() => setPicking(true)}>From Files</Button>
          {form.header && <Button kind="ghost" icon="trash" busy={remove.busy} disabled={busy} onClick={() => void remove.run()}>Remove picture</Button>}
        </div>
      )}
      <ErrorText error={upload.error ?? fromFiles.error ?? remove.error} />
      {picking && (
        <PickFiles title="Choose a header picture" action="Choose" accept={(it) => /^image\/(jpeg|png|gif|webp)$/.test(it.mime ?? '')}
          onClose={() => setPicking(false)} onPick={(f) => { setPicking(false); void fromFiles.run(f[0].path) }} />
      )}
    </section>
  )
}
