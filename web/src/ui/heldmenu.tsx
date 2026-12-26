// The menu of a row that a press and hold opens too (Talk's chats, a file
// listed on Home): RowMenu, come up under the finger. What lifting it
// brings to the page behind the menu (a click, Android's own long press)
// is no press outside: only one that began there closes it.
import { useRef, type ComponentProps, type MouseEvent } from 'react'
import { RowMenu } from './rowmenu'

export function HeldMenu(props: ComponentProps<typeof RowMenu>) {
  const pressed = useRef(false)
  const guard = (e: MouseEvent) => {
    if (pressed.current || (e.target as Element).className !== 'menu-scrim') return
    e.preventDefault()
    e.stopPropagation()
  }
  return (
    <div onPointerDownCapture={() => (pressed.current = true)} onClickCapture={guard} onContextMenuCapture={guard}>
      <RowMenu {...props} />
    </div>
  )
}
