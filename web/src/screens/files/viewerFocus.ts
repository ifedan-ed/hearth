// A file viewer can finish loading after the person opened a menu or
// another dialog. Its close button may take focus only if the foreground
// surface has not changed. The stable ref runs on mount, never on a render.
export function focusViewerClose(button: HTMLButtonElement | null) {
  if (!button) return
  const foreground = button.ownerDocument.activeElement?.closest('.popover, [role="menu"], [role="dialog"], [aria-modal="true"]')
  if (!foreground || foreground.contains(button)) button.focus({ preventScroll: true })
}
