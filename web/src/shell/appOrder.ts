// The apps in a person's order (Appearance, "Apps"; the admins' default
// in Theming), as the server sends it with the page (Boot.theming.apps):
// a list of app ids and the ones hidden. The header's row and the app
// menu draw from it.

export type Arrangement = { order: string[] | null; hidden: string[] | null }

/**
 * arrange puts apps (given in the registry's order) in the stored order.
 * An app the list does not name (one added after the list was saved)
 * goes right after the app before it in the registry, wherever that one
 * now is, so a new app appears beside its neighbour and no stored list
 * ever needs rewriting. Ids the list names that are no app (any more,
 * or for this person) are skipped.
 */
export function arrange<T extends { id: string }>(apps: T[], a?: Arrangement): T[] {
  const byId = new Map(apps.map((x) => [x.id, x]))
  const out: T[] = []
  for (const id of a?.order ?? []) {
    const x = byId.get(id)
    if (x && !out.includes(x)) out.push(x)
  }
  apps.forEach((x, i) => {
    if (out.includes(x)) return
    // i === 0: nothing before it in the registry, so it leads.
    out.splice(i === 0 ? 0 : out.indexOf(apps[i - 1]) + 1, 0, x)
  })
  return out
}

/** shown leaves out the hidden apps. */
export function shown<T extends { id: string }>(apps: T[], a?: Arrangement): T[] {
  const hidden = new Set(a?.hidden ?? [])
  return hidden.size ? apps.filter((x) => !hidden.has(x.id)) : apps
}
