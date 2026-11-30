// Work that can wait until the page has nothing else to do: what is
// fetched or loaded ahead of its use (the header's menus, the launcher's
// recent files), so that it never competes with the first paint.

/**
 * whenIdle runs a task when the browser is idle (within five seconds at
 * the latest) and returns how to call it off. Safari has no
 * requestIdleCallback: a short wait stands in for it.
 */
export function whenIdle(task: () => void): () => void {
  if (typeof requestIdleCallback === 'function') {
    const id = requestIdleCallback(task, { timeout: 5000 })
    return () => cancelIdleCallback(id)
  }
  const id = setTimeout(task, 1200)
  return () => clearTimeout(id)
}
