// An applicant's application in their editor: a PDF, kept in the
// organiser's Files, which the interviewers who meet them can read.
import { useRef } from 'react'
import { Link } from '../../lib/router'
import { Button, ErrorText, useAction } from '../../ui/ui'
import type { Edit } from './DayPage'
import { iapi, type Person } from './iapi'

export function Application({ edit, p }: { edit: Edit; p: Person }) {
  const { day, set } = edit
  const file = useRef<HTMLInputElement>(null)
  const put = useAction(async (f: File) => set(await iapi.setApplication(day.id, p.id, f)))
  const drop = useAction(async () => set(await iapi.dropApplication(day.id, p.id)))
  return (
    <div className="iv-link">
      <input ref={file} type="file" hidden accept="application/pdf,.pdf" aria-label="Application as a PDF"
        onChange={(e) => { const f = e.target.files?.[0]; e.target.value = ''; if (f) void put.run(f) }} />
      {!!p.file && <Link className="btn btn-secondary" href={`/files/id/${p.file}`}>Application.pdf</Link>}
      <Button type="button" icon={p.file ? undefined : 'upload'} busy={put.busy} onClick={() => file.current?.click()}>{p.file ? 'Replace' : 'Add application'}</Button>
      {!!p.file && <Button type="button" kind="ghost" busy={drop.busy} onClick={() => void drop.run()}>Remove</Button>}
      <ErrorText error={put.error ?? drop.error} />
    </div>
  )
}
