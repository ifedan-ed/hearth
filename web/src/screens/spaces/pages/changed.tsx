// The second of two people saving one page is told so, and chooses: what
// they typed stays in the editor until then, and either version is in the
// page's history.
import { ApiError } from '../../../api/client'
import { Button } from '../../../ui/ui'

export const pageChanged = (e: unknown) => e instanceof ApiError && e.code === 'page_changed'

// gone says of a save refused because the page is no longer there what
// happened and that nothing typed is lost (for its catch).
export const gone = (e: unknown): never => {
  throw e instanceof ApiError && e.status === 404 ? new ApiError(404, e.code, 'This page was deleted, or you may no longer open it. Your text is still here.') : e
}

export function PageChanged({ busy, onReplace, onDiscard }: { busy: boolean; onReplace: () => void; onDiscard: () => void }) {
  return (
    <div className="error-text pg-changed" role="alert">
      <span>The page changed meanwhile</span>
      <Button type="button" disabled={busy} onClick={onReplace}>Replace</Button>
      <Button type="button" kind="danger" disabled={busy} onClick={onDiscard}>Discard mine</Button>
    </div>
  )
}
