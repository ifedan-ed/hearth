// One of the modules' actions on selected files (shell/modules.ts,
// fileActions.selection) as a button on a single file, where there is no
// row menu: the viewers' bars and the details' Sharing. Nothing where no
// module offers it, or not for this file.
import { Suspense, useState } from 'react'
import { useRegistry } from '../../shell/registry'
import { Button, IconButton } from '../../ui/ui'
import type { Item } from './fapi'

export function ItemAction({ id, item, text, onDone }: { id: string; item: Item; text?: boolean; onDone?: () => void }) {
  const action = useRegistry().selectionActions([item]).find((a) => a.id === id)
  const [open, setOpen] = useState(false)
  if (!action) return null
  const Act = action.dialog
  return (
    <>
      {text ? <Button icon={action.icon} onClick={() => setOpen(true)}>{action.label}</Button>
        : <IconButton icon={action.icon} label={action.label} onClick={() => setOpen(true)} />}
      {open && <Suspense fallback={null}><Act items={[item]} onDone={() => onDone?.()} onClose={() => setOpen(false)} /></Suspense>}
    </>
  )
}
