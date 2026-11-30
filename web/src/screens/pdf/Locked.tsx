// A PDF that needs a password to open: the workspace cannot draw it, so
// it offers to remove the password (with the password) as the file's new
// version, and opens it after. Only someone who may change the file can.
import { Icon } from '../../ui/icons'
import type { Agreed, PDFDoc } from './api'
import { useJob } from './tools/kit'
import { UnprotectForm } from './tools/Security'

export default function Locked({ id, apply, onOpen }: { id: number; apply: (fn: (etag: string, agreed: Agreed) => Promise<PDFDoc>) => Promise<boolean>; onOpen: () => void }) {
  const job = useJob()
  return (
    <div className="pdf-locked" data-surface="card">
      <Icon name="lock" size={32} />
      <h2>This PDF has a password</h2>
      <UnprotectForm job={job} id={id} apply={apply} onDone={onOpen} />
    </div>
  )
}
