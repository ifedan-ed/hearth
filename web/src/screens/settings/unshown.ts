// Used where an order of the apps is edited (AppOrder.tsx): kept out of
// shell/appOrder.ts, which is on the first page.

/**
 * withUnshown puts back, into a new order of the apps a person was shown,
 * the ids the stored order named beyond them (an app this person does not
 * have, such as Spaces without a team space): each right after the id that
 * came before it in the stored order, so it keeps its place for the day
 * the person gets the app, and in the admins' default for everyone else.
 */
export function withUnshown(next: string[], stored: string[]): string[] {
  const out = [...next]
  stored.forEach((id, i) => {
    if (out.includes(id)) return
    const before = stored.slice(0, i).reverse().find((x) => out.includes(x))
    out.splice(before ? out.indexOf(before) + 1 : 0, 0, id)
  })
  return out
}
