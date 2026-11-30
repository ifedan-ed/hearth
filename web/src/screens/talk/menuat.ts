// Where a menu opened from the composer goes: above its button, its foot
// just over it. RowMenu places a menu by its top corner, so the menu's
// height is worked out from its rows (the row height token --click, the
// separators) before it draws.
import type { MenuAction } from '../../ui/rowmenu'

export function aboveButton(anchor: DOMRect, actions: MenuAction[], x = anchor.left): { x: number; y: number } {
  const shown = actions.filter((a) => a === 'sep' || !a.hidden)
  const row = parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--click')) || 36
  const seps = shown.filter((a) => a === 'sep').length
  const height = (shown.length - seps) * row + seps * 9 + 10
  return { x, y: anchor.top - 6 - height }
}
